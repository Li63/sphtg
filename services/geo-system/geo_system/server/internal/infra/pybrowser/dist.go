package pybrowser

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// dist.go:geo-pybrowser 二进制的"运行期获取"(决策#4)。
//
// 二进制不进 PyInstaller 单文件、不随节点 zip。获取顺序(supervisor.resolveBinary 调用):
//   1. 显式 BinPath
//   2. CacheDir 里已解压的产物(<cache>/geo-pybrowser/geo-pybrowser)
//   3. 本地 DistArchive(tar.gz)→ 校验 sha256 → 解压到 CacheDir(中心:archive 随 release 下发)
//   4. DistURL(节点:运行期从中心拉 tar.gz → 校验 → 解压)
//
// onedir 产物布局(build-pybrowser.sh 保证):tar.gz 内含 `geo-pybrowser/` 目录,
// 内有可执行 `geo-pybrowser` + .so/数据。解压后二进制 = <cache>/geo-pybrowser/geo-pybrowser。

const distBinDirName = "geo-pybrowser"

// distHooks 解耦的「获取进度」回调(supervisor 注入;dist.go 不反向依赖 Supervisor)。
// state:阶段切换(下载/校验/解压);progress:下载字节(total 未知时为 0)。两者均 nil-safe。
type distHooks struct {
	state    func(DistState, string)
	progress func(received, total int64)
}

func (h distHooks) onState(st DistState, msg string) {
	if h.state != nil {
		h.state(st, msg)
	}
}

func (h distHooks) onProgress(received, total int64) {
	if h.progress != nil {
		h.progress(received, total)
	}
}

// cacheStampName 记录已解压缓存所用 archive 的 sha256(写在 <cache>/geo-pybrowser/ 内,随缓存目录一并清理),
// 供下次启动比对"待解压 archive"与"缓存版本"是否一致,实现新发布包自动更新 Python(修复缓存短路致永不更新)。
const cacheStampName = ".source.sha256"

// DefaultDistDir 随 release 下发的静态分发产物根目录 <exeDir>/dist。
// deploy.ps1 的 Pack-PyBrowser 把 geo-pybrowser tar.gz 放在 <exeDir>/dist/pybrowser/(与 geo-server 同级);
// 中心自身 supervisor(defaultDistArchive)与"给节点分发的端点"(NodeDistHandler)都据此目录,确保读同一处,
// 避免历史 bug:端点曾误读 storage/dist 致节点拉取 404。
func DefaultDistDir() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	return filepath.Join(filepath.Dir(exe), "dist")
}

// defaultDistArchive 默认本地 archive 路径:<exeDir>/dist/pybrowser/geo-pybrowser-linux-amd64.tar.gz。
func defaultDistArchive() string {
	d := DefaultDistDir()
	if d == "" {
		return ""
	}
	return filepath.Join(d, "pybrowser", "geo-pybrowser-linux-amd64.tar.gz")
}

// writeCacheStamp 记录本次解压所用 archive 的 sha256,供下次启动判断缓存是否已是新版本。
func writeCacheStamp(cacheDir, sha string) {
	if cacheDir == "" || strings.TrimSpace(sha) == "" {
		return
	}
	_ = os.WriteFile(filepath.Join(cacheDir, distBinDirName, cacheStampName), []byte(strings.TrimSpace(sha)+"\n"), 0o644)
}

// readCacheStamp 读已解压缓存的 sha256 戳(不存在/为空返回空)。
func readCacheStamp(cacheDir string) string {
	if cacheDir == "" {
		return ""
	}
	raw, err := os.ReadFile(filepath.Join(cacheDir, distBinDirName, cacheStampName))
	if err != nil {
		return ""
	}
	if f := strings.Fields(string(raw)); len(f) > 0 {
		return f[0]
	}
	return ""
}

// extractToCache 把 tar.gz 解压到 cacheDir 的暂存目录,校验产出二进制后【原子替换】正式目录,返回正式二进制路径。
//
// 「先取后换」铁律:整段下载+解压全落 <cache>/.staging,只有暂存里确实拿到合格二进制,才删旧目录 + rename 换上;
// 任一步失败绝不动正式缓存目录。修复「先毁后取」——旧实现先 purge 可用缓存再下载,大包下载失败即缓存全丢、
// 运行中进程崩后无法重启。本函数把破坏性操作(删旧 + rename)压缩到下载成功之后的两步本地快操作。
func extractToCache(r io.Reader, cacheDir, sha string) (string, error) {
	if cacheDir == "" {
		return "", fmt.Errorf("cache dir 未配置")
	}
	staging := filepath.Join(cacheDir, ".staging")
	_ = os.RemoveAll(staging) // 清掉上次可能残留的半成品
	defer func() { _ = os.RemoveAll(staging) }()
	if err := extractTarGz(r, staging); err != nil {
		return "", err
	}
	stagedDir := filepath.Join(staging, distBinDirName)
	stagedBin := filepath.Join(stagedDir, distBinDirName)
	if fi, err := os.Stat(stagedBin); err != nil || fi.IsDir() {
		return "", fmt.Errorf("解压后未找到 %s/%s", distBinDirName, distBinDirName)
	}
	// 暂存已是合格新版 → 可回滚的原子替换:先把旧目录挪到 .old,再把暂存 rename 换上;成功删 .old,失败回滚 .old。
	// 对比「先 RemoveAll(final) 再 Rename」:其间若 rename 失败会同时丢掉旧版与新版;本写法保证任一单步失败后
	// final 始终指向一份合格二进制(全程同盘 rename,Linux 上即便旧二进制正被运行中进程持有也可安全 unlink)。
	final := filepath.Join(cacheDir, distBinDirName)
	old := final + ".old"
	_ = os.RemoveAll(old) // 清掉上次可能残留的 .old
	hadOld := false
	if _, e := os.Stat(final); e == nil {
		if e := os.Rename(final, old); e != nil {
			return "", fmt.Errorf("挪移旧缓存失败: %w", e)
		}
		hadOld = true
	}
	if err := os.Rename(stagedDir, final); err != nil {
		if hadOld {
			_ = os.Rename(old, final) // 回滚:恢复旧缓存,保证 final 不缺失
		}
		return "", fmt.Errorf("替换缓存目录失败: %w", err)
	}
	_ = os.RemoveAll(old) // 新版到位 → 清理旧目录(其文件若仍被运行中进程持有,Linux unlink 后 inode 保活)
	bin := filepath.Join(final, distBinDirName)
	_ = os.Chmod(bin, 0o755)
	writeCacheStamp(cacheDir, sha)
	return bin, nil
}

// localArchiveSha 取本地 archive 的期望 sha256:优先读同名 .sha256 sidecar(便宜,deploy 恒生成),
// 无 sidecar 才回算文件哈希(此时 supervisor.expectedArchiveSha 会因无 sidecar 返回空、不触发版本失效)。
func localArchiveSha(archive string) string {
	if raw, err := os.ReadFile(archive + ".sha256"); err == nil {
		if f := strings.Fields(string(raw)); len(f) > 0 {
			return f[0]
		}
	}
	if s, err := fileSha256(archive); err == nil {
		return s
	}
	return ""
}

// cachedBinary 返回 CacheDir 里已解压好的二进制路径(存在则非空)。
func cachedBinary(cacheDir string) string {
	if cacheDir == "" {
		return ""
	}
	cand := filepath.Join(cacheDir, distBinDirName, distBinDirName)
	if fi, err := os.Stat(cand); err == nil && !fi.IsDir() {
		return cand
	}
	return ""
}

// extractLocalArchive 校验 sha256(若有同名 .sha256)并把 tar.gz 解压到 cacheDir,返回二进制路径。
func extractLocalArchive(archive, cacheDir string) (string, error) {
	if archive == "" {
		return "", fmt.Errorf("dist archive 未配置")
	}
	if _, err := os.Stat(archive); err != nil {
		return "", fmt.Errorf("dist archive 不存在: %s", archive)
	}
	if err := verifySha256Sidecar(archive); err != nil {
		return "", err
	}
	f, err := os.Open(archive)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	bin, err := extractToCache(f, cacheDir, localArchiveSha(archive))
	if err != nil {
		return "", fmt.Errorf("解压 %s: %w", archive, err)
	}
	return bin, nil
}

// fetchAndExtract 从 DistURL 拉 tar.gz(节点:运行期从中心拉)→ 校验 sha256(拉 .sha256)→ 解压。
// token 非空时带 Authorization: Bearer(复用节点联邦密钥)。失败返回错误,由上层回落 Go。
// h:获取进度回调(下载/校验/解压阶段 + 字节进度),供运维面展示。
func fetchAndExtract(url, token, cacheDir string, h distHooks) (string, error) {
	if url == "" {
		return "", fmt.Errorf("dist url 未配置")
	}
	tmp, err := os.CreateTemp("", "geo-pybrowser-*.tar.gz")
	if err != nil {
		return "", err
	}
	tmpPath := tmp.Name()
	defer func() { _ = os.Remove(tmpPath) }()

	h.onState(DistDownloading, "正在从中心下载浏览器引擎…")
	if err := download(url, token, tmp, h.onProgress); err != nil {
		_ = tmp.Close()
		return "", err
	}
	_ = tmp.Close()

	// sha256 校验(拉 <url>.sha256)。fail-closed:拉不到 / 为空一律拒绝执行 —— 节点二进制完整性是安全
	// 边界,中心分发端点恒提供 .sha256(node_dist 白名单含它、build 脚本生成它);拉不到说明被中间人剥离/
	// 中心异常,绝不在无校验下解压执行远程二进制。
	h.onState(DistVerifying, "校验完整性(sha256)…")
	want, e := downloadString(url+".sha256", token)
	if e != nil {
		return "", fmt.Errorf("拉取 sha256 校验文件失败(拒绝执行未校验的远程二进制): %w", e)
	}
	if strings.TrimSpace(want) == "" {
		return "", fmt.Errorf("sha256 校验文件为空(拒绝执行未校验的远程二进制)")
	}
	got, e2 := fileSha256(tmpPath)
	if e2 != nil {
		return "", e2
	}
	if !strings.EqualFold(strings.Fields(want)[0], got) {
		return "", fmt.Errorf("sha256 不匹配: want %s got %s", strings.Fields(want)[0], got)
	}
	h.onState(DistExtracting, "解压中…")
	f, err := os.Open(tmpPath)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	return extractToCache(f, cacheDir, strings.Fields(want)[0])
}

// fetchViaFunc 节点用:经回调(fedClient 注入,X-Node-License 鉴权)下载 tar.gz 到临时文件 →
// 校验 sha256 → 解压到 cacheDir → 返回二进制路径。复用 extractTarGz/fileSha256。
// 与 fetchAndExtract(走 DistURL+Bearer)对称,但鉴权由回调内部承载,本函数不感知头部。
// fetch 回调带 onProgress(received,total) 透传下载字节;h 为本地阶段/进度回调,供运维面展示。
func fetchViaFunc(fetch func(context.Context, io.Writer, func(received, total int64)) error, fetchSha256 func(context.Context) (string, error), cacheDir string, h distHooks) (string, error) {
	if fetch == nil {
		return "", fmt.Errorf("fetch 回调未配置")
	}
	tmp, err := os.CreateTemp("", "geo-pybrowser-*.tar.gz")
	if err != nil {
		return "", err
	}
	tmpPath := tmp.Name()
	defer func() { _ = os.Remove(tmpPath) }()

	// 下载 + 校验共用一个超时窗口(发布包数十~上百 MB)。
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	h.onState(DistDownloading, "正在从中心下载浏览器引擎…")
	if err := fetch(ctx, tmp, h.onProgress); err != nil {
		_ = tmp.Close()
		return "", err
	}
	_ = tmp.Close()

	// sha256 校验(回调返回期望值)。fail-closed:回调缺失/失败/为空一律拒绝执行(同 fetchAndExtract,
	// 中心分发端点恒提供 sha256;拉不到说明被篡改/中心异常,绝不在无校验下解压执行远程二进制)。
	h.onState(DistVerifying, "校验完整性(sha256)…")
	if fetchSha256 == nil {
		return "", fmt.Errorf("未提供 sha256 校验回调(拒绝执行未校验的远程二进制)")
	}
	want, e := fetchSha256(ctx)
	if e != nil {
		return "", fmt.Errorf("拉取 sha256 校验值失败(拒绝执行未校验的远程二进制): %w", e)
	}
	if strings.TrimSpace(want) == "" {
		return "", fmt.Errorf("sha256 校验值为空(拒绝执行未校验的远程二进制)")
	}
	got, e2 := fileSha256(tmpPath)
	if e2 != nil {
		return "", e2
	}
	if !strings.EqualFold(strings.Fields(want)[0], got) {
		return "", fmt.Errorf("sha256 不匹配: want %s got %s", strings.Fields(want)[0], got)
	}
	h.onState(DistExtracting, "解压中…")
	f, err := os.Open(tmpPath)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	return extractToCache(f, cacheDir, strings.Fields(want)[0])
}

// ── 工具 ────────────────────────────────────────────────────────────────────

func extractTarGz(r io.Reader, destRoot string) error {
	if err := os.MkdirAll(destRoot, 0o755); err != nil {
		return err
	}
	gz, err := gzip.NewReader(r)
	if err != nil {
		return err
	}
	defer func() { _ = gz.Close() }()
	tr := tar.NewReader(gz)
	cleanRoot := filepath.Clean(destRoot)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		// 防 zip-slip:目标路径必须在 destRoot 之内。
		target := filepath.Join(destRoot, hdr.Name) // #nosec G305 — 下面显式校验前缀
		if !strings.HasPrefix(filepath.Clean(target), cleanRoot+string(os.PathSeparator)) &&
			filepath.Clean(target) != cleanRoot {
			return fmt.Errorf("非法 tar 路径(zip-slip): %s", hdr.Name)
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeSymlink:
			// onedir 内部可能有相对 .so 软链。仅放行指向 destRoot 之内的相对软链:拒绝绝对路径与越界相对路径。
			// 否则恶意 tar 可先建一条越界软链(其 target 自身仍在 destRoot 内、过前缀校验),再用同名 TypeReg
			// 条目经 OpenFile 跟随该软链把文件写到 destRoot 之外(symlink-follow 逃逸/任意写)。
			if filepath.IsAbs(hdr.Linkname) {
				return fmt.Errorf("非法 tar 软链(绝对路径): %s -> %s", hdr.Name, hdr.Linkname)
			}
			resolved := filepath.Clean(filepath.Join(filepath.Dir(target), hdr.Linkname))
			if resolved != cleanRoot && !strings.HasPrefix(resolved, cleanRoot+string(os.PathSeparator)) {
				return fmt.Errorf("非法 tar 软链(越界 destRoot): %s -> %s", hdr.Name, hdr.Linkname)
			}
			// 先建父目录:与 TypeReg 分支对齐,消除「软链条目先于其父目录条目出现时 os.Symlink ENOENT」的隐性依赖。
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			_ = os.Remove(target)
			if err := os.Symlink(hdr.Linkname, target); err != nil {
				return fmt.Errorf("symlink %s -> %s: %w", target, hdr.Linkname, err)
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, os.FileMode(hdr.Mode)&0o777)
			if err != nil {
				return err
			}
			if _, err := io.Copy(out, tr); err != nil { // #nosec G110 — 受控产物
				_ = out.Close()
				return err
			}
			_ = out.Close()
		}
	}
}

func verifySha256Sidecar(archive string) error {
	side := archive + ".sha256"
	raw, err := os.ReadFile(side)
	if err != nil {
		return nil // 无 sidecar → 跳过校验(本地 release 信任)
	}
	want := strings.TrimSpace(string(raw))
	if want == "" {
		return nil
	}
	got, err := fileSha256(archive)
	if err != nil {
		return err
	}
	if !strings.EqualFold(strings.Fields(want)[0], got) {
		return fmt.Errorf("dist archive sha256 不匹配: want %s got %s", strings.Fields(want)[0], got)
	}
	return nil
}

func fileSha256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// download 流式拉取 url 到 w;onProgress(可空)按 (已下载, 总大小) 回调。总大小未知时为 0。
// 超时 10min:dist 产物数十~上百 MB,5min 在弱网下会误超时。
func download(url, token string, w io.Writer, onProgress func(received, total int64)) error {
	client := &http.Client{Timeout: 10 * time.Minute}
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("下载 %s 失败: http %d", url, resp.StatusCode)
	}
	total := resp.ContentLength
	var downloaded int64
	buf := make([]byte, 256*1024)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return werr
			}
			downloaded += int64(n)
			if onProgress != nil {
				onProgress(downloaded, total)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return rerr
		}
	}
	return nil
}

func downloadString(url, token string) (string, error) {
	client := &http.Client{Timeout: 30 * time.Second}
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("http %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	return string(b), err
}
