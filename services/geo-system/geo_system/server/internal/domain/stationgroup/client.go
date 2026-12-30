package stationgroup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/yuanxujie/geo-system/internal/pkg/safehttp"
)

// Client 调用 web_group 实例授权 API(/api/v1) 的 HTTP 客户端。
type Client struct {
	base     string
	key      string
	http     *http.Client
	urlRules safehttp.Options
}

// NewClient 构造。baseURL 形如 https://sg.example.com；allowedHosts 仅供显式开发环境使用。
func NewClient(baseURL, apiKey string, allowedHosts ...string) *Client {
	rules := safehttp.Options{
		RequireHTTPS: true,
		AllowedHosts: append([]string(nil), allowedHosts...),
		Timeout:      30 * time.Second,
		MaxRedirects: 3,
	}
	return &Client{
		base:     strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		key:      apiKey,
		http:     safehttp.NewClient(rules),
		urlRules: rules,
	}
}

// envelope web_group 统一响应体 {code, data, msg}。
type envelope struct {
	Code int             `json:"code"`
	Msg  string          `json:"msg"`
	Data json.RawMessage `json:"data"`
}

// HTTPError 保留远端状态码，worker 据此区分永久4xx与可重试网络/5xx。
type HTTPError struct {
	StatusCode int
	Message    string
}

func (e *HTTPError) Error() string { return "站群实例返回错误: " + e.Message }

// IsPermanentError 表示重试不会改变结果的远端4xx（408/409/425/429除外）。
func IsPermanentError(err error) bool {
	var he *HTTPError
	if !errors.As(err, &he) {
		return false
	}
	return he.StatusCode >= 400 && he.StatusCode < 500 &&
		he.StatusCode != http.StatusRequestTimeout && he.StatusCode != http.StatusConflict &&
		he.StatusCode != http.StatusTooManyRequests && he.StatusCode != http.StatusTooEarly
}

func (c *Client) do(ctx context.Context, method, path string, body, out any, headers ...map[string]string) error {
	if err := safehttp.ValidateURL(c.base, c.urlRules); err != nil {
		return fmt.Errorf("站群实例地址不安全: %w", err)
	}
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.key)
	if body != nil {
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
	}
	for _, set := range headers {
		for k, v := range set {
			req.Header.Set(k, v)
		}
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("请求站群实例失败: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))

	var env envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return fmt.Errorf("站群实例响应异常(%d): %s", resp.StatusCode, truncate(string(raw), 200))
	}
	if resp.StatusCode != http.StatusOK || env.Code != 0 {
		msg := env.Msg
		if msg == "" {
			msg = fmt.Sprintf("http %d", resp.StatusCode)
		}
		return &HTTPError{StatusCode: resp.StatusCode, Message: msg}
	}
	if out != nil && len(env.Data) > 0 {
		return json.Unmarshal(env.Data, out)
	}
	return nil
}

// Ping 探活+鉴权。
func (c *Client) Ping(ctx context.Context) error {
	return c.do(ctx, http.MethodGet, "/api/v1/authz/ping", nil, nil)
}

// UpsertClient 建/改客户(配额)。
func (c *Client) UpsertClient(ctx context.Context, ref, name string, quota int) error {
	return c.do(ctx, http.MethodPost, "/api/v1/clients", map[string]any{
		"client_ref": ref, "name": name, "subsite_quota": quota,
	}, nil)
}

// ProvisionReq 开通子站请求。
type ProvisionReq struct {
	MasterDomain string   `json:"master_domain"`
	Schemes      []string `json:"schemes"`
	RegionIDs    []uint64 `json:"region_ids"`
	Count        int      `json:"count"`
}

// SubsiteInfo 子站信息。
type SubsiteInfo struct {
	ID         uint64 `json:"id"`
	Domain     string `json:"domain"`
	RegionID   uint64 `json:"region_id"`
	RegionName string `json:"region_name"`
	Status     int    `json:"status"`
}

// ProvisionResp 开通结果。
type ProvisionResp struct {
	Created   int           `json:"created"`
	Skipped   int           `json:"skipped"`
	QuotaLeft int           `json:"quota_left"`
	Subsites  []SubsiteInfo `json:"subsites"`
}

// Provision 为客户开通子站。
func (c *Client) Provision(ctx context.Context, ref string, req ProvisionReq) (*ProvisionResp, error) {
	var out ProvisionResp
	err := c.do(ctx, http.MethodPost, "/api/v1/clients/"+ref+"/subsites/provision", req, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// Subsites 列客户子站。
func (c *Client) Subsites(ctx context.Context, ref string) ([]SubsiteInfo, error) {
	var out []SubsiteInfo
	err := c.do(ctx, http.MethodGet, "/api/v1/clients/"+ref+"/subsites", nil, &out)
	return out, err
}

// RegionInfo 是 web_group 地域选择器的安全投影。
type RegionInfo struct {
	ID       uint64 `json:"id"`
	Name     string `json:"name"`
	Province string `json:"province"`
	City     string `json:"city"`
	Level    int    `json:"level"`
}

type RegionList struct {
	Total    int64        `json:"total"`
	Page     int          `json:"page"`
	PageSize int          `json:"page_size"`
	List     []RegionInfo `json:"list"`
}

// Regions 经授权账号转发 web_group 可搜索地域列表。
func (c *Client) Regions(ctx context.Context, keyword string, page, pageSize int) (*RegionList, error) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 100 {
		pageSize = 20
	}
	path := "/api/v1/regions?page=" + strconv.Itoa(page) + "&page_size=" + strconv.Itoa(pageSize)
	if keyword != "" {
		path += "&keyword=" + url.QueryEscape(keyword)
	}
	var out RegionList
	if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// IngestReq 伪原创成品入库。
type IngestReq struct {
	SubsiteID     uint64 `json:"subsite_id"`
	URLPath       string `json:"url_path,omitempty"`
	KeywordID     uint64 `json:"keyword_id,omitempty"`
	SourceRef     string `json:"source_ref"`
	Title         string `json:"title"`
	Keywords      string `json:"keywords"`
	Description   string `json:"description"`
	H1            string `json:"h1"`
	Content       string `json:"content"`
	ContentFormat string `json:"content_format"`
	TopicName     string `json:"topic_name,omitempty"`
	TopicSlug     string `json:"topic_slug,omitempty"`
	Publish       bool   `json:"publish"`
}

// IngestResp 入库结果。
type IngestResp struct {
	ID             uint64 `json:"id"`
	URLPath        string `json:"url_path"`
	PageURL        string `json:"page_url"`
	Status         int    `json:"status"`
	ContentVersion int64  `json:"content_version"`
	Unchanged      bool   `json:"unchanged"`
	RenderStatus   string `json:"render_status"`
}

// Ingest 推送一页伪原创成品到子站。
func (c *Client) Ingest(ctx context.Context, ref string, req IngestReq) (*IngestResp, error) {
	var out IngestResp
	err := c.do(ctx, http.MethodPost, "/api/v1/clients/"+ref+"/pages/ingest", req, &out,
		map[string]string{"Idempotency-Key": req.SourceRef})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// Stats 客户统计。
func (c *Client) Stats(ctx context.Context, ref string) (map[string]any, error) {
	var out map[string]any
	err := c.do(ctx, http.MethodGet, "/api/v1/clients/"+ref+"/stats", nil, &out)
	return out, err
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
