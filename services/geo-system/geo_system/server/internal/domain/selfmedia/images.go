package selfmedia

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/platform/browserkit"
)

// localizedImages 发布前把文章封面 + 正文插图统一落成本地磁盘文件(浏览器 <input type=file> 只吃本地文件)。
type localizedImages struct {
	CoverLocalPath string            // 封面本地路径(空=无)
	Inline         map[string]string // 原始URL → 本地路径
	cleanup        func()            // 删 tmp(发布完调用)
}

// localizeArticleImages 把 content 里的图 + coverURL 落地:
//   - 命中本机 /uploads 的直接反解磁盘路径(无需下载)
//   - 外链图下载到一次性 tmp 目录
//   - 封面缺失时,回退用正文第一张已落地的图当封面(按正文出现顺序,确定性)
//
// 返回的 cleanup 必须在发布结束后调用(删 tmp)。
func (s *Service) localizeArticleImages(ctx context.Context, accountID int64, content, coverURL string) (*localizedImages, error) {
	tmpDir := filepath.Join(os.TempDir(), "selfmedia-pub-"+strconv.FormatInt(accountID, 10)+"-"+strconv.FormatInt(time.Now().UnixNano(), 10))

	res := &localizedImages{Inline: map[string]string{}}
	var downloaded []browserkit.LocalImage
	res.cleanup = func() {
		browserkit.CleanupImages(tmpDir, downloaded)
		_ = os.RemoveAll(tmpDir)
	}

	// 1) 正文插图:先反解本机 uploads,余下的外链批量下载。
	// 命门:必须用 ExtractImageRefs(含 /uploads 相对路径)。生产文章的 AI 配图回填到
	// content_md 的就是相对路径,旧 ExtractImageURLs 只认 http(s) 会把它们整批丢掉 →
	// InlineImages 恒空 → publisher 解析不到本地文件把插图全剥 → 发出去全是无图文
	// (本地测试全喂绝对 http URL 测不出来)。
	urls := browserkit.ExtractImageRefs(content)
	var toDownload []string
	for _, u := range urls {
		if _, seen := res.Inline[u]; seen {
			continue
		}
		if p, ok := browserkit.ResolveLocalPath(u, s.uploadsDir, s.publicBase); ok {
			if _, err := os.Stat(p); err == nil {
				res.Inline[u] = p
				continue
			}
			// 反解出的磁盘文件不存在(已删/多机部署不同盘):绝对 URL 还能下载兜底,相对路径只能跳过。
		}
		if strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") {
			toDownload = append(toDownload, u)
		}
	}
	if len(toDownload) > 0 {
		imgs, _, _ := browserkit.DownloadImagesV2(ctx, tmpDir, toDownload)
		downloaded = append(downloaded, imgs...)
		for _, img := range imgs {
			res.Inline[img.OriginalURL] = img.LocalPath
		}
	}

	// 2) 封面:优先独立封面图;反解不到本机文件且是绝对 URL 则下载。
	if coverURL != "" {
		if p, ok := browserkit.ResolveLocalPath(coverURL, s.uploadsDir, s.publicBase); ok {
			if _, err := os.Stat(p); err == nil {
				res.CoverLocalPath = p
			}
		}
		if res.CoverLocalPath == "" && (strings.HasPrefix(coverURL, "http://") || strings.HasPrefix(coverURL, "https://")) {
			imgs, _, _ := browserkit.DownloadImagesV2(ctx, tmpDir, []string{coverURL})
			downloaded = append(downloaded, imgs...)
			if len(imgs) > 0 {
				res.CoverLocalPath = imgs[0].LocalPath
			}
		}
	}

	// 3) 封面缺失 → 回退正文首张已落地的图(**按正文出现顺序**,确定性)。
	// 不再只对 CoverRequired 平台回落:封面字段对所有 publisher 都是"有则用、无则各自兜底",
	// 这里不给,下游兜底要么是平台自动抓(不可控)、要么是从 InlineImages **map 里随手挑一张**
	// (Go map 迭代序随机 → 生产"莫名其妙的图当封面"),都不如此处按正文顺序给首图。
	if res.CoverLocalPath == "" {
		for _, u := range urls {
			if p := res.Inline[u]; p != "" {
				res.CoverLocalPath = p
				break
			}
		}
	}

	return res, nil
}
