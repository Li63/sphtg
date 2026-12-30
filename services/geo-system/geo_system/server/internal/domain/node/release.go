package node

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"go.uber.org/zap"
	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/infra/db"
)

var (
	ErrReleaseSourceUnset = errors.New("release: 未配置编译源目录(release.source_dir),无法现编现打")
	ErrReleaseGoMissing   = errors.New("release: 找不到 go 工具链(release.go_bin)")
	ErrReleaseBusy        = errors.New("release: 已有构建进行中,请稍候")
	ErrReleaseVersionUsed = errors.New("release: 该版本号已存在")
	ErrReleaseNotReady    = errors.New("release: 暂无可用发布包")
)

// ReleaseBuildConfig 发布构建参数(来自 cfg.Release + storage releases 目录)。
type ReleaseBuildConfig struct {
	SourceDir    string // server 模块根目录(含 go.mod 与 ./cmd/geo-server)
	GoBin        string // go 可执行
	OutputDir    string // 产物目录(storage/releases)
	TargetOS     string // GOOS
	TargetArch   string // GOARCH
	ToolchainDir string // 自动安装 Go 工具链的落地目录(storage/toolchain);空=禁用自动安装
	GoProxy      string // 构建时 GOPROXY(空=不覆盖宿主环境)
}

// ReleaseService 「中心现编现打」发布包构建与下发 + Go 工具链自动安装。
type ReleaseService struct {
	db  *gorm.DB
	log *zap.Logger
	cfg ReleaseBuildConfig

	toolchainDir string // 托管工具链目录(= cfg.ToolchainDir,构造期固化,后续只读)
	goProxy      string // 构建 GOPROXY(= cfg.GoProxy)

	mu       sync.Mutex
	building bool

	// Go 工具链自动安装状态(均由 mu 守护)。
	installing        bool
	installState      GoInstallState
	detectedGoVersion string
	detecting         bool // `go version` 探测进行中(单飞,避免并发轮询重复 exec)
}

// ReconcileStuckBuilds 启动时把残留的 building 记录置为 failed。
// 构建进度只在内存(s.building + runBuild goroutine),进程重启/崩溃后这些 goroutine 不复存在,
// DB 里的 building 行将永远卡住、前端永久轮询。此清扫安全:重启后绝无在途构建 goroutine。
func (s *ReleaseService) ReconcileStuckBuilds() {
	res := s.db.Model(&Release{}).Where("status = ?", ReleaseBuilding).Updates(map[string]any{
		"status":    ReleaseFailed,
		"error_msg": "构建被中断(服务重启)",
	})
	if res.Error != nil {
		s.log.Warn("reconcile stuck releases failed", zap.Error(res.Error))
		return
	}
	if res.RowsAffected > 0 {
		s.log.Info("reconciled stuck releases", zap.Int64("count", res.RowsAffected))
	}
}

func NewReleaseService(db *gorm.DB, log *zap.Logger, cfg ReleaseBuildConfig) *ReleaseService {
	if cfg.GoBin == "" {
		cfg.GoBin = "go"
	}
	if cfg.TargetOS == "" {
		cfg.TargetOS = "linux"
	}
	if cfg.TargetArch == "" {
		cfg.TargetArch = "amd64"
	}
	return &ReleaseService{
		db:           db,
		log:          log,
		cfg:          cfg,
		toolchainDir: strings.TrimSpace(cfg.ToolchainDir),
		goProxy:      strings.TrimSpace(cfg.GoProxy),
		installState: GoInstallState{Status: "idle"},
	}
}

// Target 返回目标平台串(如 linux/amd64)。
func (s *ReleaseService) Target() string { return s.cfg.TargetOS + "/" + s.cfg.TargetArch }

// Ready 中心是否具备打包条件(源目录 + go 工具链)。供 UI 判断是否可点。
func (s *ReleaseService) Ready() (bool, string) {
	if strings.TrimSpace(s.cfg.SourceDir) == "" {
		return false, "未配置编译源目录 release.source_dir"
	}
	if _, err := os.Stat(filepath.Join(s.cfg.SourceDir, "go.mod")); err != nil {
		return false, "源目录无效(缺 go.mod):" + s.cfg.SourceDir
	}
	if s.resolveGoBin() == "" {
		return false, "未找到 go 工具链:" + s.cfg.GoBin
	}
	return true, ""
}

// StartBuild 发起一次构建(异步)。立即返回 building 状态的记录,完成后状态转 ready/failed。
// centralAPI 为打包进节点 config 的中心对接地址,留空用写死默认 DefaultCentralAPI。
// changelog 为对外「更新内容」,随 fed 下发给节点/代理展示;可在构建后用 UpdateChangelog 再编辑。
func (s *ReleaseService) StartBuild(version, notes, changelog, centralAPI string, builtBy int64) (*Release, error) {
	if ok, reason := s.Ready(); !ok {
		return nil, errors.New(reason)
	}
	centralAPI = strings.TrimSpace(centralAPI)
	if centralAPI == "" {
		centralAPI = CentralAPI() // 超管未指定 → 用当前二进制编译进的默认中心地址
	}
	version = strings.TrimSpace(version)
	if version == "" {
		version = time.Now().Format("20060102-150405")
	}
	if !safeVersion(version) {
		return nil, errors.New("release: 版本号只能含字母/数字/.-_")
	}

	s.mu.Lock()
	if s.building {
		s.mu.Unlock()
		return nil, ErrReleaseBusy
	}
	if s.installing {
		s.mu.Unlock()
		return nil, errors.New("release: Go 工具链安装进行中,请稍候再打包")
	}
	// 版本唯一性
	var n int64
	if err := s.db.Model(&Release{}).Where("version = ?", version).Count(&n).Error; err != nil {
		s.mu.Unlock()
		return nil, err
	}
	if n > 0 {
		s.mu.Unlock()
		return nil, ErrReleaseVersionUsed
	}
	rel := &Release{
		Version:   version,
		Target:    s.Target(),
		Status:    ReleaseBuilding,
		Notes:     strings.TrimSpace(notes),
		Changelog: strings.TrimSpace(changelog),
		BuiltBy:   builtBy,
	}
	if err := s.db.Create(rel).Error; err != nil {
		s.mu.Unlock()
		return nil, err
	}
	s.building = true
	s.mu.Unlock()

	go s.runBuild(rel.ID, version, centralAPI)
	return rel, nil
}

// runBuild 在后台执行:交叉编译 → 组包 → sha256 → 更新记录。
func (s *ReleaseService) runBuild(id int64, version, centralAPI string) {
	// 后台 goroutine 必须自兜 panic:否则一次构建 panic 会掀翻整个中心进程(与 imagejob/embedder 一致)。
	defer func() {
		if r := recover(); r != nil {
			s.log.Error("release build panic", zap.Any("recover", r), zap.Int64("id", id))
			s.db.Model(&Release{}).Where("id = ?", id).Updates(map[string]any{
				"status":    ReleaseFailed,
				"error_msg": truncate(fmt.Sprintf("构建异常终止: %v", r), 480),
			})
		}
		s.mu.Lock()
		s.building = false
		s.mu.Unlock()
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Minute)
	defer cancel()

	filename, size, sum, err := s.buildPackage(ctx, version, centralAPI)
	if err != nil {
		s.log.Error("release build failed", zap.String("version", version), zap.Error(err))
		s.db.Model(&Release{}).Where("id = ?", id).Updates(map[string]any{
			"status":    ReleaseFailed,
			"error_msg": truncate(err.Error(), 480),
		})
		return
	}
	now := time.Now()
	s.db.Model(&Release{}).Where("id = ?", id).Updates(map[string]any{
		"status":     ReleaseReady,
		"filename":   filename,
		"size_bytes": size,
		"sha256":     sum,
		"built_at":   &now,
		"error_msg":  "",
	})
	s.log.Info("release built", zap.String("version", version), zap.String("file", filename), zap.Int64("size", size))
}

// buildPackage 真正干活:go build → 暂存目录组装 → 打 zip → 算 sha256。
func (s *ReleaseService) buildPackage(ctx context.Context, version, centralAPI string) (filename string, size int64, sum string, err error) {
	gobin := s.resolveGoBin()
	if gobin == "" {
		return "", 0, "", ErrReleaseGoMissing
	}
	// 编译前 fail-fast:校验源码树迁移集无撞号。否则孤儿 / 重复迁移会随 go:embed 打进 node 二进制,
	// 客户安装向导在 iofs 解析阶段直接报 "duplicate migration file" 起不来(连库之前就失败)。
	// 典型成因:tar 解压新发布包覆盖旧 source/ 时不删除新包没有的文件,旧版本残留的迁移成孤儿撞号。
	if err = db.ValidateSourceMigrations(s.cfg.SourceDir); err != nil {
		return "", 0, "", fmt.Errorf("迁移集校验未通过,请清理编译源目录 %s/%s 下多余的旧迁移文件后重打: %w",
			s.cfg.SourceDir, db.MigrationsSubpath, err)
	}
	// 打包前清理三端 dist 历次「覆盖式升级」残留的陈旧 bundle:中心升级用 tar 覆盖式解压不删旧文件,
	// source/cmd/geo-server/*/dist/assets 会逐版累积旧的 Vite 内容哈希包,而 geo-server 用 //go:embed
	// 把整棵 dist 嵌进二进制 → 节点发布包体积每次升级都单调变大(即便前端内容没变)。据 deploy.ps1 写的
	// 权威清单 .distfiles 把不在清单内的产物删掉,只留当前版本真正引用的文件。
	s.pruneStaleEmbedAssets()
	if err = os.MkdirAll(s.cfg.OutputDir, 0o755); err != nil {
		return "", 0, "", err
	}
	stage, err := os.MkdirTemp(s.cfg.OutputDir, ".build-")
	if err != nil {
		return "", 0, "", err
	}
	defer os.RemoveAll(stage)

	// 1. 交叉编译 geo-server(已内嵌三端 SPA)
	binName := "geo-server"
	if s.cfg.TargetOS == "windows" {
		binName += ".exe"
	}
	outBin := filepath.Join(stage, binName)
	// 把中心对接地址 + node 形态 + 版本信息编译进二进制(超管管控,代理改不了);-s -w 瘦身。
	// 版本 ldflags 与中心 deploy.ps1 对齐:否则 node 心跳上报版本 / geoctl version 都是空值。
	const modPath = "github.com/yuanxujie/geo-system"
	ldflags := "-s -w " + CentralAPILdflag(centralAPI) + " " + ModeLdflag() +
		" -X " + modPath + "/internal/pkg/version.Version=" + version +
		" -X " + modPath + "/internal/pkg/version.BuildTag=" + version
	args := []string{"build", "-trimpath", "-ldflags", ldflags, "-o", outBin}
	// 随包自带 vendor 时显式 -mod=vendor,确保离线一致用随包依赖(不因 GOFLAGS/环境差异回退到联网拉取)。
	if _, e := os.Stat(filepath.Join(s.cfg.SourceDir, "vendor", "modules.txt")); e == nil {
		args = append(args, "-mod=vendor")
	}
	args = append(args, "./cmd/geo-server")
	cmd := exec.CommandContext(ctx, gobin, args...)
	cmd.Dir = s.cfg.SourceDir
	serverEnv := append(s.goEnv(gobin),
		"GOOS="+s.cfg.TargetOS,
		"GOARCH="+s.cfg.TargetArch,
	)
	// 节点 geo-server 恒以 CGO 构建。内置 embedding 后端(fastembed-go → onnxruntime_go)带 //go:build cgo,
	// CGO=0 编出的是 backend_stub.go → embedder.NewBackend 为 nil → 节点装机走到最后一步必报
	// 「未编译进 embedding 后端 (embedder.NewBackend 未注册)」。
	// 不再用 release.cgo_enabled 当开关:历史默认与 config 示例长期是 false、运维多照抄,翻代码默认也救不了
	// 已显式写 false 的 config.yaml(yaml 显式值覆盖默认)——这正是反复出 stub 的根因。而 cgo 二进制是纯 Go 的
	// 严格超集(onnxruntime 仅在确有模型时运行期才 dlopen,不下模型就不加载,租户另配 Embedding API 也照常),
	// 恒开无副作用。为目标平台解析 C 编译器(同平台原生 gcc/clang,跨平台 zig cc),缺则 fail-fast 给安装指引,
	// 杜绝静默产出 stub 包。
	cgoEnv, label, cerr := s.cgoToolchain(s.cfg.TargetOS, s.cfg.TargetArch)
	if cerr != nil {
		return "", 0, "", cerr
	}
	serverEnv = append(serverEnv, cgoEnv...)
	s.log.Info("release: node geo-server cgo build", zap.String("toolchain", label),
		zap.String("target", s.cfg.TargetOS+"/"+s.cfg.TargetArch))
	cmd.Env = serverEnv
	if out, e := cmd.CombinedOutput(); e != nil {
		return "", 0, "", fmt.Errorf("go build 失败: %v: %s", e, truncate(string(out), 300))
	}

	// 1b. 交叉编译 geoctl 运维 CLI(纯 Go,固定 CGO=0;与中心包对齐,供运维 version / 后续迁移·重置密码)。
	ctlName := "geoctl"
	if s.cfg.TargetOS == "windows" {
		ctlName += ".exe"
	}
	ctlArgs := []string{"build", "-trimpath", "-ldflags", ldflags, "-o", filepath.Join(stage, ctlName)}
	if _, e := os.Stat(filepath.Join(s.cfg.SourceDir, "vendor", "modules.txt")); e == nil {
		ctlArgs = append(ctlArgs, "-mod=vendor")
	}
	ctlArgs = append(ctlArgs, "./cmd/geoctl")
	ctlCmd := exec.CommandContext(ctx, gobin, ctlArgs...)
	ctlCmd.Dir = s.cfg.SourceDir
	ctlCmd.Env = append(s.goEnv(gobin),
		"GOOS="+s.cfg.TargetOS,
		"GOARCH="+s.cfg.TargetArch,
		"CGO_ENABLED=0", // geoctl 无 onnxruntime 依赖,纯 Go 出更小、跨平台更稳的二进制
	)
	if out, e := ctlCmd.CombinedOutput(); e != nil {
		return "", 0, "", fmt.Errorf("go build geoctl 失败: %v: %s", e, truncate(string(out), 300))
	}

	// 2. 组装随包文件(中心地址已编译进二进制,不进 config)。.sh 标记可执行(zip 保留 unix 权限)。
	type stageFile struct {
		name string
		body string
		exec bool
	}
	for _, f := range []stageFile{
		{"config.example.yaml", nodeConfigTemplate, false},
		{"start.sh", nodeStartSh, true},
		{"stop.sh", nodeStopSh, true},
		{"restart.sh", nodeRestartSh, true},
		{"start.ps1", nodeStartPs1, false},
		{"VERSION", version + "\n", false},
		{"README.txt", fmt.Sprintf(nodeReadme, version, s.Target()), false},
	} {
		mode := os.FileMode(0o644)
		if f.exec {
			mode = 0o755
		}
		if e := os.WriteFile(filepath.Join(stage, f.name), []byte(f.body), mode); e != nil {
			return "", 0, "", e
		}
	}

	// 2a. storage 运行时骨架(与中心包对齐;geo-server 也会按需创建,这里预置避免首启边角与权限困惑)。
	for _, sub := range []string{"logs", "tmp", "uploads", "vectors"} {
		d := filepath.Join(stage, "storage", sub)
		if e := os.MkdirAll(d, 0o755); e != nil {
			return "", 0, "", e
		}
		if e := os.WriteFile(filepath.Join(d, ".gitkeep"), nil, 0o644); e != nil {
			return "", 0, "", e
		}
	}

	// 2b. 自有域名 HTTPS 随包资产(deploy/nginx 站点模板 + deploy/scripts 自动签脚本 + 接入文档)。
	//     让代理独立部署后,旗下企业客户能用「自己的域名」做 AI 官网并自动签 HTTPS(纯节点本地)。
	for _, a := range nodeDeployAssets() {
		dest := filepath.Join(stage, filepath.FromSlash(a.path))
		if e := os.MkdirAll(filepath.Dir(dest), 0o755); e != nil {
			return "", 0, "", e
		}
		mode := os.FileMode(0o644)
		if a.exec {
			mode = 0o755 // .sh 需可执行(zip 保留 unix 权限;解压后即可直接跑)
		}
		if e := os.WriteFile(dest, []byte(a.body), mode); e != nil {
			return "", 0, "", e
		}
	}

	// 3. 打 zip
	filename = fmt.Sprintf("geo-node-%s.zip", version)
	zipPath := filepath.Join(s.cfg.OutputDir, filename)
	if e := zipDir(stage, zipPath); e != nil {
		return "", 0, "", e
	}

	// 4. sha256 + size
	sum, size, err = sha256File(zipPath)
	if err != nil {
		return "", 0, "", err
	}
	return filename, size, sum, nil
}

// List 全部构建记录(新→旧)。
func (s *ReleaseService) List(page, pageSize int) ([]Release, int64, error) {
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 || pageSize > 200 {
		pageSize = 20
	}
	var total int64
	if err := s.db.Model(&Release{}).Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []Release
	if err := s.db.Order("id DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

// Delete 删除一个发布包:磁盘产物 + DB 记录。building 状态不允许删除(可能正在写文件)。
// 磁盘文件删除失败仅记日志、不阻断删 DB 记录(文件可能已被手工清理,否则记录将永远删不掉)。
func (s *ReleaseService) Delete(version string) error {
	version = strings.TrimSpace(version)
	if version == "" {
		return errors.New("release: version required")
	}
	var rel Release
	if err := s.db.Where("version = ?", version).First(&rel).Error; err != nil {
		return err
	}
	if rel.Status == ReleaseBuilding {
		return errors.New("release: 构建中的发布包不可删除,请等待构建完成或失败后再删")
	}
	if rel.Filename != "" {
		if err := os.Remove(s.FilePath(&rel)); err != nil && !os.IsNotExist(err) {
			s.log.Warn("delete release file failed", zap.String("version", version), zap.Error(err))
		}
	}
	return s.db.Where("version = ?", version).Delete(&Release{}).Error
}

// Latest 最新一个「可分发」的 ready 发布包(节点更新检查用)。
// 仅返回 distributable=true 的包:构建完成但未放量的包对节点不可见,直到超管显式开启分发。
func (s *ReleaseService) Latest() (*Release, error) {
	var rel Release
	err := s.db.Where("status = ? AND distributable = ?", ReleaseReady, true).Order("id DESC").First(&rel).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrReleaseNotReady
	}
	if err != nil {
		return nil, err
	}
	return &rel, nil
}

// SetDistributable 开启/关闭某发布包的分发。只有 ready 的包能被分发;building/failed 的包强制不可分发。
func (s *ReleaseService) SetDistributable(version string, v bool) error {
	version = strings.TrimSpace(version)
	if version == "" {
		return errors.New("release: version required")
	}
	var rel Release
	if err := s.db.Where("version = ?", version).First(&rel).Error; err != nil {
		return ErrReleaseNotReady
	}
	if v && rel.Status != ReleaseReady {
		return errors.New("release: 仅构建完成(ready)的发布包可开启分发")
	}
	return s.db.Model(&Release{}).Where("version = ?", version).Update("distributable", v).Error
}

// UpdateChangelog 构建后单独编辑某发布包的「更新内容」(changelog)。
// 打包→内部验证→敲定文案→开启分发 的闸门流程下,文案常需事后再改,故允许任意状态编辑(纯展示文案,不影响放量)。
func (s *ReleaseService) UpdateChangelog(version, changelog string) error {
	version = strings.TrimSpace(version)
	if version == "" {
		return errors.New("release: version required")
	}
	var rel Release
	if err := s.db.Where("version = ?", version).First(&rel).Error; err != nil {
		return ErrReleaseNotReady
	}
	return s.db.Model(&Release{}).Where("version = ?", version).Update("changelog", strings.TrimSpace(changelog)).Error
}

// Get 按版本取记录。
func (s *ReleaseService) Get(version string) (*Release, error) {
	var rel Release
	if err := s.db.Where("version = ?", version).First(&rel).Error; err != nil {
		return nil, ErrReleaseNotReady
	}
	return &rel, nil
}

// FilePath 产物绝对路径(下载用)。
func (s *ReleaseService) FilePath(rel *Release) string {
	return filepath.Join(s.cfg.OutputDir, rel.Filename)
}

// ── 工具 ─────────────────────────────────────────────────────────────────────

func safeVersion(v string) bool {
	for _, r := range v {
		ok := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_'
		if !ok {
			return false
		}
	}
	return true
}

// ── CGO 工具链解析(节点内置 embedding 后端需要)─────────────────────────────

// cgoToolchain 解析为 target 平台做 CGO 编译所需的环境片段(CGO_ENABLED=1 + CC/CXX)。
//
// 选择顺序:
//  1. 同平台构建:宿主原生 C 编译器(cc/gcc/clang)——最稳,无需任何额外工具。生产中心多为
//     linux/amd64 打 linux/amd64 节点,装个 gcc 即可,这是主路径。
//  2. 跨平台 / 无原生编译器:zig 作为(交叉)C 编译器(zig cc -target <triple>),与中心
//     deploy.ps1 同方案。go cgo 把 CC 当单个可执行直接 exec、不接受带空格的命令,故落地一个
//     无空格路径的 wrapper 脚本指过去。
//  3. 都没有:返回带可执行安装指引的错误,交调用方 fail-fast——不再静默产出 stub 包。
func (s *ReleaseService) cgoToolchain(targetOS, targetArch string) (env []string, label string, err error) {
	native := targetOS == runtime.GOOS && targetArch == runtime.GOARCH
	if native {
		if cc := lookPathAny("cc", "gcc", "clang"); cc != "" {
			out := []string{"CGO_ENABLED=1", "CC=" + cc}
			if cxx := lookPathAny("c++", "g++", "clang++"); cxx != "" {
				out = append(out, "CXX="+cxx)
			}
			return out, "原生 C 编译器 " + cc, nil
		}
	}
	if zig, e := exec.LookPath("zig"); e == nil {
		triple, ok := zigTriple(targetOS, targetArch)
		if !ok {
			return nil, "", fmt.Errorf("内置 embedding 需 CGO,但 zig 暂未映射目标平台 %s/%s,请在中心安装该平台原生 C 交叉编译器", targetOS, targetArch)
		}
		cc, cxx, werr := s.ensureZigWrappers(zig, triple)
		if werr != nil {
			return nil, "", fmt.Errorf("写 zig cc wrapper 失败: %w", werr)
		}
		return []string{"CGO_ENABLED=1", "CC=" + cc, "CXX=" + cxx}, "zig cc -target " + triple, nil
	}
	hint := "同平台构建:在中心装 gcc(如 `yum install gcc` 或 `apt install gcc`)后重新打包"
	if !native {
		hint = "跨平台构建:在中心装 zig 并加入 PATH(https://ziglang.org/download/,绿色解压即用)后重新打包"
	}
	return nil, "", fmt.Errorf("节点内置 embedding 后端需要 CGO,但中心未找到可用 C 编译器(gcc/clang/zig)——%s", hint)
}

// lookPathAny 返回第一个能在 PATH 找到的命令的绝对路径;都没有返回 ""。
func lookPathAny(names ...string) string {
	for _, n := range names {
		if p, err := exec.LookPath(n); err == nil {
			return p
		}
	}
	return ""
}

// zigTriple 把 GOOS/GOARCH 映射到 zig 的 -target 三元组;不支持返回 ok=false。
func zigTriple(goos, goarch string) (string, bool) {
	switch goos + "/" + goarch {
	case "linux/amd64":
		return "x86_64-linux-gnu", true
	case "linux/arm64":
		return "aarch64-linux-gnu", true
	case "windows/amd64":
		return "x86_64-windows-gnu", true
	case "darwin/amd64":
		return "x86_64-macos", true
	case "darwin/arm64":
		return "aarch64-macos", true
	}
	return "", false
}

// ensureZigWrappers 在产物目录下确保存在把 zig 包装成无空格可执行的 cc/c++ wrapper,返回两者绝对路径。
//
// go cgo 直接 exec CC,带空格的 `zig cc -target ...` 不可用;这里按宿主 OS 写 .bat(Windows)/ sh 脚本
// (同 triple 复用,内容固定),让 CC/CXX 指到一个无空格、可执行的路径。
func (s *ReleaseService) ensureZigWrappers(zigPath, triple string) (cc, cxx string, err error) {
	dir := filepath.Join(s.cfg.OutputDir, ".cgo-wrappers")
	if err = os.MkdirAll(dir, 0o755); err != nil {
		return "", "", err
	}
	win := runtime.GOOS == "windows"
	write := func(prefix, zigSub string) (string, error) {
		var fname, body string
		if win {
			fname = prefix + "-" + triple + ".bat"
			body = "@\"" + zigPath + "\" " + zigSub + " -target " + triple + " %*\r\n"
		} else {
			fname = prefix + "-" + triple + ".sh"
			body = "#!/bin/sh\nexec \"" + zigPath + "\" " + zigSub + " -target " + triple + " \"$@\"\n"
		}
		p := filepath.Join(dir, fname)
		if e := os.WriteFile(p, []byte(body), 0o755); e != nil {
			return "", e
		}
		return p, nil
	}
	if cc, err = write("zcc", "cc"); err != nil {
		return "", "", err
	}
	if cxx, err = write("zcxx", "c++"); err != nil {
		return "", "", err
	}
	return cc, cxx, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// pruneStaleEmbedAssets 清理编译源里三端 dist 历次「覆盖式升级」残留的陈旧产物。
//
// 命门:中心升级用 `tar -xzf` 覆盖式解压到既有目录,tar 不删除新包没有的旧文件,于是
// source/cmd/geo-server/<app>/dist/assets 会逐版累积旧的 Vite 内容哈希 bundle(index-旧hash.js
// 等)。geo-server 的 //go:embed <app>/dist 把整棵 dist 嵌进二进制,导致节点发布包随中心升级
// 单调膨胀(即便前端内容未变)。与「孤儿迁移撞号」同根(tar 覆盖不删)。
//
// deploy.ps1 在每次干净构建后于各 dist 根写「.distfiles」= 本次产物的权威相对路径清单。此处据
// 清单删掉 dist 下不在其中的文件,只留当前版本真正引用的 bundle。
//   - .distfiles 不在场(本修复前打的旧 source/)→ 跳过该 dist,fail-open 绝不动文件;
//   - 点文件(.distfiles 等)不参与删除——go:embed 本就忽略点文件,不计入体积。
//
// 仅删文件、不删目录;失败只记日志、不阻断打包(清理是优化,不是构建前置条件)。
func (s *ReleaseService) pruneStaleEmbedAssets() {
	for _, app := range []string{"admin-web", "agent-web", "portal-web"} {
		distDir := filepath.Join(s.cfg.SourceDir, "cmd", "geo-server", app, "dist")
		data, err := os.ReadFile(filepath.Join(distDir, ".distfiles"))
		if err != nil {
			continue // 无清单(旧包)→ fail-open 不动
		}
		keep := make(map[string]bool)
		// 去 UTF-8 BOM(Windows PowerShell 5.1 的 Set-Content -Encoding UTF8 会带 BOM)。
		for _, line := range strings.Split(stripBOM(data), "\n") {
			if p := strings.TrimSpace(strings.ReplaceAll(line, "\\", "/")); p != "" {
				keep[p] = true
			}
		}
		if len(keep) == 0 {
			continue
		}
		var pruned int
		_ = filepath.Walk(distDir, func(path string, info os.FileInfo, werr error) error {
			if werr != nil || info.IsDir() {
				return nil
			}
			rel := filepath.ToSlash(mustRel(distDir, path))
			if rel == "" || strings.HasPrefix(filepath.Base(rel), ".") {
				return nil // 跳过 .distfiles 等点文件(go:embed 本就忽略)
			}
			if !keep[rel] {
				if os.Remove(path) == nil {
					pruned++
				}
			}
			return nil
		})
		if pruned > 0 {
			s.log.Info("release: 已清理陈旧 embed dist 产物(防发布包单调膨胀)",
				zap.String("app", app), zap.Int("pruned", pruned))
		}
	}
}

// mustRel 返回 base→target 的相对路径,失败回空串(调用方按空串跳过)。
func mustRel(base, target string) string {
	r, err := filepath.Rel(base, target)
	if err != nil {
		return ""
	}
	return r
}

// stripBOM 去掉文件首部可能存在的 UTF-8 BOM(0xEF 0xBB 0xBF),返回字符串。
// Windows PowerShell 5.1 的 `Set-Content -Encoding UTF8` 会写 BOM(pwsh 7 不写),
// 用显式字节判断而非字符串字面,规避源码里出现裸 BOM。
func stripBOM(b []byte) string {
	if len(b) >= 3 && b[0] == 0xEF && b[1] == 0xBB && b[2] == 0xBF {
		b = b[3:]
	}
	return string(b)
}

// zipDir 把 srcDir 下所有文件打进 zipPath(平铺,不含 srcDir 本身)。
func zipDir(srcDir, zipPath string) error {
	zf, err := os.Create(zipPath)
	if err != nil {
		return err
	}
	defer zf.Close()
	zw := zip.NewWriter(zf)
	defer zw.Close()

	return filepath.Walk(srcDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(srcDir, path)
		if err != nil {
			return err
		}
		hdr, err := zip.FileInfoHeader(info)
		if err != nil {
			return err
		}
		hdr.Name = filepath.ToSlash(rel)
		hdr.Method = zip.Deflate
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			return err
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		_, err = io.Copy(w, f)
		return err
	})
}

// sha256File 计算文件 sha256(hex)与大小。
func sha256File(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}
