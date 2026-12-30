// Package articlecover 文章封面图自动生成服务。
//
// 把"LLM 改写 prompt → 调 imagegen 生图 → 本地化下载 + 智能压缩 → 落图库 + 写回 article.cover_url"
// 这条链路从 handlers 层抽出来,由 portal SSE 单篇生成与 automation 自动任务执行器共用,
// 避免在两处重复实现导致行为漂移。
//
// 设计要点:
//   - LocalizeRemoteImage 与 compressImage 一并搬过来,保证 AI 生图入库前与手动上传同一套压缩规则
//   - Service 把"是否需要生成"的判断交给调用方(单篇生成有用户开关、automation 模板有列字段);
//     本包只负责"生成"这一动作,不感知策略
package articlecover

import (
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"os"
	"strings"

	"golang.org/x/image/draw"
)

// 智能压缩参数(与原 handlers/media_compress.go 保持一致):
//   - 大边超过 maxLongEdge 才触发缩放,缩到 targetWidth(竖图同比例算出对应高度)
//   - JPEG 质量固定 jpegQuality(85 是行业内"几乎看不出差异"的甜点)
//   - GIF/WebP/SVG 等格式不在这里压(GIF 可能动图、WebP 标准库无 encoder、SVG 矢量)
const (
	compressMaxLongEdge = 2400
	compressTargetWidth = 1920
	compressJPEGQuality = 85
)

// CompressImage 把 srcPath 压缩并写到 dstPath。
//
// 行为:
//   - 仅对 JPEG / PNG 走解码-缩放-编码管线
//   - 其他扩展名(.gif / .webp / .svg / .bmp ...)直接 copy,不改像素
//   - 解码失败 → 原文件 copy,确保上传永不丢失(给用户的承诺优先于压缩收益)
//
// 返回最终落盘大小(字节)+ 是否真正做了压缩。
func CompressImage(srcPath, dstPath string, ext string) (int64, bool, error) {
	ext = strings.ToLower(ext)
	switch ext {
	case ".jpg", ".jpeg":
		return tryCompressJPEG(srcPath, dstPath)
	case ".png":
		return tryCompressPNG(srcPath, dstPath)
	default:
		// 其他格式不压,直接 copy:保留原始字节,避免动图/矢量损坏
		n, err := CopyFile(srcPath, dstPath)
		return n, false, err
	}
}

func tryCompressJPEG(srcPath, dstPath string) (int64, bool, error) {
	src, err := os.Open(srcPath)
	if err != nil {
		return 0, false, err
	}
	defer src.Close()

	img, err := jpeg.Decode(src)
	if err != nil {
		// 解码失败:可能是损坏文件或扩展名与实际不符;退化为 copy 模式
		_ = src.Close()
		n, copyErr := CopyFile(srcPath, dstPath)
		return n, false, copyErr
	}

	resized, didResize := resizeIfLarge(img)
	out, err := os.Create(dstPath)
	if err != nil {
		return 0, false, err
	}
	defer out.Close()
	if err := jpeg.Encode(out, resized, &jpeg.Options{Quality: compressJPEGQuality}); err != nil {
		return 0, false, fmt.Errorf("jpeg encode: %w", err)
	}
	st, err := os.Stat(dstPath)
	if err != nil {
		return 0, false, err
	}
	// JPEG quality 85 重编码本身就会减小体积,不必只在 resize 时才算"压缩"
	return st.Size(), true || didResize, nil
}

func tryCompressPNG(srcPath, dstPath string) (int64, bool, error) {
	src, err := os.Open(srcPath)
	if err != nil {
		return 0, false, err
	}
	defer src.Close()

	img, err := png.Decode(src)
	if err != nil {
		_ = src.Close()
		n, copyErr := CopyFile(srcPath, dstPath)
		return n, false, copyErr
	}

	resized, didResize := resizeIfLarge(img)
	out, err := os.Create(dstPath)
	if err != nil {
		return 0, false, err
	}
	defer out.Close()
	// PNG 用 BestCompression(最大压缩级别),CPU 多一点但产物小不少
	enc := &png.Encoder{CompressionLevel: png.BestCompression}
	if err := enc.Encode(out, resized); err != nil {
		return 0, false, fmt.Errorf("png encode: %w", err)
	}
	st, err := os.Stat(dstPath)
	if err != nil {
		return 0, false, err
	}
	return st.Size(), didResize, nil
}

// resizeIfLarge 若大边超过阈值,等比例缩到目标宽;否则返回原图。
// 用 draw.CatmullRom 做高质量重采样(比双线性锐利,比 BiLinear 慢但视觉清晰)。
func resizeIfLarge(src image.Image) (image.Image, bool) {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	long := max(w, h)
	if long <= compressMaxLongEdge {
		return src, false
	}
	// 计算新尺寸:横图按宽缩,竖图按高缩
	var nw, nh int
	if w >= h {
		nw = compressTargetWidth
		nh = h * compressTargetWidth / w
	} else {
		nh = compressTargetWidth
		nw = w * compressTargetWidth / h
	}
	dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, b, draw.Over, nil)
	return dst, true
}

// CopyFile 字节级复制 src → dst,返回复制字节数。
func CopyFile(src, dst string) (int64, error) {
	if src == dst {
		st, err := os.Stat(src)
		if err != nil {
			return 0, err
		}
		return st.Size(), nil
	}
	in, err := os.Open(src)
	if err != nil {
		return 0, err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return 0, err
	}
	defer out.Close()
	n, err := io.Copy(out, in)
	if err != nil {
		return 0, err
	}
	return n, nil
}

// IsCompressibleExt 给外部判断扩展名是否会被压缩处理(JPEG/PNG 才会)。
func IsCompressibleExt(ext string) bool {
	switch strings.ToLower(ext) {
	case ".jpg", ".jpeg", ".png":
		return true
	}
	return false
}

// 占位以防未来用 errors.Is 检查特定压缩错误
var errCompressDecodeFailed = errors.New("decode failed")

var _ = errCompressDecodeFailed
