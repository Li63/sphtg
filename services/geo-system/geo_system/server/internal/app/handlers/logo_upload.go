// logo_upload.go 品牌 Logo 安全上传:代理端与超管/节点本地 admin 共用同一 handler。
//
// 为什么不直接复用图库上传(media.go)——logo 会出现在白标公开页,安全要求更严:
//   - 仅 PNG/JPEG;明确禁止 SVG(可内联 <script> → 存储型 XSS)、禁 gif/bmp/ico 等冷门
//   - 不信任客户端 Content-Type / 原始文件名:读前 512 字节做 http.DetectContentType 真嗅探
//   - 落盘前在本包内"严格解码即重编码":解码失败一律拒绝(绝不像图库那样兜底原样保存),
//     同一次解码同时完成"校验是真图片"与"重编码净化(剥 EXIF/隐藏数据)",无双重解码契约
//   - 临时文件落在系统临时目录(非 /uploads 暴露目录),避免未净化原始字节被直接 URL 下载
//   - 大小 ≤2MB;随机文件名(crypto/rand);扩展名取自嗅探结果;独立子目录 uploads/branding/<tenant>/
//
// 配套:静态服务 /uploads 已统一加 X-Content-Type-Options: nosniff(见 app.go)。
package handlers

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
)

// LogoUploadHandler 安全 logo 上传。UploadsDir 绝对路径(服务启动期确保存在);
// PublicBase 对外 URL 前缀(默认 /uploads)。
type LogoUploadHandler struct {
	UploadsDir string
	PublicBase string
	// SubDir 落盘子目录(uploads/<SubDir>/<tenant>/<yyyymm>/);空=branding(兼容原 logo 用法)。
	// 例:营业执照等认证图片用 "cert",与品牌 logo 分目录,且同样【不入图库】(证件非创作素材)。
	SubDir string
}

const maxLogoBytes = 2 * 1024 * 1024 // 2MB

// sniffLogoExt 用真实内容嗅探确定扩展名;非许可图片类型返回 ("", false)。
// SVG 会被 DetectContentType 识别为 text/xml|text/plain 而非 image/*,在此被自然拒绝。
func sniffLogoExt(head []byte) (string, bool) {
	switch http.DetectContentType(head) {
	case "image/png":
		return ".png", true
	case "image/jpeg":
		return ".jpg", true
	default:
		return "", false
	}
}

// reencodeImage 严格解码 srcPath 并重编码写到 dstPath。
// 解码失败即返回 error(调用方据此返回 400,绝不兜底 copy 未净化文件);
// 解码成功后重新编码,顺带剥离 EXIF/隐藏数据。校验与净化是同一次解码的原子保证。
func reencodeImage(srcPath, dstPath, ext string) error {
	in, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer in.Close()
	var img image.Image
	switch ext {
	case ".png":
		img, err = png.Decode(in)
	case ".jpg":
		img, err = jpeg.Decode(in)
	default:
		return fmt.Errorf("unsupported ext %q", ext)
	}
	if err != nil {
		return err
	}
	out, err := os.Create(dstPath)
	if err != nil {
		return err
	}
	defer out.Close()
	if ext == ".png" {
		return (&png.Encoder{CompressionLevel: png.BestCompression}).Encode(out, img)
	}
	return jpeg.Encode(out, img, &jpeg.Options{Quality: 90})
}

// Upload POST <group>/branding/logo  multipart: file=<...>
// 租户隔离:代理=代理租户;超管/节点本地 admin=tenant_id 0(平台)。成功返回 {url},由前端写回品牌/设置。
func (h *LogoUploadHandler) Upload(c *gin.Context) {
	if h.UploadsDir == "" {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "uploads dir not configured"})
		return
	}
	tenantID := middleware.MustClaims(c).TenantID
	file, err := c.FormFile("file")
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请选择文件"})
		return
	}
	if file.Size > maxLogoBytes {
		c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "图片不能超过 2MB"})
		return
	}

	// 读前 512 字节做真实内容嗅探,绝不信任客户端 Content-Type / 文件名。
	src, err := file.Open()
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无法读取文件"})
		return
	}
	head := make([]byte, 512)
	n, _ := src.Read(head)
	_ = src.Close()
	ext, ok := sniffLogoExt(head[:n])
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": "仅支持 PNG / JPEG 图片(禁止 SVG 等)"})
		return
	}

	// 临时文件落系统临时目录(非 /uploads 暴露目录),避免未净化原始字节被直接 URL 下载。
	rnd := make([]byte, 8)
	if _, err := rand.Read(rnd); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	tmp := filepath.Join(os.TempDir(), "logo-"+hex.EncodeToString(rnd)+ext)
	if err := c.SaveUploadedFile(file, tmp); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	defer os.Remove(tmp)

	// 最终随机命名 + 独立子目录(扩展名取自嗅探结果,不用原始文件名,防遍历/伪装)。
	rel, full, err := h.allocLogoPath(tenantID, ext)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	// 严格解码即重编码:解码失败直接 400(不落盘未净化文件);成功则净化产物落 full。
	if err := reencodeImage(tmp, full, ext); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "图片解析失败,请更换文件"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"url": h.publicURL(rel)})
}

// allocLogoPath 在 uploads/branding/<tenant>/<yyyymm>/ 下生成唯一文件名。
func (h *LogoUploadHandler) allocLogoPath(tenantID int64, ext string) (string, string, error) {
	now := time.Now()
	ymm := now.Format("200601")
	sub := h.SubDir
	if sub == "" {
		sub = "branding"
	}
	tid := strconv.FormatInt(tenantID, 10)
	dir := filepath.Join(h.UploadsDir, sub, tid, ymm)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", "", fmt.Errorf("mkdir: %w", err)
	}
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return "", "", fmt.Errorf("rand: %w", err)
	}
	fname := hex.EncodeToString(buf) + ext
	rel := path.Join(sub, tid, ymm, fname)
	full := filepath.Join(dir, fname)
	return rel, full, nil
}

func (h *LogoUploadHandler) publicURL(rel string) string {
	base := h.PublicBase
	if base == "" {
		base = "/uploads"
	}
	return strings.TrimRight(base, "/") + "/" + rel
}
