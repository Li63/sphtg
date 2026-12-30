// resolve.go 图片来源归一:把文章里的图片 URL 落成"本地磁盘绝对路径"。
//
// 为什么需要:浏览器 <input type=file> 只吃本地磁盘文件,不能喂 URL。文章里的
// 封面/插图可能是:
//   - 本机 uploads:/uploads/<tenant>/<yyyymm>/<file>(或自家绝对域名下同路径)
//     → 直接反解成磁盘路径,无需重新下载。
//   - 外链/图库 register-url:只有 URL 没有本机文件 → 调用方改用 DownloadImagesV2
//     先下到一次性 tmp 再上传(images.go)。
//   - data:/blob: → 平台编辑器一般自己能处理,不在这里反解。
package browserkit

import (
	"net/url"
	"path/filepath"
	"strings"
)

// ResolveLocalPath 把图片 web URL 反解成本地磁盘绝对路径。
//
//   - 命中本机 uploads(相对 publicBase 前缀,或任意绝对 URL 其 path 在 publicBase 下)
//     → 返回 (绝对磁盘路径, true)。
//   - 外链 http(s)/data:/blob:/无法反解 → 返回 ("", false),调用方应改走下载落盘。
//
// uploadsDir 必须是 /uploads 静态映射对应的磁盘根(app 里 = StoragePath("uploads")
// 绝对路径)。publicBase 形如 "/uploads"(允许带或不带末尾斜杠)。
// 内置防目录穿越:反解结果必须仍在 uploadsDir 之内,否则视为不可反解。
func ResolveLocalPath(imageURL, uploadsDir, publicBase string) (string, bool) {
	raw := strings.TrimSpace(imageURL)
	if raw == "" || uploadsDir == "" {
		return "", false
	}
	if strings.HasPrefix(raw, "data:") || strings.HasPrefix(raw, "blob:") {
		return "", false
	}
	base := "/" + strings.Trim(publicBase, "/") // 归一成 "/uploads"
	if base == "/" {
		return "", false
	}

	// 取出"路径部分":相对 URL 直接是 path;绝对 URL 解析出 path。
	pathPart := raw
	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil || u.Path == "" {
			return "", false
		}
		pathPart = u.Path
	}
	if !strings.HasPrefix(pathPart, base+"/") {
		// 仅 "/uploads" 本身(无具体文件)也落这里被拒。
		return "", false
	}

	rel := strings.TrimPrefix(pathPart, base+"/")
	rel = strings.TrimPrefix(rel, "/")
	if rel == "" {
		return "", false
	}
	// URL path 用 / 分隔,转成本机分隔符再 join。
	full := filepath.Join(uploadsDir, filepath.FromSlash(rel))

	// 防目录穿越:rel 里若含 ../ 把结果顶出 uploadsDir,拒绝。
	absRoot, err1 := filepath.Abs(uploadsDir)
	absFull, err2 := filepath.Abs(full)
	if err1 != nil || err2 != nil {
		return "", false
	}
	if absFull != absRoot && !strings.HasPrefix(absFull, absRoot+string(filepath.Separator)) {
		return "", false
	}
	return absFull, true
}
