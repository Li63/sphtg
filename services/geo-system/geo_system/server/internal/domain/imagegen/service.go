// Package imagegen 文生图业务封装,目前对接多米 duomiapi.com 的异步生图接口。
//
// 流程:
//
//	POST {base_url}/v1/images/generations?async=true  → 拿任务 ID
//	GET  {base_url}/v1/tasks/{id}                     → 轮询直到 state=succeeded/error
//
// 选 provider:
//
//	从 apiprovider 表里取 kind=image 的最优 enabled provider(走 SelectActive,
//	现在全局只看 tenant_id=0 的平台公共池)。
//
// 超时与轮询:
//
//	provider.extra JSON 支持以下可选字段(都是秒/毫秒级整数):
//	  poll_timeout_sec    总超时,默认 180s
//	  poll_interval_ms    轮询间隔,默认 1500ms
//	  request_timeout_sec 单次 HTTP 请求超时,默认 30s
//
// 重试策略:
//
//	生成请求 + 任务查询都内置 3 次重试,指数退避(500ms / 1s / 2s)。
package imagegen

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"go.uber.org/zap"

	"github.com/yuanxujie/geo-system/internal/domain/apiprovider"
)

const (
	// 多米 gpt-image-2 异步生图实测在大尺寸 / 高 quality 下要 3-6 分钟,
	// 偶尔会到 8 分钟。180s 默认值经常没等到结果就超时,改成 600s(10 分钟)。
	// 仍可在 provider.extra.poll_timeout_sec 单独覆盖给特定模型。
	defaultPollTimeoutSec   = 600
	defaultPollIntervalMS   = 2000
	defaultRequestTimeoutMS = 30000

	// StateSucceeded duomi 任务成功状态。
	StateSucceeded = "succeeded"
	// StateError duomi 任务失败状态。
	StateError   = "error"
	StatePending = "pending"
	StateRunning = "running"
)

// Service 文生图域服务。
type Service struct {
	providers *apiprovider.Service
	log       *zap.Logger
	central   CentralImageProxy // 非 nil(独立节点)时图片生成代理到中心
}

func NewService(p *apiprovider.Service, log *zap.Logger) *Service {
	if log == nil {
		log = zap.NewNop()
	}
	return &Service{providers: p, log: log}
}

// CentralImageProxy 节点模式把图片生成代理到中心(中心用中心 key/池执行)。
// 在 imagegen 包定义、app 层用 FedClient 实现并注入,避免反向依赖。
type CentralImageProxy interface {
	Generate(ctx context.Context, in GenerateInput) (*GenerateResult, error)
}

// SetCentral 注入中心代理(仅独立节点启动时调用)。
func (s *Service) SetCentral(c CentralImageProxy) { s.central = c }

// GenerateInput 入参。
type GenerateInput struct {
	TenantID int64
	Prompt   string
	Size     string   // 可选,如 "1024x1024" / "16:9" / "auto"
	Quality  string   // 可选,low/medium/high
	Refs     []string // 可选,参考图 URL(如企业 Logo)
	// 计费(节点中心代理用):BillRefID 为图片任务 id(生成前已知,直接作 ref);非空时中心
	// serve-time 幂等强扣代理算力(白嫖根治)。中心模式留空(本地生成不读)。
	BillAction string
	BillRefID  int64
}

// GenerateResult 输出。
type GenerateResult struct {
	URL         string // 主图 URL
	FileName    string
	TaskID      string
	Description string
}

// providerExtra 解析 provider.extra 字段里的可调参数。
type providerExtra struct {
	PollTimeoutSec    int `json:"poll_timeout_sec"`
	PollIntervalMS    int `json:"poll_interval_ms"`
	RequestTimeoutSec int `json:"request_timeout_sec"`
}

// Generate 同步走完"提交 + 轮询",在超时前要么拿到图 URL,要么报错。
//
// 调用方负责重试(本函数内部已对单次 HTTP 失败做 3 次退避)。
func (s *Service) Generate(ctx context.Context, in GenerateInput) (*GenerateResult, error) {
	if s.central != nil {
		return s.central.Generate(ctx, in) // 节点模式:图片生成代理到中心(中心用中心 key 执行)
	}
	prompt := strings.TrimSpace(in.Prompt)
	if prompt == "" {
		return nil, errors.New("prompt 为空")
	}
	if len(prompt) > 5000 {
		prompt = prompt[:5000]
	}

	p, apiKey, err := s.providers.SelectActive(in.TenantID, apiprovider.KindImage)
	if err != nil {
		return nil, fmt.Errorf("找不到可用的图像生成 provider: %w", err)
	}
	ex := parseExtra(p.Extra)
	baseURL := strings.TrimRight(firstNonEmpty(p.BaseURL, "https://duomiapi.com"), "/")
	model := firstNonEmpty(p.Model, "gpt-image-2")

	client := &http.Client{Timeout: time.Duration(ex.requestTimeoutMS()) * time.Millisecond}

	// 1) 提交生成任务
	body := map[string]any{
		"model":  model,
		"prompt": prompt,
	}
	if in.Size != "" {
		body["size"] = in.Size
	}
	if in.Quality != "" {
		body["quality"] = in.Quality
	}
	if len(in.Refs) > 0 {
		if len(in.Refs) == 1 {
			body["image"] = in.Refs[0]
		} else {
			body["image"] = in.Refs
		}
	}
	taskID, err := s.submit(ctx, client, baseURL, apiKey, body)
	if err != nil && len(in.Refs) > 0 {
		// 降级兜底:参考图(常为企业 Logo)可能被上游抓不到——节点白标域名/uploads 未公网可达、外链防盗链、
		// 或旧节点误传相对路径等,都会让上游报 "image upload failed"。此时丢掉参考图、纯文本重试一次,
		// 保证"无 Logo 也照常出封面",不因一张抓不到的图让整张封面硬失败。
		s.log.Warn("imagegen submit with refs failed; retrying without refs (logo dropped)",
			zap.Int64("tenant", in.TenantID), zap.Int("refs", len(in.Refs)), zap.Error(err))
		delete(body, "image")
		taskID, err = s.submit(ctx, client, baseURL, apiKey, body)
	}
	if err != nil {
		return nil, fmt.Errorf("提交生图任务失败: %w", err)
	}

	// 2) 轮询
	deadline := time.Now().Add(time.Duration(ex.pollTimeoutSec()) * time.Second)
	interval := time.Duration(ex.pollIntervalMS()) * time.Millisecond
	for {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("生图超时(%ds),task_id=%s", ex.pollTimeoutSec(), taskID)
		}
		state, urls, fileName, desc, err := s.fetchTask(ctx, client, baseURL, apiKey, taskID)
		if err != nil {
			// 单次轮询失败,只 warn,继续重试
			s.log.Warn("imagegen poll error", zap.String("task_id", taskID), zap.Error(err))
		} else {
			switch state {
			case StateSucceeded:
				if len(urls) == 0 {
					return nil, fmt.Errorf("任务 %s 返回成功但无图片 URL", taskID)
				}
				return &GenerateResult{
					URL:         urls[0],
					FileName:    fileName,
					TaskID:      taskID,
					Description: desc,
				}, nil
			case StateError:
				return nil, fmt.Errorf("生图任务失败: task_id=%s", taskID)
			}
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(interval):
		}
	}
}

// submit POST 提交生图任务,返回 task id。
func (s *Service) submit(ctx context.Context, client *http.Client, baseURL, apiKey string, body map[string]any) (string, error) {
	jsonBody, err := json.Marshal(body)
	if err != nil {
		return "", err
	}
	url := baseURL + "/v1/images/generations?async=true"

	var lastErr error
	for attempt := 1; attempt <= 3; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(jsonBody))
		if err != nil {
			return "", err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", apiKey)
		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
			backoff(attempt)
			continue
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			lastErr = fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(raw))
			// 4xx 不重试
			if resp.StatusCode >= 400 && resp.StatusCode < 500 {
				return "", lastErr
			}
			backoff(attempt)
			continue
		}
		var out struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			return "", fmt.Errorf("解析任务响应失败: %w, body=%s", err, truncate(string(raw), 200))
		}
		if out.ID == "" {
			return "", fmt.Errorf("响应缺少 id 字段: %s", truncate(string(raw), 200))
		}
		return out.ID, nil
	}
	return "", lastErr
}

// fetchTask GET 查询任务结果。
//
// 返回 (state, urls, fileName, description, error)。
// 网络错误时返回 error,业务层据 state 决定后续动作。
func (s *Service) fetchTask(ctx context.Context, client *http.Client, baseURL, apiKey, taskID string) (string, []string, string, string, error) {
	url := baseURL + "/v1/tasks/" + taskID
	var lastErr error
	for attempt := 1; attempt <= 3; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return "", nil, "", "", err
		}
		if apiKey != "" {
			req.Header.Set("Authorization", apiKey)
		}
		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
			backoff(attempt)
			continue
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			lastErr = fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(raw))
			if resp.StatusCode >= 400 && resp.StatusCode < 500 {
				return "", nil, "", "", lastErr
			}
			backoff(attempt)
			continue
		}
		var out struct {
			ID    string `json:"id"`
			State string `json:"state"`
			Data  struct {
				Images []struct {
					URL      string `json:"url"`
					FileName string `json:"file_name"`
				} `json:"images"`
				Description string `json:"description"`
			} `json:"data"`
			Progress int `json:"progress"`
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			return "", nil, "", "", fmt.Errorf("解析任务响应失败: %w", err)
		}
		urls := make([]string, 0, len(out.Data.Images))
		var firstName string
		for _, img := range out.Data.Images {
			if img.URL != "" {
				urls = append(urls, img.URL)
				if firstName == "" {
					firstName = img.FileName
				}
			}
		}
		return out.State, urls, firstName, out.Data.Description, nil
	}
	return "", nil, "", "", lastErr
}

// parseExtra 把 provider.extra 解析出可调参数;字段缺失时返回默认值。
func parseExtra(raw json.RawMessage) providerExtra {
	var ex providerExtra
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &ex)
	}
	return ex
}

func (e providerExtra) pollTimeoutSec() int {
	if e.PollTimeoutSec > 0 {
		return e.PollTimeoutSec
	}
	return defaultPollTimeoutSec
}
func (e providerExtra) pollIntervalMS() int {
	if e.PollIntervalMS > 0 {
		return e.PollIntervalMS
	}
	return defaultPollIntervalMS
}
func (e providerExtra) requestTimeoutMS() int {
	if e.RequestTimeoutSec > 0 {
		return e.RequestTimeoutSec * 1000
	}
	return defaultRequestTimeoutMS
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

func backoff(attempt int) {
	time.Sleep(time.Duration(attempt*500) * time.Millisecond)
}
