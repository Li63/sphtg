// images.go 文章正文里图片的本地下载 + 替换辅助。
//
// 用途:
//   - 平台编辑器的"上传图片"输入框只接受本地文件,不接受外链
//   - 所以发布前先把 article.Content/CoverURL 里所有 http(s) 图片下载到 tmp 目录
//   - 之后 DSL 里的 upload_image action 拿这些本地路径喂给 <input type=file>
//
// 不下载的场景:
//   - data:base64 直接保留(平台编辑器一般支持)
//   - 已经是同源 / 平台 CDN 的 URL(避免重复上传)
//
// 反盗链:downloadOne 自动按目标 URL 推断 Referer(scheme://host/),
// 大多数图床(mmbiz.qpic.cn / zhimg.com / sinaimg.cn 等)只看 host 不看路径。
package browserkit

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	_ "golang.org/x/image/webp" // 注册 webp decoder
	_ "image/gif"               // 支持 image.Decode 识别 gif
	_ "image/png"               // 支持 image.Decode 识别 png
)

// 匹配 markdown 图片 ![alt](url) 和 html <img src="url" .../>
var (
	mdImageRE   = regexp.MustCompile(`!\[[^\]]*\]\(([^)]+)\)`)
	htmlImageRE = regexp.MustCompile(`<img[^>]+src=["']([^"']+)["'][^>]*>`)
)

// LocalImage 一张已下载到磁盘的图片。
type LocalImage struct {
	OriginalURL string // 文章里的原 URL
	LocalPath   string // 本地绝对路径
	MIME        string // 落盘格式的 MIME(webp 转码后会变成 image/jpeg)
}

// LocalImageFailure 一张下载失败的图片记录,DownloadImagesV2 把它回传给 caller
// 写入 publish_records.extra.step_history,便于运营定位"卡在哪张图、什么原因"。
type LocalImageFailure struct {
	URL    string
	Reason string
}

// ExtractImageURLs 从正文里提取所有 http(s) 图片 URL,按出现顺序、已去重。
//
// 同时支持 markdown ![](url) 与 html <img src="url">,
// 忽略 data: / blob: / 相对路径。
func ExtractImageURLs(content string) []string {
	seen := make(map[string]bool)
	out := make([]string, 0)
	push := func(u string) {
		u = strings.TrimSpace(u)
		if u == "" || seen[u] {
			return
		}
		if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
			return
		}
		seen[u] = true
		out = append(out, u)
	}
	for _, m := range mdImageRE.FindAllStringSubmatch(content, -1) {
		if len(m) >= 2 {
			push(m[1])
		}
	}
	for _, m := range htmlImageRE.FindAllStringSubmatch(content, -1) {
		if len(m) >= 2 {
			push(m[1])
		}
	}
	return out
}

// ExtractImageRefs 从正文里提取所有图片引用,按出现顺序、已去重。
//
// 与 ExtractImageURLs 的区别:除 http(s) 绝对 URL 外,**还保留站内相对路径**
// (/uploads/<tenant>/<yyyymm>/<file> —— AI 配图回填到 content_md 的就是这种形态)。
// 仍忽略 data: / blob: / protocol-relative(//host)。
//
// 用途:发布派发层(selfmedia.localizeArticleImages)配合 ResolveLocalPath 把站内图
// 反解成本机磁盘文件;只有"下载外链"语义的调用方继续用 ExtractImageURLs。
// 命门:生产文章插图几乎全是 /uploads 相对路径,只认 http(s) 会把 InlineImages 提成
// 空映射 → 各平台 publisher 解析不到本地文件 → 插图整段被剥、发出去全是无图文。
func ExtractImageRefs(content string) []string {
	seen := make(map[string]bool)
	out := make([]string, 0)
	push := func(u string) {
		u = strings.TrimSpace(u)
		if u == "" || seen[u] {
			return
		}
		ok := strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") ||
			(strings.HasPrefix(u, "/") && !strings.HasPrefix(u, "//"))
		if !ok {
			return
		}
		seen[u] = true
		out = append(out, u)
	}
	for _, m := range mdImageRE.FindAllStringSubmatch(content, -1) {
		if len(m) >= 2 {
			push(m[1])
		}
	}
	for _, m := range htmlImageRE.FindAllStringSubmatch(content, -1) {
		if len(m) >= 2 {
			push(m[1])
		}
	}
	return out
}

// DownloadImages 旧版接口:为兼容已有内部调用(单测、自动化脚本)保留。
//
// 新代码应该用 DownloadImagesV2,可以拿到逐张失败原因。
//
// 行为不变:全部成功或部分成功返 imgs;一张都没下来返 error。
func DownloadImages(ctx context.Context, tmpDir string, urls []string) ([]LocalImage, error) {
	imgs, _, err := DownloadImagesV2(ctx, tmpDir, urls)
	if err != nil {
		return nil, err
	}
	if len(imgs) == 0 && len(urls) > 0 {
		return nil, errors.New("没有任何图片下载成功")
	}
	return imgs, nil
}

// DownloadImagesV2 并发下载图片到 tmpDir,返回本地路径列表与逐张失败原因。
//
// 返回语义:
//   - imgs:成功下载到本地的图(可能少于 urls 数量)
//   - failures:逐张失败的 URL + 原因(便于 caller 写 step_history)
//   - err:仅当 mkdir 失败之类**整体性**错误才返回非 nil;部分下载失败不算 err
//
// 总超时 120s 兜底(由 Publish 5min 大超时再兜),避免下载卡死整个发布流程。
func DownloadImagesV2(
	ctx context.Context,
	tmpDir string,
	urls []string,
) ([]LocalImage, []LocalImageFailure, error) {
	if len(urls) == 0 {
		return nil, nil, nil
	}
	if err := os.MkdirAll(tmpDir, 0o755); err != nil {
		return nil, nil, fmt.Errorf("mkdir tmp: %w", err)
	}
	dlCtx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()

	cli := &http.Client{Timeout: 30 * time.Second}
	out := make([]LocalImage, 0, len(urls))
	failures := make([]LocalImageFailure, 0)
	for _, u := range urls {
		img, err := downloadOne(dlCtx, cli, tmpDir, u)
		if err != nil {
			failures = append(failures, LocalImageFailure{URL: u, Reason: err.Error()})
			continue
		}
		out = append(out, *img)
	}
	return out, failures, nil
}

// downloadOne 下载单张图片到本地,失败带 2 次重试。
//
// 重试条件:
//   - 5xx HTTP 状态码
//   - 传输层错误(net.OpError / context timeout 等)
//   - 不重试 4xx(403 反盗链 / 404 失效都靠重试解决不了)
//
// 文件名 = 随机 8 字节 hex + 推断的扩展名。webp 自动转 jpg。
func downloadOne(ctx context.Context, cli *http.Client, tmpDir, rawURL string) (*LocalImage, error) {
	const maxAttempts = 3
	var lastErr error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		img, err, retryable := downloadAttempt(ctx, cli, tmpDir, rawURL)
		if err == nil {
			return img, nil
		}
		lastErr = err
		if !retryable {
			return nil, err
		}
		if attempt < maxAttempts {
			// 指数退避:1s, 3s(封顶 3s,避免被 ctx 提前取消时还卡 8s)
			backoff := min(time.Duration(1<<(attempt-1))*time.Second, 3*time.Second)
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(backoff):
			}
		}
	}
	return nil, lastErr
}

// downloadAttempt 单次下载尝试。返回 (img, err, retryable)。
func downloadAttempt(ctx context.Context, cli *http.Client, tmpDir, rawURL string) (*LocalImage, error, bool) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		// URL 不合法之类,重试无意义
		return nil, err, false
	}
	// 大多数 CDN 对没 UA 的请求返 403
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
	// Referer:大多数反盗链白名单只看 host。设成 scheme://host/ 比留空成功率高得多。
	if ref := inferReferer(rawURL); ref != "" {
		req.Header.Set("Referer", ref)
	}
	req.Header.Set("Accept", "image/avif,image/webp,image/apng,image/svg+xml,image/*,*/*;q=0.8")
	// 关闭 gzip,二进制图被中间件错改的概率比解压收益高
	req.Header.Set("Accept-Encoding", "identity")

	resp, err := cli.Do(req)
	if err != nil {
		// 传输层错(连接被拒/超时/EOF)统一可重试
		return nil, err, true
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 500 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode), true
	}
	if resp.StatusCode >= 400 {
		// 4xx 大多是反盗链 / 鉴权 / 失效,重试无意义
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode), false
	}
	// 限制单图 10 MB
	body, err := io.ReadAll(io.LimitReader(resp.Body, 10*1024*1024))
	if err != nil {
		return nil, err, true
	}

	mime := strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0])
	ext := extFromMIME(mime)
	if ext == "" {
		ext = extFromURL(rawURL)
	}
	if ext == "" {
		ext = ".jpg"
	}

	// webp 落盘前转 jpg:部分平台编辑器(头条 ProseMirror / 百家号 UEditor 旧版)
	// 校验后缀,webp 走不过去会被静默丢弃。avif 标准库不支持,保留原样,由
	// 平台编辑器自己处理或拒绝,下游 hook.report 兜底告警。
	if mime == "image/webp" || strings.EqualFold(ext, ".webp") {
		jpgBody, convErr := transcodeToJpeg(body)
		if convErr == nil {
			body = jpgBody
			mime = "image/jpeg"
			ext = ".jpg"
		}
		// 转换失败保留 webp 原样落盘(降级语义),不算错误
	}

	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return nil, err, false
	}
	name := hex.EncodeToString(buf) + ext
	full := filepath.Join(tmpDir, name)
	if err := os.WriteFile(full, body, 0o644); err != nil {
		return nil, err, false
	}
	return &LocalImage{OriginalURL: rawURL, LocalPath: full, MIME: mime}, nil, false
}

// inferReferer 从图床 URL 推断一个白名单友好的 Referer:scheme://host/。
// 错误或 scheme/host 缺失时返空串(让 caller 不设 header)。
// 缺 scheme 的 protocol-relative URL(`//host/...`)在这里被视为无效,
// 因为 HTTP Referer 头必须是 absolute URL。
func inferReferer(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return fmt.Sprintf("%s://%s/", u.Scheme, u.Host)
}

// transcodeToJpeg 把 webp/png/gif 等 image.Decode 能识别的格式重编码成 JPEG。
//
// 内部用 image.Decode 自动匹配格式(依赖 init 注册的 webp/png/gif decoder),
// jpeg.Encode quality=85 重出。失败回退到原 body,由 caller 决定是否落盘。
func transcodeToJpeg(body []byte) ([]byte, error) {
	img, _, err := image.Decode(bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// stripMarkdownImages 把 markdown ![alt](url) 和 html <img ...> 整段从正文里删掉。
//
// 用途:富文本编辑器(头条 ProseMirror / 类似)不解析 markdown 图片语法,
// 直接 fill 整段 markdown 会让 ![alt](url) 变字面文本污染正文。配套的
// upload_image_into_editor DSL action 会重新把图片插到编辑器里,所以 fill 前
// 把 syntax 干净 strip 掉再灌入,正文就只剩"文字 + 真图"。
func stripMarkdownImages(content string) string {
	if content == "" {
		return content
	}
	out := mdImageRE.ReplaceAllString(content, "")
	out = htmlImageRE.ReplaceAllString(out, "")
	return out
}

// markdownImagesToHTML 把 markdown ![alt](url) 全部转成 <img src="url" alt="alt">,
// 现有 <img> 原样保留。用途:让接受 paste-html 的编辑器(Quill/UEditor/CKEditor)
// 通过一段 dangerouslyPasteHTML / innerHTML / setData 把图片连同文字一起灌入,
// 省去逐张点工具栏 modal 的复杂时序。
//
// 安全约束:url 与 alt 不应包含双引号(下游 DSL 用 substituteJS / strconv.Quote
// 二次包装,可拦下大多数注入)。这里只移除 alt 里的 " 兜底。
func markdownImagesToHTML(content string) string {
	if content == "" {
		return content
	}
	return mdImageRE.ReplaceAllStringFunc(content, func(m string) string {
		sub := mdImageRE.FindStringSubmatch(m)
		if len(sub) < 2 {
			return m
		}
		// 形如 ![alt 文](url) — 把 alt 部分单独抽出来(可能为空)
		alt := ""
		if i := strings.Index(m, "]"); i > 2 {
			alt = m[2:i]
		}
		alt = strings.ReplaceAll(alt, `"`, "")
		return fmt.Sprintf(`<img src="%s" alt="%s" />`, sub[1], alt)
	})
}

// ReplaceImagesInContent 把 originalURL → 新 URL 的映射应用到正文。
//
// 用途:平台返回了"图片在平台 CDN 的新链接"时,改写文章里的引用,让最终入库的
// article.Content 也使用平台内链(避免外链失效)。
func ReplaceImagesInContent(content string, mapping map[string]string) string {
	if len(mapping) == 0 {
		return content
	}
	for from, to := range mapping {
		content = strings.ReplaceAll(content, from, to)
	}
	return content
}

// CleanupImages 把下载的本地文件删掉。安全:只删 tmpDir 之内的文件。
func CleanupImages(tmpDir string, imgs []LocalImage) {
	for _, img := range imgs {
		// 防呆:绝不删除 tmpDir 之外的路径
		abs, err := filepath.Abs(img.LocalPath)
		if err != nil {
			continue
		}
		absDir, err := filepath.Abs(tmpDir)
		if err != nil {
			continue
		}
		if !strings.HasPrefix(abs, absDir) {
			continue
		}
		_ = os.Remove(img.LocalPath)
	}
}

func extFromMIME(mime string) string {
	switch strings.ToLower(strings.TrimSpace(strings.Split(mime, ";")[0])) {
	case "image/jpeg", "image/jpg":
		return ".jpg"
	case "image/png":
		return ".png"
	case "image/gif":
		return ".gif"
	case "image/webp":
		return ".webp"
	case "image/avif":
		return ".avif"
	case "image/svg+xml":
		return ".svg"
	case "image/bmp":
		return ".bmp"
	}
	return ""
}

func extFromURL(u string) string {
	// 去掉 query/fragment 后取扩展名
	if i := strings.IndexAny(u, "?#"); i >= 0 {
		u = u[:i]
	}
	ext := strings.ToLower(filepath.Ext(u))
	switch ext {
	case ".jpg", ".jpeg", ".png", ".gif", ".webp", ".avif", ".svg", ".bmp":
		return ext
	}
	return ""
}
