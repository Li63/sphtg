// webhook.go 通用 HTTP 推送客户端(接入类型 webhook,协议见设计稿 §4)。
//
// 我方 POST 标准 JSON 到客户站点接收端:
//
//	X-Geo-Timestamp: Unix 秒
//	X-Geo-Signature: hex(HMAC-SHA256(secret, timestamp + "." + rawBody))
//
// 客户端校验签名后入库,响应 200 + {"ok":true,"url":"...","id":"..."};
// type=ping 用于「测试连接」探活(客户端原样回 2xx 即通过)。
package customsite

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"
)

type webhookClient struct {
	url     string
	secret  string
	headers map[string]string
	http    *http.Client
}

func newWebhookClient(url, secret string, headersJSON json.RawMessage, timeout time.Duration) *webhookClient {
	hdr := map[string]string{}
	if len(headersJSON) > 0 {
		_ = json.Unmarshal(headersJSON, &hdr)
	}
	return &webhookClient{url: url, secret: secret, headers: hdr, http: newSafeHTTPClient(timeout)}
}

// whArticleImage 随文图片(upload 模式 base64 内联;link 模式只给 URL,data 留空)。
type whArticleImage struct {
	PlaceholderURL string `json:"placeholder_url"` // 正文中的原始 URL,客户端据此替换
	Mode           string `json:"mode"`            // base64 | url
	Data           string `json:"data,omitempty"`  // base64 字节(mode=base64)
	URL            string `json:"url,omitempty"`   // 绝对外链(mode=url)
	MIME           string `json:"mime,omitempty"`
}

// whCover 封面。
type whCover struct {
	Mode string `json:"mode"` // base64 | url | none
	URL  string `json:"url,omitempty"`
	Data string `json:"data,omitempty"`
	MIME string `json:"mime,omitempty"`
}

// whArticle 推送的文章载荷(协议 §4;source_id 供客户端幂等去重,重试恒同值)。
// Category:目标栏目/分类标识——CMS 插件类站点(pbootcms=栏目 scode / eyoucms=栏目 typeid)必带;
// 通用 webhook 接收端可自行取用或忽略(协议文档 §4 本就声明了该字段)。
type whArticle struct {
	Title          string           `json:"title"`
	ContentHTML    string           `json:"content_html,omitempty"`
	ContentMD      string           `json:"content_md,omitempty"`
	Summary        string           `json:"summary,omitempty"`
	SEOTitle       string           `json:"seo_title,omitempty"`
	SEODescription string           `json:"seo_description,omitempty"`
	Cover          whCover          `json:"cover"`
	Images         []whArticleImage `json:"images,omitempty"`
	Keywords       []string         `json:"keywords,omitempty"`
	Category       string           `json:"category,omitempty"`
	PublishStatus  string           `json:"publish_status"` // publish | draft
	SourceID       string           `json:"source_id"`
}

// whRequest 推送信封。
type whRequest struct {
	Type    string     `json:"type"` // article.publish | ping
	Article *whArticle `json:"article,omitempty"`
}

// CMSCategory CMS 插件 ping 带回的远端栏目(id 统一字符串:Pboot=scode,Eyou=typeid)。
type CMSCategory struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// whResponse 客户端响应约定。CMS/Version/Categories/Limits 仅我方官方 CMS 插件的
// ping 响应会携带(通用 webhook 接收端不要求),用于测试连接后的栏目下拉与环境提示。
type whResponse struct {
	OK  bool   `json:"ok"`
	URL string `json:"url"`
	ID  string `json:"id"`
	Msg string `json:"msg"`

	CMS        string        `json:"cms,omitempty"`
	Version    string        `json:"version,omitempty"` // CMS 版本
	Plugin     string        `json:"plugin,omitempty"`  // 插件版本
	Categories []CMSCategory `json:"categories,omitempty"`
	Limits     *cmsLimits    `json:"limits,omitempty"`
}

// cmsLimits 插件回显的 PHP 上传限制(post_max_size 太小会拖垮 base64 传图,测试连接时提示)。
type cmsLimits struct {
	PostMaxSize   string `json:"post_max_size,omitempty"`
	UploadMaxSize string `json:"upload_max_filesize,omitempty"`
}

// post 签名并发送;2xx 之外报确切错误。
func (c *webhookClient) post(ctx context.Context, req whRequest) (*whResponse, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	mac := hmac.New(sha256.New, []byte(c.secret))
	mac.Write([]byte(ts))
	mac.Write([]byte("."))
	mac.Write(body)
	sig := hex.EncodeToString(mac.Sum(nil))

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json; charset=utf-8")
	// 自定义头先设,签名头后设:防客户配置里的同名键覆盖协议头。
	for k, v := range c.headers {
		if k == "" || v == "" {
			continue
		}
		httpReq.Header.Set(k, v)
	}
	httpReq.Header.Set("X-Geo-Timestamp", ts)
	httpReq.Header.Set("X-Geo-Signature", sig)

	resp, err := c.http.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("请求站点接收端失败: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet := truncate(string(raw), 160)
		switch {
		case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
			return nil, permanentf("站点接收端拒绝(HTTP %d):请核对签名密钥是否与站点侧一致。%s", resp.StatusCode, snippet)
		case resp.StatusCode >= 500,
			resp.StatusCode == http.StatusRequestTimeout,  // 408:接收端读超时,重试可自愈
			resp.StatusCode == http.StatusTooEarly,        // 425:接收端要求稍后再发
			resp.StatusCode == http.StatusTooManyRequests: // 429:被限流,退避后重试
			// 瞬时类:交给 reconciler 按退避重试(旧实现把 408/425/429 归永久失败=白丢一篇稿)。
			return nil, fmt.Errorf("站点接收端暂时不可用(HTTP %d):%s", resp.StatusCode, snippet)
		default:
			return nil, permanentf("站点接收端返回错误(HTTP %d):%s", resp.StatusCode, snippet)
		}
	}
	var out whResponse
	if len(bytes.TrimSpace(raw)) > 0 {
		_ = json.Unmarshal(raw, &out) // 宽容:客户端只回 200 空体也算成功(ok 缺省按 true 处理)
		// 显式 ok=false = 客户端明确没入库,绝不能当成功。
		// 旧实现仅在 msg 为空时才探测 ok=false:200 {"ok":false,"msg":"数据库失败"} 会被当成功吞掉,
		// 发布记录标成功但站点上根本没稿。归可重试(接收端瞬时故障重试可自愈;
		// 重复投递由 source_id 幂等去重兜底,不会重复建文)。
		var probe map[string]any
		if json.Unmarshal(raw, &probe) == nil {
			if v, has := probe["ok"]; has {
				if b, isBool := v.(bool); isBool && !b {
					msg := out.Msg
					if msg == "" {
						msg = truncate(string(raw), 160)
					}
					return nil, fmt.Errorf("站点接收端拒绝入库:%s", msg)
				}
			}
		}
	}
	return &out, nil
}

// Ping 探活(测试连接)。返回响应体:通用 webhook 只看 err;CMS 插件的响应里带栏目列表等。
func (c *webhookClient) Ping(ctx context.Context) (*whResponse, error) {
	return c.post(ctx, whRequest{Type: "ping"})
}

// Publish 推送一篇文章。
func (c *webhookClient) Publish(ctx context.Context, art whArticle) (*whResponse, error) {
	return c.post(ctx, whRequest{Type: "article.publish", Article: &art})
}
