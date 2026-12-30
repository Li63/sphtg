// media_compress.go 智能压缩:handler 层薄壳,真正实现在 articlecover 包。
//
// 上传图与 AI 生图都要走同一套压缩规则;搬到 domain 包后:
//   - imagejob worker / articlecover 自身可以直接调,无需反向依赖 handlers
//   - handlers/media.go 这边维持原有 compressImage / copyFile 名称,改动面最小
package handlers

import (
	"github.com/yuanxujie/geo-system/internal/domain/articlecover"
)

// compressImage 委托到 articlecover.CompressImage。
//
// 参数与返回值与原实现一致(size, didCompress, err)。
func compressImage(srcPath, dstPath string, ext string) (int64, bool, error) {
	return articlecover.CompressImage(srcPath, dstPath, ext)
}

// copyFile 委托到 articlecover.CopyFile。
func copyFile(src, dst string) (int64, error) {
	return articlecover.CopyFile(src, dst)
}

// IsCompressibleExt 公开版本(运维 / 监控用)。
func IsCompressibleExt(ext string) bool {
	return articlecover.IsCompressibleExt(ext)
}
