// media_localize.go AI 生图回流本地化:handler 层薄壳,真正实现在 articlecover 包。
//
// 历史上这里持有完整下载+压缩+落盘代码,后来 worker / automationexec 也要复用,
// 为避免循环依赖(domain → handlers),把核心逻辑搬到 internal/domain/articlecover,
// 这里仅保留同名转发以减少 handler 内其它文件的调用面改动。
package handlers

import (
	"context"

	"github.com/yuanxujie/geo-system/internal/domain/articlecover"
)

// LocalizedImage 兼容旧调用方,等价 articlecover.LocalizedImage。
type LocalizedImage = articlecover.LocalizedImage

// LocalizeRemoteImage 委托到 articlecover.LocalizeRemoteImage。
func LocalizeRemoteImage(ctx context.Context, uploadsDir, publicBase string, tenantID int64, remoteURL string) (*LocalizedImage, error) {
	return articlecover.LocalizeRemoteImage(ctx, uploadsDir, publicBase, tenantID, remoteURL)
}
