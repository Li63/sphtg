// toolchain.go 「中心自动安装 Go 工具链」(P6.2 增强)。
//
// 背景:发布包要在中心「现编现打」,需宿主装有 Go。很多服务器没有预装,
// 超管手动装 + 配 PATH 很折腾。本文件让中心一键自动安装:
//
//	取官方校验信息(sha256) → 从所选镜像源下载归档 → 校验完整性 →
//	安全解压到 storage/toolchain/go → go version 验证 → 自动被 ReleaseService 采用。
//
// 安装产物落在 storage 内(self-contained),ReleaseService.resolveGoBin 会优先用 PATH 里的 go,
// 没有则回落到这套托管工具链,无需改 PATH 或重启。镜像源可选(中国大陆访问优化)。
package node

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"go.uber.org/zap"
)

// defaultGoVersion 当无法从源码 go.mod 推断时的兜底版本(与本仓库 go.mod 对齐)。
const defaultGoVersion = "1.25.0"

// maxExtractFile 单文件解压上限(防解压炸弹);Go 归档单文件远小于此。
const maxExtractFile = int64(1) << 30 // 1 GiB

var (
	goVersionRe    = regexp.MustCompile(`^[0-9]+\.[0-9]+(\.[0-9]+)?$`)
	goModVersionRe = regexp.MustCompile(`(?m)^go[ \t]+([0-9]+\.[0-9]+(?:\.[0-9]+)?)`)
)

// installHTTPClient 安装下载用;不设 Client 级超时,由 context 统一控制取消/超时。
var installHTTPClient = &http.Client{}

// goChecksumSources 官方校验信息(?mode=json)来源,按序尝试。
// 即使从第三方镜像下载归档,sha256 一律取自官方,确保完整性可信。
// golang.google.cn 在中国大陆可达且为官方数据,优先。
var goChecksumSources = []string{
	"https://golang.google.cn/dl/?mode=json&include=all",
	"https://go.dev/dl/?mode=json&include=all",
}

// GoMirror 一个可选的 Go 归档下载镜像。BaseURL 末尾带斜杠,拼上归档文件名即完整地址。
type GoMirror struct {
	Key     string `json:"key"`
	Name    string `json:"name"`
	BaseURL string `json:"base_url"`
}

// goMirrors 内置可选镜像源(中国大陆优先,官方垫底)。
var goMirrors = []GoMirror{
	{Key: "googlecn", Name: "官方·中国镜像 (golang.google.cn)", BaseURL: "https://golang.google.cn/dl/"},
	{Key: "aliyun", Name: "阿里云", BaseURL: "https://mirrors.aliyun.com/golang/"},
	{Key: "huaweicloud", Name: "华为云", BaseURL: "https://mirrors.huaweicloud.com/golang/"},
	{Key: "ustc", Name: "中科大 USTC", BaseURL: "https://mirrors.ustc.edu.cn/golang/"},
	{Key: "nju", Name: "南京大学 NJU", BaseURL: "https://mirrors.nju.edu.cn/golang/"},
	{Key: "official", Name: "官方 (go.dev)", BaseURL: "https://go.dev/dl/"},
}

func mirrorByKey(key string) (GoMirror, bool) {
	for _, m := range goMirrors {
		if m.Key == key {
			return m, true
		}
	}
	return GoMirror{}, false
}

// GoInstallState 安装进度(供 UI 轮询)。
type GoInstallState struct {
	Status       string     `json:"status"` // idle|downloading|extracting|verifying|done|failed
	Version      string     `json:"version"`
	Mirror       string     `json:"mirror"`
	Message      string     `json:"message"`
	Percent      int        `json:"percent"` // 0..100(仅下载阶段有意义)
	DownloadedMB float64    `json:"downloaded_mb"`
	TotalMB      float64    `json:"total_mb"`
	StartedAt    *time.Time `json:"started_at,omitempty"`
	FinishedAt   *time.Time `json:"finished_at,omitempty"`
}

// ToolchainInfo 工具链总览(发布状态接口返回,驱动前端安装面板)。
type ToolchainInfo struct {
	HostOS        string         `json:"host_os"`
	HostArch      string         `json:"host_arch"`
	Installed     bool           `json:"installed"`
	GoBin         string         `json:"go_bin"`
	GoVersion     string         `json:"go_version"`
	Managed       bool           `json:"managed"`     // 当前 go 是否中心自动安装的托管工具链
	RequiredGo    string         `json:"required_go"` // 源码 go.mod 要求的最低版本
	GoProxy       string         `json:"go_proxy"`
	Mirrors       []GoMirror     `json:"mirrors"`
	DefaultMirror string         `json:"default_mirror"`
	Install       GoInstallState `json:"install"`
}

// ── 工具链解析(供 Ready/build 使用) ─────────────────────────────────────────

// managedGoBin 托管(自动安装)工具链的 go 可执行路径;未配置安装目录返回空。
func (s *ReleaseService) managedGoBin() string {
	if strings.TrimSpace(s.toolchainDir) == "" {
		return ""
	}
	name := "go"
	if runtime.GOOS == "windows" {
		name = "go.exe"
	}
	return filepath.Join(s.toolchainDir, "go", "bin", name)
}

// resolveGoBin 解析实际可用的 go 可执行:
//  1. 中心自动安装的托管工具链(优先——它是按源码 go.mod 要求装好并验证过的版本,
//     避免宿主上更旧的 go 屏蔽刚装好的这套,导致构建踩 GOTOOLCHAIN 在线下载/版本不足);
//  2. config 指定 / PATH 中的 go。
//
// 返回 "" 表示当前无可用 go。
func (s *ReleaseService) resolveGoBin() string {
	if mb := s.managedGoBin(); mb != "" {
		if fi, err := os.Stat(mb); err == nil && !fi.IsDir() {
			return mb
		}
	}
	if gb := strings.TrimSpace(s.cfg.GoBin); gb != "" {
		if p, err := exec.LookPath(gb); err == nil {
			return p
		}
	}
	return ""
}

// goEnv 构造执行 go 命令的环境变量。
//
// 对所有 go 一律锁 GOTOOLCHAIN=local:本项目随包自带 vendor、设计为离线确定性构建,
// 绝不在打包时因 go.mod 的 go 指令高于宿主 go 而静默联网下载 toolchain(离线/无 GOPROXY 时
// 那会变成令人费解的网络失败)。宿主 go 版本不足时,local 会给出清晰的 "requires go >= x" 错误。
// 使用托管工具链时,额外把 GOROOT/GOPATH/GOCACHE 落在 storage 内,不依赖宿主 HOME 可写。
func (s *ReleaseService) goEnv(gobin string) []string {
	// 剔除宿主可能已设的 CGO_ENABLED/CC/CXX:构建侧(buildPackage)会按目标平台显式设定它们。
	// os/exec 对重复 key 取最后一个,append 本就能覆盖;这里显式剔除让结果不依赖该语义、意图更清晰,
	// 也避免宿主某个错误的 CC 残留串味到交叉编译。
	var env []string
	for _, e := range os.Environ() {
		if strings.HasPrefix(e, "CGO_ENABLED=") || strings.HasPrefix(e, "CC=") || strings.HasPrefix(e, "CXX=") {
			continue
		}
		env = append(env, e)
	}
	if p := strings.TrimSpace(s.goProxy); p != "" {
		env = append(env, "GOPROXY="+p)
	}
	env = append(env, "GOTOOLCHAIN=local")
	if mb := s.managedGoBin(); mb != "" && gobin == mb {
		env = append(env,
			"GOROOT="+filepath.Join(s.toolchainDir, "go"),
			"GOPATH="+filepath.Join(s.toolchainDir, "gopath"),
			"GOCACHE="+filepath.Join(s.toolchainDir, "gocache"),
		)
	}
	return env
}

// ── 状态总览 ─────────────────────────────────────────────────────────────────

// ToolchainState 工具链总览 + 安装进度。
func (s *ReleaseService) ToolchainState() ToolchainInfo {
	gobin := s.resolveGoBin()
	mb := s.managedGoBin()
	info := ToolchainInfo{
		HostOS:        runtime.GOOS,
		HostArch:      runtime.GOARCH,
		Installed:     gobin != "",
		GoBin:         gobin,
		Managed:       gobin != "" && gobin == mb,
		RequiredGo:    s.requiredGoVersion(),
		GoProxy:       strings.TrimSpace(s.goProxy),
		Mirrors:       goMirrors,
		DefaultMirror: goMirrors[0].Key,
	}

	s.mu.Lock()
	info.Install = s.installState
	ver := s.detectedGoVersion
	// 单飞:仅一个调用方真正去 exec `go version`,并发轮询的其余调用方复用缓存(暂为空也无妨,下次即填充)。
	needDetect := gobin != "" && ver == "" && !s.detecting
	if needDetect {
		s.detecting = true
	}
	s.mu.Unlock()

	if needDetect {
		ver = s.detectGoVersion(gobin)
	}
	info.GoVersion = ver
	return info
}

// detectGoVersion 运行 `go version` 取版本串并缓存(失败返回空)。调用方须先抢到 s.detecting 单飞标记。
func (s *ReleaseService) detectGoVersion(gobin string) string {
	defer func() {
		s.mu.Lock()
		s.detecting = false
		s.mu.Unlock()
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, gobin, "version")
	cmd.Env = s.goEnv(gobin)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return ""
	}
	v := strings.TrimSpace(string(out))
	s.mu.Lock()
	s.detectedGoVersion = v
	s.mu.Unlock()
	return v
}

// requiredGoVersion 从源码 go.mod 的 `go` 指令读出要求的最低版本(如 1.25.0);读不到返回空。
func (s *ReleaseService) requiredGoVersion() string {
	if strings.TrimSpace(s.cfg.SourceDir) == "" {
		return ""
	}
	b, err := os.ReadFile(filepath.Join(s.cfg.SourceDir, "go.mod"))
	if err != nil {
		return ""
	}
	if m := goModVersionRe.FindSubmatch(b); m != nil {
		return string(m[1])
	}
	return ""
}

// ── 安装编排 ─────────────────────────────────────────────────────────────────

// InstallGoToolchain 异步发起一次自动安装。立即返回;进度经 ToolchainState 轮询查看。
// mirrorKey 空 → 用默认镜像;version 空 → 跟随源码 go.mod,再不行用兜底默认版本。
func (s *ReleaseService) InstallGoToolchain(mirrorKey, version string) error {
	if strings.TrimSpace(s.toolchainDir) == "" {
		return errors.New("release: 未配置工具链安装目录,无法自动安装")
	}
	var mirror GoMirror
	if key := strings.TrimSpace(mirrorKey); key == "" {
		mirror = goMirrors[0]
	} else if m, ok := mirrorByKey(key); ok {
		mirror = m
	} else {
		return fmt.Errorf("release: 未知镜像源 %q", mirrorKey)
	}

	version = normalizeGoVersion(version)
	if version == "" {
		version = s.requiredGoVersion()
	}
	if version == "" {
		version = defaultGoVersion
	}
	if !goVersionRe.MatchString(version) {
		return errors.New("release: Go 版本号格式应形如 1.25.0")
	}
	// 不允许装低于源码 go.mod 要求的版本:否则下载/校验全成功,但之后每次构建都会在
	// GOTOOLCHAIN=local 下因 "requires go >= x" 硬失败,UI 却显示"安装完成",误导运维。
	if req := s.requiredGoVersion(); req != "" && compareGoVersion(version, req) < 0 {
		return fmt.Errorf("release: Go 版本不能低于源码要求 %s(填写更高版本或留空自动跟随)", req)
	}

	s.mu.Lock()
	if s.building {
		s.mu.Unlock()
		return ErrReleaseBusy
	}
	if s.installing {
		s.mu.Unlock()
		return errors.New("release: 已有 Go 工具链安装进行中,请稍候")
	}
	s.installing = true
	now := time.Now()
	s.installState = GoInstallState{
		Status:    "downloading",
		Version:   version,
		Mirror:    mirror.Name,
		Message:   "准备下载 Go " + version,
		StartedAt: &now,
	}
	s.mu.Unlock()

	go s.runInstall(mirror, version)
	return nil
}

func (s *ReleaseService) runInstall(mirror GoMirror, version string) {
	// 后台 goroutine 自兜 panic:tar/zip 解压、HTTP、文件操作均可能 panic,绝不能掀翻整个中心进程。
	defer func() {
		if r := recover(); r != nil {
			s.log.Error("go toolchain install panic", zap.Any("recover", r))
			s.mu.Lock()
			now := time.Now()
			s.installState.Status = "failed"
			s.installState.Message = truncate(fmt.Sprintf("安装异常终止: %v", r), 480)
			s.installState.FinishedAt = &now
			s.mu.Unlock()
		}
		s.mu.Lock()
		s.installing = false
		s.mu.Unlock()
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Minute)
	defer cancel()

	concrete, err := s.doInstall(ctx, mirror, version)
	if err != nil {
		s.log.Error("go toolchain install failed",
			zap.String("version", version), zap.String("mirror", mirror.Key), zap.Error(err))
		s.mu.Lock()
		now := time.Now()
		s.installState.Status = "failed"
		s.installState.Message = truncate(err.Error(), 480)
		s.installState.FinishedAt = &now
		s.mu.Unlock()
		return
	}

	s.mu.Lock()
	now := time.Now()
	s.installState.Status = "done"
	s.installState.Percent = 100
	s.installState.Version = concrete // 运维若填两段式(如 1.25),展示解析出的具体版本
	s.installState.Message = "Go " + concrete + " 安装完成,已可打包"
	s.installState.FinishedAt = &now
	s.detectedGoVersion = "" // 触发下次状态查询重新探测版本
	s.mu.Unlock()
	s.log.Info("go toolchain installed",
		zap.String("version", concrete), zap.String("dir", s.toolchainDir))
}

func (s *ReleaseService) setInstallStage(status, msg string) {
	s.mu.Lock()
	s.installState.Status = status
	s.installState.Message = msg
	if status != "downloading" {
		s.installState.Percent = 0 // 离开下载阶段复位,避免解压/校验时进度条卡在 100%
	}
	s.mu.Unlock()
}

func (s *ReleaseService) setDownloadProgress(done, total int64) {
	s.mu.Lock()
	s.installState.DownloadedMB = float64(done) / (1 << 20)
	if total > 0 {
		s.installState.TotalMB = float64(total) / (1 << 20)
		s.installState.Percent = int(done * 100 / total)
	}
	s.mu.Unlock()
}

// doInstall 执行安装,返回实际安装的具体版本(如运维填两段式 1.25,这里回 1.25.x)。
func (s *ReleaseService) doInstall(ctx context.Context, mirror GoMirror, version string) (string, error) {
	hostOS, hostArch := runtime.GOOS, runtime.GOARCH

	// 1. 取官方校验信息(具体版本 + 归档文件名 + sha256 + 大小),顺带校验该版本/平台确实发布过。
	meta, err := fetchGoFileMeta(ctx, version, hostOS, hostArch)
	if err != nil {
		return "", err
	}

	if err := os.MkdirAll(s.toolchainDir, 0o755); err != nil {
		return "", err
	}

	// 2. 下载归档到临时文件,同时计算 sha256 与进度;以官方大小为上限,防作恶镜像写满磁盘。
	tmp, err := os.CreateTemp(s.toolchainDir, ".godl-*")
	if err != nil {
		return "", err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)

	url := strings.TrimRight(mirror.BaseURL, "/") + "/" + meta.Filename
	sum, derr := s.download(ctx, url, tmp, meta.Size)
	_ = tmp.Close()
	if derr != nil {
		return "", fmt.Errorf("下载失败(%s): %w", url, derr)
	}

	// 3. 校验完整性(sha256 锚定官方,镜像被篡改/损坏在此拦下,绝不进入解压)。
	s.setInstallStage("verifying", "校验完整性 (sha256)")
	if !strings.EqualFold(sum, meta.SHA256) {
		return "", fmt.Errorf("sha256 校验不匹配:期望 %s,实际 %s(下载可能损坏或被篡改)", meta.SHA256, sum)
	}

	// 4. 解压到临时目录后原子替换,避免半成品污染。
	s.setInstallStage("extracting", "解压 Go 工具链")
	extractDir, err := os.MkdirTemp(s.toolchainDir, ".goex-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(extractDir)

	if strings.HasSuffix(meta.Filename, ".zip") {
		if err := extractZip(tmpPath, extractDir); err != nil {
			return "", fmt.Errorf("解压 zip 失败: %w", err)
		}
	} else {
		if err := extractTarGz(tmpPath, extractDir); err != nil {
			return "", fmt.Errorf("解压 tar.gz 失败: %w", err)
		}
	}

	srcGo := filepath.Join(extractDir, "go")
	if fi, err := os.Stat(srcGo); err != nil || !fi.IsDir() {
		return "", errors.New("归档结构异常:未找到顶层 go/ 目录")
	}
	dstGo := filepath.Join(s.toolchainDir, "go")
	if err := os.RemoveAll(dstGo); err != nil {
		return "", fmt.Errorf("清理旧工具链失败: %w", err)
	}
	if err := os.Rename(srcGo, dstGo); err != nil {
		// 跨设备 rename 兜底(extractDir 与目标同目录,通常不会触发):整树复制。
		if cerr := copyTree(srcGo, dstGo); cerr != nil {
			return "", fmt.Errorf("安装到 %s 失败: %v / %v", dstGo, err, cerr)
		}
	}

	// 5. 验证 go 可执行(以解析出的具体版本核对)。
	s.setInstallStage("verifying", "验证 go 可执行")
	if err := s.verifyGo(ctx, s.managedGoBin(), meta.Version); err != nil {
		// 验证失败:移除半成品,避免它在 resolveGoBin 中(托管优先)屏蔽宿主上可用的 go。
		_ = os.RemoveAll(dstGo)
		return "", err
	}
	return meta.Version, nil
}

// download 把 url 内容写入 dst,同时计算 sha256(hex)并刷新进度。
// maxBytes 为官方权威大小,>0 时据此设硬上限(留 4MiB 余量),防作恶/被劫持镜像无限写盘。
func (s *ReleaseService) download(ctx context.Context, url string, dst io.Writer, maxBytes int64) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "geo-server/release-installer")
	resp, err := installHTTPClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
		return "", fmt.Errorf("HTTP %d %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}

	limit := maxBytes
	if limit <= 0 {
		limit = 1 << 30 // 官方大小缺失时兜底约 1GiB(官方归档实际仅几十 MB)
	} else {
		limit += 4 << 20 // 4MiB 余量,容忍镜像与官方大小的细微差异
	}

	h := sha256.New()
	pw := &progressWriter{s: s, total: resp.ContentLength}
	s.setDownloadProgress(0, resp.ContentLength)
	n, err := io.Copy(io.MultiWriter(dst, h, pw), io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return "", err
	}
	if n > limit {
		return "", fmt.Errorf("下载体积超出官方归档上限(约 %d 字节),疑似镜像异常或被篡改,已中止", limit)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// verifyGo 运行 `<gobin> version` 确认工具链可用,并缓存版本串。
func (s *ReleaseService) verifyGo(ctx context.Context, gobin, version string) error {
	if fi, err := os.Stat(gobin); err != nil || fi.IsDir() {
		return fmt.Errorf("安装后未找到 go 可执行:%s", gobin)
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, gobin, "version")
	cmd.Env = s.goEnv(gobin)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("go version 执行失败: %v: %s", err, truncate(string(out), 200))
	}
	got := strings.TrimSpace(string(out))
	if !strings.Contains(got, "go version") {
		return fmt.Errorf("go version 输出异常: %s", truncate(got, 200))
	}
	// 期望形如 "go version go1.25.0 linux/amd64";带尾随空格匹配,避免 1.2 误中 1.25。
	if !strings.Contains(got, "go"+version+" ") {
		return fmt.Errorf("安装版本与预期不符:期望 go%s,实际 %q", version, truncate(got, 120))
	}
	s.mu.Lock()
	s.detectedGoVersion = got
	s.mu.Unlock()
	return nil
}

// progressWriter 计数写入器:统计已下载字节,按 ~1MB 节流刷新进度。
type progressWriter struct {
	s        *ReleaseService
	total    int64
	done     int64
	lastEmit int64
}

func (w *progressWriter) Write(p []byte) (int, error) {
	n := len(p)
	w.done += int64(n)
	if w.done-w.lastEmit >= (1<<20) || (w.total > 0 && w.done >= w.total) {
		w.lastEmit = w.done
		w.s.setDownloadProgress(w.done, w.total)
	}
	return n, nil
}

// ── 官方校验信息 ─────────────────────────────────────────────────────────────

type goFileMeta struct {
	Version  string // 解析出的具体版本(如 1.25.0),供两段式输入归一化后回填
	Filename string
	SHA256   string
	Size     int64
}

type goDLFile struct {
	Filename string `json:"filename"`
	OS       string `json:"os"`
	Arch     string `json:"arch"`
	Version  string `json:"version"`
	SHA256   string `json:"sha256"`
	Size     int64  `json:"size"`
	Kind     string `json:"kind"` // source|archive|installer
}

type goDLRelease struct {
	Version string     `json:"version"`
	Files   []goDLFile `json:"files"`
}

// fetchGoFileMeta 从官方校验源找到指定版本/平台的归档(kind=archive)的文件名/sha256/大小。
// 兼容两段式版本(如 1.25):精确匹配 go1.25.0 之外,也接受 go1.25.* 前缀并取最高补丁。
func fetchGoFileMeta(ctx context.Context, version, goos, goarch string) (goFileMeta, error) {
	wantExact := "go" + version
	twoPart := strings.Count(version, ".") == 1 // major.minor,无补丁
	var lastErr error
	for _, src := range goChecksumSources {
		releases, err := fetchGoReleases(ctx, src)
		if err != nil {
			lastErr = fmt.Errorf("访问校验源失败(%s): %w", src, err)
			continue
		}
		// 在本源内挑出匹配的最高版本(?mode=json 顺序不保证)。
		var best goDLRelease
		bestVer := ""
		for _, r := range releases {
			rv := strings.TrimPrefix(r.Version, "go")
			match := r.Version == wantExact || (twoPart && strings.HasPrefix(rv, version+"."))
			if !match {
				continue
			}
			if bestVer == "" || compareGoVersion(rv, bestVer) > 0 {
				best, bestVer = r, rv
			}
		}
		if bestVer == "" {
			lastErr = fmt.Errorf("校验源未收录 Go %s(版本号可能有误或尚未发布)", version)
			continue
		}
		for _, f := range best.Files {
			if f.Kind == "archive" && f.OS == goos && f.Arch == goarch {
				if strings.TrimSpace(f.SHA256) == "" {
					return goFileMeta{}, fmt.Errorf("校验源未提供 %s 的 sha256", f.Filename)
				}
				return goFileMeta{Version: bestVer, Filename: f.Filename, SHA256: f.SHA256, Size: f.Size}, nil
			}
		}
		return goFileMeta{}, fmt.Errorf("Go %s 不提供 %s/%s 平台的归档", bestVer, goos, goarch)
	}
	if lastErr == nil {
		lastErr = errors.New("无法获取 Go 版本校验信息")
	}
	return goFileMeta{}, lastErr
}

// compareGoVersion 比较两个点分版本号(如 1.25.0 vs 1.24.3),按数值逐段比较。
// 返回 <0 / 0 / >0。非数字段按 0 处理(本场景版本号均为干净发行号)。
func compareGoVersion(a, b string) int {
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(as) || i < len(bs); i++ {
		var x, y int
		if i < len(as) {
			x, _ = strconv.Atoi(as[i])
		}
		if i < len(bs) {
			y, _ = strconv.Atoi(bs[i])
		}
		if x != y {
			if x < y {
				return -1
			}
			return 1
		}
	}
	return 0
}

func fetchGoReleases(ctx context.Context, srcURL string) ([]goDLRelease, error) {
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, srcURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "geo-server/release-installer")
	resp, err := installHTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	// ?mode=json&include=all 返回全量历史版本×全平台,体积随时间增长(2026 实测约 2MiB);
	// 64MiB 上限留足多年余量,既防异常超大响应又不至于将来截断 JSON 导致安装永久失败。
	var out []goDLRelease
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<20)).Decode(&out); err != nil {
		return nil, err
	}
	return out, nil
}

// ── 安全解压 ─────────────────────────────────────────────────────────────────

func extractZip(src, dest string) error {
	r, err := zip.OpenReader(src)
	if err != nil {
		return err
	}
	defer r.Close()
	for _, f := range r.File {
		target, err := safeJoin(dest, f.Name)
		if err != nil {
			return err
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, fileMode(f.Mode()))
		if err != nil {
			rc.Close()
			return err
		}
		_, cerr := io.Copy(out, io.LimitReader(rc, maxExtractFile))
		out.Close()
		rc.Close()
		if cerr != nil {
			return cerr
		}
	}
	return nil
}

func extractTarGz(src, dest string) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		target, err := safeJoin(dest, hdr.Name)
		if err != nil {
			return err
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, fileMode(os.FileMode(hdr.Mode)))
			if err != nil {
				return err
			}
			_, cerr := io.Copy(out, io.LimitReader(tr, maxExtractFile))
			out.Close()
			if cerr != nil {
				return cerr
			}
		case tar.TypeSymlink, tar.TypeLink:
			if err := writeLink(hdr, target, dest); err != nil {
				return err
			}
		default:
			// 忽略字符/块设备、FIFO 等异常类型(官方 Go 归档不应出现)。
		}
	}
}

// writeLink 处理 tar 中的符号链接/硬链接,校验链接目标不逃逸 dest。
// 注意基准不同:硬链接(TypeLink)Linkname 相对归档根(与 Name 同基准);
// 符号链接(TypeSymlink)Linkname 相对链接自身所在目录。
func writeLink(hdr *tar.Header, target, dest string) error {
	link := hdr.Linkname
	hardlink := hdr.Typeflag == tar.TypeLink
	var resolved string
	switch {
	case hardlink:
		resolved = filepath.Clean(filepath.Join(dest, filepath.FromSlash(link)))
	case filepath.IsAbs(link):
		resolved = filepath.Clean(link)
	default:
		resolved = filepath.Clean(filepath.Join(filepath.Dir(target), filepath.FromSlash(link)))
	}
	if !withinDir(dest, resolved) {
		return fmt.Errorf("归档含越界链接: %s -> %s", hdr.Name, link)
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	_ = os.Remove(target)
	if hardlink {
		return os.Link(resolved, target)
	}
	return os.Symlink(link, target)
}

// safeJoin 拼路径并防 zip-slip / tar 路径穿越。
func safeJoin(dest, name string) (string, error) {
	target := filepath.Join(dest, filepath.FromSlash(name))
	if !withinDir(dest, target) {
		return "", fmt.Errorf("归档含越界路径: %s", name)
	}
	return target, nil
}

func withinDir(dir, target string) bool {
	dir = filepath.Clean(dir)
	target = filepath.Clean(target)
	if target == dir {
		return true
	}
	return strings.HasPrefix(target, dir+string(os.PathSeparator))
}

func fileMode(m os.FileMode) os.FileMode {
	if p := m.Perm(); p != 0 {
		return p
	}
	return 0o644
}

// copyTree 整树复制(跨设备 rename 兜底)。
func copyTree(src, dst string) error {
	return filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		switch {
		case info.IsDir():
			return os.MkdirAll(target, 0o755)
		case info.Mode()&os.ModeSymlink != 0:
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			_ = os.Remove(target)
			return os.Symlink(link, target)
		default:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			in, err := os.Open(path)
			if err != nil {
				return err
			}
			defer in.Close()
			out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, fileMode(info.Mode()))
			if err != nil {
				return err
			}
			_, cerr := io.Copy(out, in)
			out.Close()
			return cerr
		}
	})
}

// normalizeGoVersion 去掉可能的 go 前缀与空白,返回纯版本号(如 1.25.0)。
func normalizeGoVersion(v string) string {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(v, "go")
	return strings.TrimSpace(v)
}
