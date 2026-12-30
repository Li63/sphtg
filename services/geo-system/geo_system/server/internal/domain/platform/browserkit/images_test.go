package browserkit

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// TestStripMarkdownImages 验证 markdown ![]() 和 html <img> 都被剥掉,但纯文本
// 完整保留;空串与无图正文不抛错也不抖动。
func TestStripMarkdownImages(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"empty", "", ""},
		{"plain_text", "纯文本无图", "纯文本无图"},
		{
			"single_md_image",
			"标题\n\n![alt 文本](https://x.cn/a.png)\n\n下一段",
			"标题\n\n\n\n下一段",
		},
		{
			"multiple_md_images_with_text",
			"段1 ![](a.png) 段1 ![alt](b.jpg) 段尾",
			"段1  段1  段尾",
		},
		{
			"html_img",
			"前 <img src=\"https://x.cn/a.png\" alt=\"x\" /> 后",
			"前  后",
		},
		{
			"mixed_md_and_html",
			"![md](a.png) 中间 <img src=\"b.jpg\"> 末",
			" 中间  末",
		},
		{
			// markdown 链接 [text](url) 不是图片,保留
			"keeps_plain_link",
			"看 [文档](https://x.cn/doc) 了解",
			"看 [文档](https://x.cn/doc) 了解",
		},
	}
	for _, c := range cases {
		if got := stripMarkdownImages(c.in); got != c.want {
			t.Errorf("[%s] stripMarkdownImages(%q):\n got: %q\nwant: %q",
				c.name, c.in, got, c.want)
		}
	}
}

// TestExtractImageRefs 验证含相对路径的图片引用提取:/uploads 相对路径(生产 AI 配图形态)
// 必须保留,http(s) 照旧,data:/blob:/protocol-relative 照旧丢弃,顺序与去重不变。
func TestExtractImageRefs(t *testing.T) {
	in := "开头\n" +
		"![插图1](/uploads/3/202606/aaa.png)\n" +
		"段落 ![外链](https://img.cn/b.jpg) 文字\n" +
		"![重复](/uploads/3/202606/aaa.png)\n" +
		"<img src=\"/uploads/3/202606/ccc.jpg\">\n" +
		"![data](data:image/png;base64,xxx)\n" +
		"![blob](blob:https://x.cn/y)\n" +
		"![protorel](//cdn.x.cn/d.png)\n" +
		"![相对无斜杠](img/e.png)\n"
	got := ExtractImageRefs(in)
	want := []string{
		"/uploads/3/202606/aaa.png",
		"https://img.cn/b.jpg",
		"/uploads/3/202606/ccc.jpg",
	}
	if len(got) != len(want) {
		t.Fatalf("ExtractImageRefs 数量不对: got %v want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("ExtractImageRefs[%d]: got %q want %q", i, got[i], want[i])
		}
	}
	// 对照:旧 ExtractImageURLs 只认 http(s)(语义保持不变,别破坏既有调用方)。
	if urls := ExtractImageURLs(in); len(urls) != 1 || urls[0] != "https://img.cn/b.jpg" {
		t.Errorf("ExtractImageURLs 语义被改动: got %v", urls)
	}
}

// TestMarkdownImagesToHTML markdown ![]() 被精确转为 <img>,文字与 [link] 保留。
// 现有 <img> 标签保持原样,不重复包装。
func TestMarkdownImagesToHTML(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"empty", "", ""},
		{"plain", "纯文字无图", "纯文字无图"},
		{
			"single",
			"段1 ![描述](https://x.cn/a.png) 段尾",
			`段1 <img src="https://x.cn/a.png" alt="描述" /> 段尾`,
		},
		{
			"empty_alt",
			"![](https://x.cn/a.png)",
			`<img src="https://x.cn/a.png" alt="" />`,
		},
		{
			"keeps_plain_link",
			"看 [文档](https://x.cn/doc) 了解",
			"看 [文档](https://x.cn/doc) 了解",
		},
		{
			"existing_html_img_untouched",
			`<img src="https://x.cn/a.png" alt="x" />`,
			`<img src="https://x.cn/a.png" alt="x" />`,
		},
	}
	for _, c := range cases {
		if got := markdownImagesToHTML(c.in); got != c.want {
			t.Errorf("[%s] markdownImagesToHTML(%q):\n got: %q\nwant: %q",
				c.name, c.in, got, c.want)
		}
	}
}

// TestInferReferer 验证 Referer 推断只保留 scheme + host,不带路径 / query。
// 大多数图床白名单只看 host,带路径有时反而触发更严校验。
func TestInferReferer(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"https://mmbiz.qpic.cn/path/to/img.jpg", "https://mmbiz.qpic.cn/"},
		{"http://example.cn:8080/a.png?x=1", "http://example.cn:8080/"},
		{"https://pic1.zhimg.com/v2-abc.png", "https://pic1.zhimg.com/"},
		{"not a url", ""},
		{"", ""},
		{"//no-scheme.cn/a.png", ""},
	}
	for _, c := range cases {
		if got := inferReferer(c.in); got != c.want {
			t.Errorf("inferReferer(%q): got %q want %q", c.in, got, c.want)
		}
	}
}

// TestExtFromMIME 主流 MIME 都被识别;新增 .avif 也命中。
func TestExtFromMIME(t *testing.T) {
	cases := map[string]string{
		"image/jpeg":                ".jpg",
		"image/jpg":                 ".jpg",
		"image/png":                 ".png",
		"image/gif":                 ".gif",
		"image/webp":                ".webp",
		"image/avif":                ".avif",
		"image/svg+xml":             ".svg",
		"image/bmp":                 ".bmp",
		"text/html":                 "",
		"":                          "",
		"image/PNG; charset=binary": ".png",
	}
	for mime, want := range cases {
		if got := extFromMIME(mime); got != want {
			t.Errorf("extFromMIME(%q): got %q want %q", mime, got, want)
		}
	}
}

// TestTranscodeToJpeg 用 stdlib 自己造一张红色 PNG,转 JPEG 后能被再次解出来,
// 且尺寸与原图一致。这覆盖了 image.Decode → jpeg.Encode 整条转码链。
func TestTranscodeToJpeg(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 8, 6))
	for x := range 8 {
		for y := range 6 {
			src.Set(x, y, color.RGBA{R: 255, G: 0, B: 0, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, src); err != nil {
		t.Fatalf("seed png: %v", err)
	}
	out, err := transcodeToJpeg(buf.Bytes())
	if err != nil {
		t.Fatalf("transcodeToJpeg: %v", err)
	}
	got, _, err := image.Decode(bytes.NewReader(out))
	if err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if b := got.Bounds(); b.Dx() != 8 || b.Dy() != 6 {
		t.Errorf("size mismatch: got %dx%d want 8x6", b.Dx(), b.Dy())
	}
}

// TestTranscodeToJpeg_InvalidBytes 非图像字节应返回 error,不 panic。
func TestTranscodeToJpeg_InvalidBytes(t *testing.T) {
	if _, err := transcodeToJpeg([]byte("not an image")); err == nil {
		t.Errorf("expected error for non-image bytes, got nil")
	}
}

// makeTinyPNG 给 httptest 服务端返一张极小的合法 PNG。
func makeTinyPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.Set(0, 0, color.White)
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode tiny png: %v", err)
	}
	return buf.Bytes()
}

// TestDownloadImagesV2_HappyPath 正常 200 + image/png:成功落盘 + 无 failures。
func TestDownloadImagesV2_HappyPath(t *testing.T) {
	png := makeTinyPNG(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 必须看到 Referer + UA + Accept-Encoding=identity
		if r.Header.Get("User-Agent") == "" {
			t.Errorf("missing UA")
		}
		if r.Header.Get("Referer") == "" {
			t.Errorf("missing Referer")
		}
		if r.Header.Get("Accept-Encoding") != "identity" {
			t.Errorf("Accept-Encoding=%q want identity", r.Header.Get("Accept-Encoding"))
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(png)
	}))
	defer srv.Close()

	tmp := t.TempDir()
	imgs, failures, err := DownloadImagesV2(context.Background(), tmp, []string{srv.URL + "/a.png"})
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if len(failures) != 0 {
		t.Errorf("unexpected failures: %v", failures)
	}
	if len(imgs) != 1 {
		t.Fatalf("got %d imgs want 1", len(imgs))
	}
	if filepath.Ext(imgs[0].LocalPath) != ".png" {
		t.Errorf("ext=%q want .png", filepath.Ext(imgs[0].LocalPath))
	}
	if _, err := os.Stat(imgs[0].LocalPath); err != nil {
		t.Errorf("file missing: %v", err)
	}
}

// TestDownloadImagesV2_404_NotRetried 4xx 不重试,直接进 failures。
func TestDownloadImagesV2_404_NotRetried(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		http.Error(w, "nope", http.StatusForbidden)
	}))
	defer srv.Close()

	tmp := t.TempDir()
	imgs, failures, err := DownloadImagesV2(context.Background(), tmp, []string{srv.URL + "/x.png"})
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if len(imgs) != 0 {
		t.Errorf("expected 0 imgs, got %d", len(imgs))
	}
	if len(failures) != 1 {
		t.Fatalf("expected 1 failure, got %d", len(failures))
	}
	if !strings.Contains(failures[0].Reason, "403") {
		t.Errorf("failure reason should mention HTTP 403, got %q", failures[0].Reason)
	}
	if got := atomic.LoadInt32(&hits); got != 1 {
		t.Errorf("4xx should not retry, hits=%d want 1", got)
	}
}

// TestDownloadImagesV2_5xxRetries 5xx 进入重试,3 次后落 failures。
func TestDownloadImagesV2_5xxRetries(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		http.Error(w, "boom", http.StatusBadGateway)
	}))
	defer srv.Close()

	tmp := t.TempDir()
	_, failures, err := DownloadImagesV2(context.Background(), tmp, []string{srv.URL + "/x.png"})
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if len(failures) != 1 {
		t.Fatalf("expected 1 failure, got %d", len(failures))
	}
	if got := atomic.LoadInt32(&hits); got != 3 {
		t.Errorf("5xx should retry 3 attempts total, hits=%d want 3", got)
	}
}

// TestDownloadImagesV2_PartialSuccess 一好一坏:imgs 长度 1,failures 长度 1。
func TestDownloadImagesV2_PartialSuccess(t *testing.T) {
	png := makeTinyPNG(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/good.png") {
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(png)
			return
		}
		http.Error(w, "no", http.StatusForbidden)
	}))
	defer srv.Close()

	tmp := t.TempDir()
	imgs, failures, err := DownloadImagesV2(context.Background(), tmp,
		[]string{srv.URL + "/good.png", srv.URL + "/bad.png"})
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if len(imgs) != 1 || len(failures) != 1 {
		t.Fatalf("imgs=%d failures=%d want 1/1", len(imgs), len(failures))
	}
	if failures[0].URL != srv.URL+"/bad.png" {
		t.Errorf("failure URL = %q", failures[0].URL)
	}
}

// TestDownloadImagesV2_WebpToJpeg webp 落盘前转 jpeg,扩展名变 .jpg。
// 用 PNG 字节但 Content-Type=image/webp 即可触发转码路径 — 因为 transcode 内部
// 用 image.Decode 自动嗅探格式,只要字节能解就行,不依赖真 webp 编码。
func TestDownloadImagesV2_WebpToJpeg(t *testing.T) {
	png := makeTinyPNG(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/webp")
		_, _ = w.Write(png)
	}))
	defer srv.Close()

	tmp := t.TempDir()
	imgs, _, err := DownloadImagesV2(context.Background(), tmp, []string{srv.URL + "/a.webp"})
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if len(imgs) != 1 {
		t.Fatalf("got %d imgs want 1", len(imgs))
	}
	if filepath.Ext(imgs[0].LocalPath) != ".jpg" {
		t.Errorf("ext=%q want .jpg (webp should be transcoded)", filepath.Ext(imgs[0].LocalPath))
	}
	if imgs[0].MIME != "image/jpeg" {
		t.Errorf("MIME=%q want image/jpeg", imgs[0].MIME)
	}
}

// TestDownloadImages_LegacyWrapper 老接口语义保留:全失败时返 error。
func TestDownloadImages_LegacyWrapper(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "no", http.StatusForbidden)
	}))
	defer srv.Close()
	tmp := t.TempDir()
	_, err := DownloadImages(context.Background(), tmp, []string{srv.URL + "/x.png"})
	if err == nil {
		t.Errorf("expected error when all images fail (legacy semantics)")
	}
}

// TestDownloadImages_EmptyInput 空输入返回 (nil, nil),不报错。
func TestDownloadImages_EmptyInput(t *testing.T) {
	imgs, err := DownloadImages(context.Background(), t.TempDir(), nil)
	if err != nil {
		t.Errorf("empty input should not error: %v", err)
	}
	if len(imgs) != 0 {
		t.Errorf("expected 0 imgs got %d", len(imgs))
	}
}
