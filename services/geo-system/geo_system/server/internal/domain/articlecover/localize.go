// localize.go AI 生图回流本地化:把第三方生图服务返回的远程 URL
// 下载到本地、走智能压缩管线、再返回本地可访问 URL。
//
// 为什么必须本地化:
//   - 第三方(如 duomi)返回的图片 URL 通常 24-72h 后失效,直接入库 = 死链风险
//   - 第三方带宽不稳,前端展示慢/挂
//   - 入库时也要做和上传图一致的智能压缩,统一体验
//
// 与原 handlers/media_localize.go 行为完全一致,只是从 handlers 抽出到 domain 包,
// 让 articlecover 与 handlers 都能复用,同时切断后续 worker→handlers 的循环依赖隐患。
package articlecover

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/media"
)

const (
	// remoteImageMaxBytes 单张远程图下载上限,防止极端情况打爆磁盘/内存。
	remoteImageMaxBytes = 32 * 1024 * 1024

	// remoteImageHTTPTimeout 单次 GET 超时。生图 CDN 偶发慢,给宽松点。
	remoteImageHTTPTimeout = 90 * time.Second
)

// LocalizedImage 远程图本地化结果。
type LocalizedImage struct {
	PublicURL string // 对外可访问的本地 URL,如 /uploads/<tenant>/202605/<rand>.png
	SizeBytes uint64 // 压缩落盘后的实际字节数
	MIME      string // 优先取响应 Content-Type
}

// LocalizeRemoteImage 把 remoteURL 下载、智能压缩、落到本地 uploads 目录。
//
// 入参:
//   - uploadsDir : 本地存储根目录(必须存在,app 启动期保证)
//   - publicBase : 对外 URL 前缀(通常 "/uploads")
//   - tenantID   : 用于分租户子目录
//   - remoteURL  : 第三方图片 URL
func LocalizeRemoteImage(ctx context.Context, uploadsDir, publicBase string, tenantID int64, remoteURL string) (*LocalizedImage, error) {
	if uploadsDir == "" {
		return nil, errors.New("uploads dir not configured")
	}
	if strings.TrimSpace(remoteURL) == "" {
		return nil, errors.New("remote url empty")
	}

	// 1) 下载
	ctxDL, cancel := context.WithTimeout(ctx, remoteImageHTTPTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctxDL, http.MethodGet, remoteURL, nil)
	if err != nil {
		return nil, fmt.Errorf("new request: %w", err)
	}
	req.Header.Set("User-Agent", "geo-system/1.0 (+image-localize)")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("download: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("download http %d", resp.StatusCode)
	}
	mime := resp.Header.Get("Content-Type")

	// 2) 推断扩展名
	ext := ExtFromURLOrMIME(remoteURL, mime)
	if !media.IsImageExt(ext) {
		return nil, fmt.Errorf("非图片扩展名: %q (mime=%s)", ext, mime)
	}

	// 3) 分配落盘路径
	relPath, fullPath, err := AllocLocalizedPath(uploadsDir, tenantID, ext)
	if err != nil {
		return nil, err
	}

	// 4) 写临时文件(限制体积),再走压缩管线
	tmpPath := fullPath + ".dl-tmp"
	if err := saveBodyLimited(tmpPath, resp.Body, remoteImageMaxBytes); err != nil {
		_ = os.Remove(tmpPath)
		return nil, err
	}
	defer os.Remove(tmpPath)

	finalSize, _, compressErr := CompressImage(tmpPath, fullPath, ext)
	if compressErr != nil {
		// 压缩失败兜底:直接 copy 原文件,保证图不丢
		cpSize, cpErr := CopyFile(tmpPath, fullPath)
		if cpErr != nil {
			return nil, fmt.Errorf("save failed: %w", cpErr)
		}
		finalSize = cpSize
	}

	publicURL := strings.TrimRight(publicBase, "/") + "/" + relPath
	return &LocalizedImage{
		PublicURL: publicURL,
		SizeBytes: uint64(finalSize),
		MIME:      mime,
	}, nil
}

// saveBodyLimited 把 r 写到 path,最多 max 字节;超过直接报错。
func saveBodyLimited(path string, r io.Reader, max int64) error {
	out, err := os.Create(path)
	if err != nil {
		return err
	}
	defer out.Close()
	n, err := io.Copy(out, io.LimitReader(r, max+1))
	if err != nil {
		return err
	}
	if n > max {
		return fmt.Errorf("远程图体积超过 %d 字节限制", max)
	}
	return nil
}

// AllocLocalizedPath 在 uploadsDir/<tenant>/<yyyymm>/ 下生成唯一文件名。
// 返回 relPath(用于拼对外 URL) 和 fullPath(用于落盘)。
func AllocLocalizedPath(uploadsDir string, tenantID int64, ext string) (string, string, error) {
	now := time.Now()
	ymm := now.Format("200601")
	dir := filepath.Join(uploadsDir, strconv.FormatInt(tenantID, 10), ymm)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", "", fmt.Errorf("mkdir: %w", err)
	}
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return "", "", fmt.Errorf("rand: %w", err)
	}
	if !media.IsImageExt(ext) {
		ext = ".png"
	}
	fname := fmt.Sprintf("%s%s", hex.EncodeToString(buf), ext)
	rel := path.Join(strconv.FormatInt(tenantID, 10), ymm, fname)
	full := filepath.Join(dir, fname)
	return rel, full, nil
}

// ExtFromURLOrMIME 推断扩展名。
// 优先级:URL path 扩展名 > Content-Type > 兜底 ".png"。
func ExtFromURLOrMIME(remoteURL, mime string) string {
	if u, err := url.Parse(remoteURL); err == nil {
		ext := strings.ToLower(filepath.Ext(u.Path))
		if media.IsImageExt(ext) {
			return ext
		}
	}
	main := strings.ToLower(strings.TrimSpace(strings.SplitN(mime, ";", 2)[0]))
	switch main {
	case "image/jpeg", "image/jpg":
		return ".jpg"
	case "image/png":
		return ".png"
	case "image/gif":
		return ".gif"
	case "image/webp":
		return ".webp"
	case "image/svg+xml":
		return ".svg"
	case "image/bmp":
		return ".bmp"
	case "image/x-icon", "image/vnd.microsoft.icon":
		return ".ico"
	case "image/avif":
		return ".avif"
	case "image/heic":
		return ".heic"
	}
	return ".png"
}
