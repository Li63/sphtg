// Package llm 是 OpenAI 兼容 Chat Completions 的低层 HTTP 客户端。
//
// 兼容范围:DeepSeek / 通义千问 / 智谱 / 月之暗面 / SiliconFlow / OpenAI 原生 等
// 任何实现了 /v1/chat/completions 端点的服务商。
//
// 设计要点(参考 sale-server):
//   - UA 伪装成桌面 Chrome,绕 CloudFlare bot 拦截
//   - 流式默认 stream_options.include_usage=true,最后一条 chunk 含 token 统计
//   - 不强制 HTTP 协议版本,让 ALPN 自然协商 HTTP/2
package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// llmUserAgent 伪装成桌面 Chrome,绕过常见 bot 拦截。
const llmUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 " +
	"(KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"

// Message 兼容 OpenAI 多模态 content:string 或 [{type,text/image_url,...}]。
type Message struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

// TextContent 便捷构造纯文本 content。
func TextContent(s string) any { return s }

// ChatRequest /v1/chat/completions 入参。
type ChatRequest struct {
	Model         string         `json:"model"`
	Messages      []Message      `json:"messages"`
	Stream        bool           `json:"stream"`
	Temperature   float64        `json:"temperature,omitempty"`
	MaxTokens     int            `json:"max_tokens,omitempty"`
	StreamOptions *StreamOptions `json:"stream_options,omitempty"`
}

// StreamOptions OpenAI 兼容流式选项。
type StreamOptions struct {
	IncludeUsage bool `json:"include_usage,omitempty"`
}

// ChatResponse /v1/chat/completions 返回。
type ChatResponse struct {
	ID      string `json:"id"`
	Choices []struct {
		Message      Message `json:"message"`
		Delta        Message `json:"delta"`
		FinishReason string  `json:"finish_reason"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
		TotalTokens      int `json:"total_tokens"`
	} `json:"usage"`
	Error *struct {
		Message string `json:"message"`
		Type    string `json:"type"`
	} `json:"error,omitempty"`
}

// UsageStats token 统计。
type UsageStats struct {
	PromptTokens     int
	CompletionTokens int
	TotalTokens      int
}

// StreamChunk 流式回调单元。
type StreamChunk struct {
	Delta        string
	FinishReason string
	Err          error
	Usage        *UsageStats
}

// Client 单 provider 的 HTTP 客户端。每个 Client 独占一个 http.Transport。
type Client struct {
	httpC   *http.Client
	baseURL string
	apiKey  string
	model   string
}

// uaRoundTripper 给出站请求统一注入 User-Agent。
type uaRoundTripper struct {
	base http.RoundTripper
	ua   string
}

func (t *uaRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	if t.ua != "" && r.Header.Get("User-Agent") == "" {
		r.Header.Set("User-Agent", t.ua)
	}
	return t.base.RoundTrip(r)
}

// New 构造 Client。baseURL 默认 "https://api.openai.com/v1"。
func New(baseURL, apiKey, model string) *Client {
	if baseURL == "" {
		baseURL = "https://api.openai.com/v1"
	}
	tr := &uaRoundTripper{
		base: &http.Transport{
			Proxy:           http.ProxyFromEnvironment,
			IdleConnTimeout: 90 * time.Second,
		},
		ua: llmUserAgent,
	}
	return &Client{
		httpC:   &http.Client{Timeout: 0, Transport: tr}, // SSE 不限超时,具体 endpoint 自控
		baseURL: strings.TrimRight(baseURL, "/"),
		apiKey:  apiKey,
		model:   model,
	}
}

// Model 当前 client 的默认模型(可被 ChatRequest.Model 覆盖)。
func (c *Client) Model() string { return c.model }

// nonStreamTimeout 取非流式请求的整体超时。
//
// 优先尊重调用方 ctx 的截止时间(到期前再加少量缓冲,让 ctx 先触发、上层拿到更清晰的 context 错误);
// ctx 无截止时回落 240s 兜底(防供应商假死把连接永久挂住)。
// 背景:此前固定 60s 会盖过批量 worker 的 5min 预算,长文非流式生成稳定在 60s 失败。
func nonStreamTimeout(ctx context.Context) time.Duration {
	if dl, ok := ctx.Deadline(); ok {
		d := time.Until(dl) + 5*time.Second
		if d < time.Second {
			d = time.Second
		}
		return d
	}
	return 240 * time.Second
}

// ChatCompletion 同步调用。
func (c *Client) ChatCompletion(ctx context.Context, req ChatRequest) (*ChatResponse, error) {
	if req.Model == "" {
		req.Model = c.model
	}
	req.Stream = false
	body, _ := json.Marshal(req)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost,
		c.baseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+c.apiKey)

	cl := *c.httpC
	// 非流式整体超时:尊重调用方 ctx 的截止时间(如批量 worker 给的 5min 预算 / metric 长文报告的预算),
	// 不再用固定 60s —— 固定 60s 会盖过上层更长的预算,导致几千字长文非流式生成必在 60s 被中断、整篇失败。
	// ctx 无截止时回落一个宽松默认,避免供应商假死时永久挂住连接。
	cl.Timeout = nonStreamTimeout(ctx)
	resp, err := cl.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("llm http %d: %s", resp.StatusCode, string(raw))
	}
	var out ChatResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("decode: %w: %s", err, string(raw))
	}
	if out.Error != nil {
		return &out, errors.New(out.Error.Message)
	}
	return &out, nil
}

// ChatStream 流式调用,逐 chunk 回调 onChunk。
//
// 流式行为:
//   - 默认开 include_usage=true,最后一条 chunk 带 token 统计
//   - SSE 解析 "data: {...}\n\n",遇 "data: [DONE]" 优雅结束
//   - finish 后不立刻 return,留窗口给 usage chunk
func (c *Client) ChatStream(ctx context.Context, req ChatRequest, onChunk func(StreamChunk)) error {
	if req.Model == "" {
		req.Model = c.model
	}
	req.Stream = true
	if req.StreamOptions == nil {
		req.StreamOptions = &StreamOptions{IncludeUsage: true}
	}
	body, _ := json.Marshal(req)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost,
		c.baseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	httpReq.Header.Set("Authorization", "Bearer "+c.apiKey)

	resp, err := c.httpC.Do(httpReq)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		raw, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("llm http %d: %s", resp.StatusCode, string(raw))
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	sawFinish := false

	for scanner.Scan() {
		line := scanner.Text()
		if line == "" || !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "[DONE]" {
			return nil
		}
		var msg ChatResponse
		if err := json.Unmarshal([]byte(data), &msg); err != nil {
			continue
		}
		if msg.Error != nil {
			onChunk(StreamChunk{Err: errors.New(msg.Error.Message)})
			return errors.New(msg.Error.Message)
		}
		if len(msg.Choices) == 0 {
			if msg.Usage.TotalTokens > 0 || msg.Usage.PromptTokens > 0 {
				onChunk(StreamChunk{Usage: &UsageStats{
					PromptTokens:     msg.Usage.PromptTokens,
					CompletionTokens: msg.Usage.CompletionTokens,
					TotalTokens:      msg.Usage.TotalTokens,
				}})
			}
			continue
		}
		ch := msg.Choices[0]
		if ch.FinishReason != "" {
			sawFinish = true
		}
		delta := contentAsString(ch.Delta.Content)
		if delta != "" || ch.FinishReason != "" {
			onChunk(StreamChunk{Delta: delta, FinishReason: ch.FinishReason})
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	if !sawFinish {
		return io.ErrUnexpectedEOF
	}
	return nil
}

// ContentAsString 把多模态 content 还原为纯文本(对外暴露,供 generation 等领域调用)。
func ContentAsString(c any) string { return contentAsString(c) }

// contentAsString 把多模态 content 还原为纯文本。
func contentAsString(c any) string {
	switch v := c.(type) {
	case nil:
		return ""
	case string:
		return v
	case []any:
		out := ""
		for _, item := range v {
			if m, ok := item.(map[string]any); ok {
				if t, _ := m["type"].(string); t == "text" {
					if s, _ := m["text"].(string); s != "" {
						out += s
					}
				}
			}
		}
		return out
	}
	return ""
}
