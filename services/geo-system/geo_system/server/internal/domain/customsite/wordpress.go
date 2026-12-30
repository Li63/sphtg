// wordpress.go WordPress REST API 直连客户端(接入类型 wordpress)。
//
// 认证 = Basic(用户名 + 应用密码,WP 5.6+ 自带「用户→应用密码」,可随时吊销,非登录密码)。
// 端点根 = {wp_base_url}/wp-json/wp/v2。出站一律经 newSafeHTTPClient(SSRF 防线)。
package customsite

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"path/filepath"
	"strings"
	"time"
)

type wpClient struct {
	base     string // https://blog.example.com/wp-json/wp/v2
	username string
	password string
	http     *http.Client
}

func newWPClient(baseURL, username, appPassword string, timeout time.Duration) *wpClient {
	return &wpClient{
		base:     strings.TrimRight(baseURL, "/") + "/wp-json/wp/v2",
		username: username,
		password: appPassword,
		http:     newSafeHTTPClient(timeout),
	}
}

// wpError WP REST 标准错误体。
type wpError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Data    struct {
		Status int   `json:"status"`
		TermID int64 `json:"term_id"` // term_exists 时带回已存在的 term id
	} `json:"data"`
}

// do 发 JSON 请求;非 2xx 解析 WP 错误体给确切报错。out 可为 nil。
func (c *wpClient) do(ctx context.Context, method, path string, body, out any) error {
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
	req.SetBasicAuth(c.username, c.password)
	if body != nil {
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("请求 WordPress 失败: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return c.asError(resp.StatusCode, raw)
	}
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("WordPress 响应解析失败(HTTP %d)", resp.StatusCode)
		}
	}
	return nil
}

// asError 把 WP 错误体翻译成面向客户的确切提示;401/403 属凭据/权限问题,标记为永久错误(不重试)。
func (c *wpClient) asError(status int, raw []byte) error {
	var we wpError
	_ = json.Unmarshal(raw, &we)
	msg := we.Message
	if msg == "" {
		msg = fmt.Sprintf("HTTP %d", status)
	}
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return permanentf("WordPress 拒绝访问(%s):请检查用户名与应用密码是否有效、该用户是否有发文权限", msg)
	case http.StatusNotFound:
		return permanentf("WordPress REST 接口不存在(%s):请确认站点地址正确且未禁用 REST API", msg)
	case http.StatusRequestTimeout, http.StatusTooEarly, http.StatusTooManyRequests:
		// 408/425/429 是瞬时类(读超时/要求稍后/限流),交给 reconciler 退避重试
		// (与 webhook 同口径;旧实现把它们和其它 4xx 一样判永久失败=白丢一篇稿)。
		return fmt.Errorf("WordPress 暂时不可用(%s)", msg)
	}
	if status >= 500 {
		return fmt.Errorf("WordPress 服务端错误(%s)", msg)
	}
	return permanentf("WordPress 返回错误(%s)", msg)
}

// wpUser GET /users/me 响应(测试连接用)。
type wpUser struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// Me 验证凭据(测试连接第一步)。
func (c *wpClient) Me(ctx context.Context) (*wpUser, error) {
	var u wpUser
	if err := c.do(ctx, http.MethodGet, "/users/me?context=edit", nil, &u); err != nil {
		return nil, err
	}
	return &u, nil
}

// WPCategory 远端分类(测试连接成功后返回给前端做「默认分类」下拉)。
type WPCategory struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// Categories 拉取分类列表(最多 100,够常规站点)。
func (c *wpClient) Categories(ctx context.Context) ([]WPCategory, error) {
	var cats []WPCategory
	if err := c.do(ctx, http.MethodGet, "/categories?per_page=100&_fields=id,name", nil, &cats); err != nil {
		return nil, err
	}
	return cats, nil
}

// ensureTags 逐个确保标签存在并收集 id:POST /tags 已存在时 WP 返回 term_exists + 既有 term_id。
// 单个标签失败只跳过(标签是锦上添花,不该拦整篇发布)。
func (c *wpClient) ensureTags(ctx context.Context, names []string) []int64 {
	var ids []int64
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		var created struct {
			ID int64 `json:"id"`
		}
		err := c.do(ctx, http.MethodPost, "/tags", map[string]string{"name": name}, &created)
		if err == nil && created.ID > 0 {
			ids = append(ids, created.ID)
			continue
		}
		// term_exists:从错误体拿既有 id(do 已把错误体折进 error,这里重发一次轻量查询兜底)。
		var found []WPCategory
		q := "/tags?search=" + urlQueryEscape(name) + "&_fields=id,name&per_page=10"
		if ferr := c.do(ctx, http.MethodGet, q, nil, &found); ferr == nil {
			for _, t := range found {
				if strings.EqualFold(t.Name, name) {
					ids = append(ids, t.ID)
					break
				}
			}
		}
	}
	return ids
}

// UploadMedia 上传一张图到 WP 媒体库,返回附件 id 与公开 URL。
func (c *wpClient) UploadMedia(ctx context.Context, localPath string, data []byte) (int64, string, error) {
	filename := filepath.Base(localPath)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/media", bytes.NewReader(data))
	if err != nil {
		return 0, "", err
	}
	req.SetBasicAuth(c.username, c.password)
	req.Header.Set("Content-Type", mimeByExt(localPath))
	req.Header.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filename}))
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, "", fmt.Errorf("上传图片到 WordPress 失败: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return 0, "", c.asError(resp.StatusCode, raw)
	}
	var media struct {
		ID        int64  `json:"id"`
		SourceURL string `json:"source_url"`
	}
	if err := json.Unmarshal(raw, &media); err != nil || media.ID == 0 {
		return 0, "", fmt.Errorf("WordPress 媒体上传响应异常")
	}
	return media.ID, media.SourceURL, nil
}

// wpPostInput 建文入参。
type wpPostInput struct {
	Title       string
	ContentHTML string
	Excerpt     string
	Status      string // publish | draft
	// Slug 稳定远端标识(如 geo-art-<文章id>):WP 无请求幂等键,「对方已建文但响应丢失」
	// 后重试会重复建文;发稿前按 slug 查重 + 建文带 slug,重试收敛到同一篇。
	Slug          string
	CategoryID    int64
	TagIDs        []int64
	FeaturedMedia int64
}

// FindPostBySlug 按 slug 查既有文章(幂等查重)。查询失败按「未找到」处理:退化为旧行为
// (直接建文),不会更糟;找到则返回 (id, link, true)。
func (c *wpClient) FindPostBySlug(ctx context.Context, slug string) (int64, string, bool) {
	if strings.TrimSpace(slug) == "" {
		return 0, "", false
	}
	var posts []struct {
		ID   int64  `json:"id"`
		Link string `json:"link"`
		Slug string `json:"slug"`
	}
	q := "/posts?slug=" + urlQueryEscape(slug) + "&status=any&_fields=id,link,slug&per_page=1"
	if err := c.do(ctx, http.MethodGet, q, nil, &posts); err != nil || len(posts) == 0 {
		return 0, "", false
	}
	return posts[0].ID, posts[0].Link, true
}

// CreatePost 建文,返回 (文章 id, 公开链接)。draft 状态 WP 不返回公开 link 时回退返回后台链接为空。
// in.Slug 非空时先按 slug 查重:命中直接返回既有文章(重试幂等,不重复建文)。
func (c *wpClient) CreatePost(ctx context.Context, in wpPostInput) (int64, string, error) {
	if in.Slug != "" {
		if id, link, found := c.FindPostBySlug(ctx, in.Slug); found {
			return id, link, nil
		}
	}
	body := map[string]any{
		"title":   in.Title,
		"content": in.ContentHTML,
		"status":  in.Status,
	}
	if in.Slug != "" {
		body["slug"] = in.Slug
	}
	if in.Excerpt != "" {
		body["excerpt"] = in.Excerpt
	}
	if in.CategoryID > 0 {
		body["categories"] = []int64{in.CategoryID}
	}
	if len(in.TagIDs) > 0 {
		body["tags"] = in.TagIDs
	}
	if in.FeaturedMedia > 0 {
		body["featured_media"] = in.FeaturedMedia
	}
	var post struct {
		ID   int64  `json:"id"`
		Link string `json:"link"`
	}
	if err := c.do(ctx, http.MethodPost, "/posts", body, &post); err != nil {
		return 0, "", err
	}
	if post.ID == 0 {
		return 0, "", fmt.Errorf("WordPress 建文响应异常")
	}
	return post.ID, post.Link, nil
}

// urlQueryEscape 轻量 query 转义(仅标签搜索用)。
func urlQueryEscape(s string) string {
	r := strings.NewReplacer(" ", "%20", "&", "%26", "#", "%23", "+", "%2B", "?", "%3F")
	return r.Replace(s)
}
