package node

import (
	"archive/zip"
	"context"
	"encoding/json"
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
)

// UpdatePhase 节点自更新阶段(供前端轮询展示)。
type UpdatePhase string

const (
	UpdateIdle        UpdatePhase = "idle"        // 空闲
	UpdateDownloading UpdatePhase = "downloading" // 下载发布包中
	UpdateVerifying   UpdatePhase = "verifying"   // 校验 sha256 中
	UpdateStaging     UpdatePhase = "staging"     // 解压 + 备份中
	UpdateRestarting  UpdatePhase = "restarting"  // 已交给分离式 updater,服务即将停机替换重启
	UpdateManual      UpdatePhase = "manual"      // Windows:已备妥,待人工执行 .update\update-apply.ps1
	UpdateSucceeded   UpdatePhase = "succeeded"   // 更新成功(由重启后的新进程读取结果文件回显)
	UpdateFailed      UpdatePhase = "failed"      // 失败(已回滚)
)

// UpdateState 自更新进度快照(内存态,供 UI 轮询;重启会丢失,故关键结果落 update-result.json)。
type UpdateState struct {
	Phase          UpdatePhase `json:"phase"`
	CurrentVersion string      `json:"current_version"`
	TargetVersion  string      `json:"target_version"`
	Message        string      `json:"message"`
	Progress       int         `json:"progress"` // 下载进度 0-100(总大小未知时停在不确定值)
	Error          string      `json:"error"`
	UpdatedAt      string      `json:"updated_at"`
}

// CheckResult 检查更新结果。
type CheckResult struct {
	CurrentVersion string `json:"current_version"`
	HasUpdate      bool   `json:"has_update"`
	LatestVersion  string `json:"latest_version"`
	SizeBytes      int64  `json:"size_bytes"`
	Target         string `json:"target"`
	Changelog      string `json:"changelog"` // 新版本的更新内容(仅 HasUpdate 时有意义),节点更新页展示
	Message        string `json:"message"`
}

// updateResult update-apply 脚本落盘的最终结果(重启后的新进程读取以回显上次更新结果)。
type updateResult struct {
	Phase         string `json:"phase"`
	TargetVersion string `json:"target_version"`
	Message       string `json:"message"`
	FinishedAt    string `json:"finished_at"`
}

// UpdateService 节点自更新:从中心拉取最新「可分发」发布包并应用。
//
// Linux/macOS:全自动(下载→校验→解压→备份→分离式 updater 停机替换重启→健康检查失败回滚)。
// Windows:尽力而为(完成下载/校验/解压/备份后,生成 update-apply.ps1 提示人工执行——前台 .exe 运行中无法被覆盖)。
type UpdateService struct {
	fed            *FedClient
	currentVersion string
	healthURL      string
	deployDir      string // geo-server 所在目录
	binName        string // 主二进制文件名(含 .exe)
	ctlName        string // geoctl 文件名(含 .exe)
	log            *zap.Logger

	mu        sync.Mutex
	state     UpdateState
	running   bool
	startedAt time.Time // 本次更新起始时刻;running 卡死(脚本异常未重启)超阈值后允许重新发起
	// restartInPlace 「进程内原地重启」触发器(app 启动时注入)。替换好二进制后调它:由 app 优雅停机后
	// syscall.Exec 自换映像(PID 不变,宝塔守护无感)。nil(未注入/非 node 模式)时回落分离式 bash 重启器。
	restartInPlace func(execPath string)
}

// SetRestartTrigger 注入「进程内原地重启」触发器(app 启动时调用一次)。见 restartInPlace 字段说明。
// 注入后,Linux/macOS 自更新替换二进制后走原地 exec(不再依赖外部 bash 重启器 + 宝塔守护)。
func (s *UpdateService) SetRestartTrigger(fn func(execPath string)) {
	s.mu.Lock()
	s.restartInPlace = fn
	s.mu.Unlock()
}

// reentryStaleAfter running 标志被认为「卡死」的阈值:正常更新在数秒内就会停机重启(内存态随之清零),
// 超过此时长仍 running 说明 updater 脚本异常退出且未重启,放开重试以免永久锁死。
const reentryStaleAfter = 15 * time.Minute

// NewUpdateService 构造。currentVersion 取 version.Current().Version;healthURL 形如 http://127.0.0.1:8300/api/v1/health。
// fed 可为 nil(license 未配),此时 CheckUpdate/StartUpdate 返回明确错误。
func NewUpdateService(fed *FedClient, currentVersion, healthURL string, log *zap.Logger) *UpdateService {
	if log == nil {
		log = zap.NewNop()
	}
	deployDir := ""
	if exe, err := os.Executable(); err == nil {
		if real, e := filepath.EvalSymlinks(exe); e == nil {
			exe = real
		}
		deployDir = filepath.Dir(exe)
	}
	binName := "geo-server"
	ctlName := "geoctl"
	if runtime.GOOS == "windows" {
		binName += ".exe"
		ctlName += ".exe"
	}
	if exe, err := os.Executable(); err == nil && filepath.Base(exe) != "" {
		binName = filepath.Base(exe) // 以实际运行的二进制名为准
	}
	s := &UpdateService{
		fed:            fed,
		currentVersion: strings.TrimSpace(currentVersion),
		healthURL:      strings.TrimSpace(healthURL),
		deployDir:      deployDir,
		binName:        binName,
		ctlName:        ctlName,
		log:            log,
		state:          UpdateState{Phase: UpdateIdle, CurrentVersion: strings.TrimSpace(currentVersion)},
	}
	s.loadLastResult() // 重启后回显上次更新结果
	return s
}

// loadLastResult 读取 .update/update-result.json,把上次更新结果反映到内存 state(供重启后 UI 看到「更新成功/失败」)。
// 调用方:构造期(单线程,无需锁)与 Status()(已持锁)。不自行加锁。
func (s *UpdateService) loadLastResult() {
	if s.deployDir == "" {
		return
	}
	data, err := os.ReadFile(filepath.Join(s.deployDir, ".update", "update-result.json"))
	if err != nil {
		return
	}
	var r updateResult
	if json.Unmarshal(data, &r) != nil {
		return
	}
	switch r.Phase {
	case "succeeded":
		// 仅当结果版本与当前运行版本一致时,才确认「更新成功」(避免回滚后仍显示成功)。
		if r.TargetVersion == s.currentVersion {
			s.state.Phase = UpdateSucceeded
			s.state.TargetVersion = r.TargetVersion
			s.state.Message = "上次更新成功,当前版本 " + s.currentVersion
			s.state.UpdatedAt = r.FinishedAt
		}
	case "manual":
		// updater 已替换好二进制,但旧进程没停掉(如宝塔面板进程权限杀不动):
		// 差一次人工重启。若当前运行版本已是目标版本,说明用户已重启 → 视同成功。
		if r.TargetVersion == s.currentVersion {
			s.state.Phase = UpdateSucceeded
			s.state.TargetVersion = r.TargetVersion
			s.state.Message = "上次更新成功,当前版本 " + s.currentVersion
			s.state.UpdatedAt = r.FinishedAt
		} else {
			s.state.Phase = UpdateManual
			s.state.TargetVersion = r.TargetVersion
			s.state.Message = r.Message
			s.state.UpdatedAt = r.FinishedAt
		}
	case "failed":
		s.state.Phase = UpdateFailed
		s.state.TargetVersion = r.TargetVersion
		s.state.Error = r.Message
		s.state.Message = "上次更新失败"
		s.state.UpdatedAt = r.FinishedAt
	}
}

// Status 返回当前进度快照。
//
// 重启后的新进程内存态恒为 idle,而 update-apply 脚本在新进程起来、健康检查通过【之后】才写
// update-result.json;故 idle 态时惰性重读结果文件,让前端轮询在重启后仍能看到「更新成功/失败」,
// 不会停在 idle 死等(评审 #25)。
//
// restarting 态同样惰性重读:updater 若以 manual(旧进程杀不动,须人工重启)或 failed(替换失败)
// 收场,旧进程还活着、内存态仍停在 restarting —— 不重读则前端只能干等到 reentryStaleAfter。
// 结果文件在 runUpdate 第 5 步已清空,restarting 期间能读到的必是本轮 updater 写的。
func (s *UpdateService) Status() UpdateState {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state.Phase == UpdateIdle || s.state.Phase == UpdateRestarting {
		s.loadLastResult()
		// 本轮已出终局(manual/failed):复位 running,放开「重新更新」入口(不必等 15min 卡死阈值)。
		if s.state.Phase == UpdateManual || s.state.Phase == UpdateFailed {
			s.running = false
		}
	}
	st := s.state
	st.CurrentVersion = s.currentVersion
	return st
}

// CheckUpdate 向中心查询是否有更新。HasUpdate = 中心有可分发版本且与当前版本不同。
func (s *UpdateService) CheckUpdate() (*CheckResult, error) {
	if s.fed == nil || !s.fed.Enabled() {
		return nil, errors.New("节点未配置 license_key,无法连接中心检查更新")
	}
	latest, err := s.fed.ReleaseLatest(s.currentVersion)
	if err != nil {
		return nil, err
	}
	res := &CheckResult{CurrentVersion: s.currentVersion}
	if !latest.Available {
		res.Message = "中心暂无可分发的发布包"
		return res, nil
	}
	res.LatestVersion = latest.Version
	res.SizeBytes = latest.SizeBytes
	res.Target = latest.Target
	res.Changelog = latest.Changelog
	// 中心只会返回「最新可分发」版本;与当前运行版本不同即视为有更新(版本放量由中心控制,节点不做语义比较)。
	res.HasUpdate = strings.TrimSpace(latest.Version) != "" && latest.Version != s.currentVersion
	if res.HasUpdate {
		res.Message = "发现新版本 " + latest.Version
	} else {
		res.Message = "已是最新版本"
	}
	return res, nil
}

// StartUpdate 异步执行一次更新。已在更新中 / 无更新 / 未配 license 时返回错误。
func (s *UpdateService) StartUpdate() error {
	if s.fed == nil || !s.fed.Enabled() {
		return errors.New("节点未配置 license_key,无法连接中心更新")
	}
	if s.deployDir == "" {
		return errors.New("无法定位安装目录,更新中止")
	}
	check, err := s.CheckUpdate()
	if err != nil {
		return err
	}
	if !check.HasUpdate {
		return errors.New("已是最新版本,无需更新")
	}
	latest, err := s.fed.ReleaseLatest(s.currentVersion)
	if err != nil {
		return err
	}

	s.mu.Lock()
	// 重入保护:running 期间拒绝再次发起;但若 running 卡死超过阈值(脚本异常未重启),放开重试。
	if s.running && time.Since(s.startedAt) < reentryStaleAfter {
		s.mu.Unlock()
		return errors.New("更新已在进行中")
	}
	s.running = true
	s.startedAt = time.Now()
	s.state = UpdateState{
		Phase:          UpdateDownloading,
		CurrentVersion: s.currentVersion,
		TargetVersion:  latest.Version,
		Message:        "开始下载 " + latest.Version,
		UpdatedAt:      now(),
	}
	s.mu.Unlock()

	go s.runUpdate(latest)
	return nil
}

func (s *UpdateService) setState(phase UpdatePhase, msg string) {
	s.mu.Lock()
	s.state.Phase = phase
	s.state.Message = msg
	s.state.UpdatedAt = now()
	s.mu.Unlock()
}

func (s *UpdateService) fail(msg string, err error) {
	full := msg
	if err != nil {
		full = msg + ": " + err.Error()
	}
	s.log.Warn("node self-update failed", zap.String("msg", msg), zap.Error(err))
	s.mu.Lock()
	s.state.Phase = UpdateFailed
	s.state.Message = msg
	s.state.Error = full
	s.state.UpdatedAt = now()
	s.running = false
	s.mu.Unlock()
}

// runUpdate 全流程(在 goroutine 内)。失败时已回滚/未动二进制,绝不让节点停在坏状态。
func (s *UpdateService) runUpdate(latest *LatestRelease) {
	updateDir := filepath.Join(s.deployDir, ".update")
	if err := os.MkdirAll(updateDir, 0o755); err != nil {
		s.fail("创建更新工作目录失败", err)
		return
	}
	zipPath := filepath.Join(updateDir, "download.zip")
	_ = os.Remove(zipPath)

	// 1) 下载
	f, err := os.Create(zipPath)
	if err != nil {
		s.fail("创建下载文件失败", err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	dlErr := s.fed.DownloadRelease(ctx, latest.Version, f, func(downloaded, total int64) {
		if total > 0 {
			s.mu.Lock()
			s.state.Progress = int(downloaded * 100 / total)
			s.mu.Unlock()
		}
	})
	cancel()
	_ = f.Close()
	if dlErr != nil {
		s.fail("下载发布包失败", dlErr)
		return
	}

	// 2) 校验 sha256
	s.setState(UpdateVerifying, "校验完整性...")
	sum, _, err := sha256File(zipPath)
	if err != nil {
		s.fail("计算 sha256 失败", err)
		return
	}
	if !strings.EqualFold(sum, latest.SHA256) {
		s.fail("发布包校验失败(sha256 不匹配,可能下载损坏或被篡改)", nil)
		return
	}

	// 3) 解压到 staging
	s.setState(UpdateStaging, "解压并备份...")
	staging := filepath.Join(updateDir, "staging-"+safeFsName(latest.Version))
	_ = os.RemoveAll(staging)
	if err := unzipTo(zipPath, staging); err != nil {
		s.fail("解压发布包失败", err)
		return
	}
	if _, err := os.Stat(filepath.Join(staging, s.binName)); err != nil {
		s.fail("发布包内未找到主程序 "+s.binName, err)
		return
	}

	// 4) 备份当前二进制
	backup := filepath.Join(updateDir, "backup-"+time.Now().Format("20060102-150405"))
	if err := os.MkdirAll(backup, 0o755); err != nil {
		s.fail("创建备份目录失败", err)
		return
	}
	if err := copyFile(filepath.Join(s.deployDir, s.binName), filepath.Join(backup, s.binName)); err != nil {
		s.fail("备份当前主程序失败", err)
		return
	}
	_ = copyFile(filepath.Join(s.deployDir, s.ctlName), filepath.Join(backup, s.ctlName)) // geoctl 可选,失败不阻断

	// 5) 应用更新:先备好结果文件路径(下面三条路径——Windows manual / Linux 原地重启 / bash 回落——共用),
	//    再按平台与能力分派。
	resultFile := filepath.Join(updateDir, "update-result.json")
	_ = os.Remove(resultFile) // 清掉上次结果,避免重启后误读旧结果

	if runtime.GOOS == "windows" {
		scriptPath := filepath.Join(updateDir, "update-apply.ps1")
		if err := os.WriteFile(scriptPath, []byte(nodeUpdateApplyPs1), 0o644); err != nil {
			s.fail("写入更新脚本失败", err)
			return
		}
		s.mu.Lock()
		s.state.Phase = UpdateManual
		s.state.Progress = 100
		s.state.Message = "新版本已下载校验完毕。Windows 前台运行的 geo-server.exe 无法在运行中替换,请停止服务后以管理员执行:\n" +
			"powershell -ExecutionPolicy Bypass -File \"" + scriptPath + "\" " +
			"\"" + s.deployDir + "\" \"" + staging + "\" \"" + backup + "\" \"" + latest.Version + "\" \"" + s.healthURL + "\" \"" + s.binName + "\" \"" + s.ctlName + "\" \"" + resultFile + "\""
		s.state.UpdatedAt = now()
		s.running = false
		s.mu.Unlock()
		return
	}

	// ── 5) 应用更新(Linux/macOS):优先「进程内原地重启」── ────────────────────────────────
	// 替换二进制后由 app 注入的触发器优雅停机 + syscall.Exec 自换映像 —— PID 不变,宝塔「Go 项目管理」
	// 守护进程看不到进程消失:不会抢端口、不依赖宝塔是否会自动拉起,从根上绕开旧「分离式 bash 重启器 +
	// 守护」双重管理冲突(线上表现:更新后服务停止、需人工重启)。命门:exec 后无法回滚,故替换前必须先
	// 预检新二进制能否执行,坏二进制绝不替换线上。
	s.mu.Lock()
	restart := s.restartInPlace
	s.mu.Unlock()
	if restart != nil {
		// 5a) 预检 staging 新二进制:只跑 `-version`(无副作用,不读 config / 不连 DB / 不绑端口),
		//     失败说明二进制损坏/架构不符 → 线上二进制原封不动,旧进程继续服务。
		if err := s.preflightStaged(filepath.Join(staging, s.binName), latest.Version); err != nil {
			s.fail("新版本预检未通过(已保留旧版本,服务未受影响)", err)
			return
		}
		// 5b) 原子替换二进制(rename:运行中旧进程仍持旧 inode,不受影响)+ 刷新随包脚本/模板(不动 config 与 storage)。
		if err := s.replaceBinaries(staging); err != nil {
			s.fail("替换二进制失败(已保留旧版本)", err)
			return
		}
		s.refreshSideFiles(staging)
		// 5c) 乐观写 succeeded 结果:重启后的新进程读它回显;loadLastResult 用「结果版本==当前运行版本」
		//     二次确认,只有真换成新版本才显示成功(exec 异常 / 起了旧版本都不会误报)。
		s.writeResult(resultFile, "succeeded", latest.Version, "更新成功,当前版本 "+latest.Version)
		s.mu.Lock()
		s.state.Phase = UpdateRestarting
		s.state.Progress = 100
		s.state.Message = "新版本已就位,服务正在原地重启(进程不变,数秒内恢复),请稍候刷新页面..."
		s.state.UpdatedAt = now()
		// running 保持 true:exec 替换映像后新进程内存态自然清零;不在此放开,避免重复触发更新。
		s.mu.Unlock()
		// 5d) 触发原地重启:app 优雅停机(排空 in-flight + 关 DB/Redis)后 syscall.Exec 自换映像。
		restart(filepath.Join(s.deployDir, s.binName))
		return
	}

	// ── 5'){回落}未注入原地重启触发器(理论上 node 模式恒注入)→ 老的分离式 bash 重启器 ── ──────────
	scriptPath := filepath.Join(updateDir, "update-apply.sh")
	if err := os.WriteFile(scriptPath, []byte(nodeUpdateApplySh), 0o755); err != nil {
		s.fail("写入更新脚本失败", err)
		return
	}
	args := []string{scriptPath, s.deployDir, staging, backup, latest.Version, s.healthURL, s.binName, s.ctlName, resultFile}
	if err := s.spawnDetached("bash", args, filepath.Join(s.deployDir, "update.log")); err != nil {
		s.fail("启动更新进程失败", err)
		return
	}
	s.mu.Lock()
	s.state.Phase = UpdateRestarting
	s.state.Progress = 100
	s.state.Message = "更新已开始,服务将在数秒内停机替换并重启,请稍候刷新页面..."
	s.state.UpdatedAt = now()
	// 命门:此处【不】复位 running——updater 已分离启动,旧进程将在 ~2s 内被停机替换。
	// 若在停机前复位 running,双击/多标签页可触发第二个 updater 并发写同一二进制(评审 #3)。
	// 进程重启后内存态自然清零;异常未重启则由 reentryStaleAfter 兜底放开重试。
	s.mu.Unlock()
}

// ── 原地重启:替换前预检 + 原子替换 + 刷新随包文件 + 结果落盘 ───────────────────────────────

// preflightStaged 在【替换线上二进制之前】校验 staging 里的新二进制能否起来:只跑 `-version`
// (无任何副作用,不读 config / 不连 DB / 不绑端口),据退出码 + 版本输出判定。
//
// 命门:进程内原地 exec 后无法回滚,故必须在动线上二进制【之前】挡住坏二进制(损坏/架构不符);
// 预检失败时线上二进制原封不动,旧进程继续服务。
func (s *UpdateService) preflightStaged(binPath, wantVer string) error {
	if _, err := os.Stat(binPath); err != nil {
		return fmt.Errorf("staging 缺少 %s: %w", s.binName, err)
	}
	if err := os.Chmod(binPath, 0o755); err != nil {
		s.log.Warn("preflight chmod 失败(继续尝试执行)", zap.Error(err))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, binPath, "-version").CombinedOutput()
	if err != nil {
		return fmt.Errorf("新二进制无法执行(可能损坏/架构不符): %v: %s", err, strings.TrimSpace(string(out)))
	}
	if v := strings.TrimSpace(wantVer); v != "" && !strings.Contains(string(out), v) {
		return fmt.Errorf("新二进制版本输出不含期望版本 %q(实得:%s)", v, strings.TrimSpace(string(out)))
	}
	return nil
}

// replaceBinaries 原子替换主二进制(geoctl 尽力而为)。运行中旧进程仍持旧 inode,不受替换影响。
func (s *UpdateService) replaceBinaries(staging string) error {
	if err := atomicReplace(filepath.Join(staging, s.binName), filepath.Join(s.deployDir, s.binName)); err != nil {
		return err
	}
	ctlSrc := filepath.Join(staging, s.ctlName)
	if _, err := os.Stat(ctlSrc); err == nil {
		if err := atomicReplace(ctlSrc, filepath.Join(s.deployDir, s.ctlName)); err != nil {
			s.log.Warn("替换 geoctl 失败(不阻断更新)", zap.Error(err))
		}
	}
	return nil
}

// atomicReplace 同目录 rename 原子替换 dst:先把 src 拷到 dst.new 并置 +x,再 rename 覆盖 dst
// (Linux 上替换正在运行的二进制必须用 rename,绝不能 cp 覆盖,否则 ETXTBSY / 损坏)。
func atomicReplace(src, dst string) error {
	tmp := dst + ".new"
	if err := copyFile(src, tmp); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o755); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// refreshSideFiles 把随包脚本/部署模板一并刷新到安装目录(绝不动 config.yaml 与 storage);全部尽力而为。
func (s *UpdateService) refreshSideFiles(staging string) {
	for _, f := range []string{"start.sh", "stop.sh", "restart.sh", "start.ps1", "VERSION", "README.txt"} {
		src := filepath.Join(staging, f)
		if _, err := os.Stat(src); err != nil {
			continue
		}
		if err := copyFile(src, filepath.Join(s.deployDir, f)); err != nil {
			s.log.Warn("刷新随包脚本失败", zap.String("file", f), zap.Error(err))
			continue
		}
		if strings.HasSuffix(f, ".sh") {
			_ = os.Chmod(filepath.Join(s.deployDir, f), 0o755)
		}
	}
	if _, err := os.Stat(filepath.Join(staging, "deploy")); err == nil {
		if err := copyDir(filepath.Join(staging, "deploy"), filepath.Join(s.deployDir, "deploy")); err != nil {
			s.log.Warn("刷新 deploy 模板目录失败", zap.Error(err))
		}
	}
}

// copyDir 递归复制 src 目录到 dst(尽力而为;只取普通文件,保留默认权限)。
func copyDir(src, dst string) error {
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	for _, e := range entries {
		sp := filepath.Join(src, e.Name())
		dp := filepath.Join(dst, e.Name())
		if e.IsDir() {
			if err := copyDir(sp, dp); err != nil {
				return err
			}
			continue
		}
		if err := copyFile(sp, dp); err != nil {
			return err
		}
	}
	return nil
}

// writeResult 落 update-result.json(原地重启后的新进程读取以回显结果)。
func (s *UpdateService) writeResult(path, phase, ver, msg string) {
	b, err := json.Marshal(updateResult{Phase: phase, TargetVersion: ver, Message: msg, FinishedAt: now()})
	if err != nil {
		return
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		s.log.Warn("写 update-result.json 失败", zap.Error(err))
	}
}

// ── 工具 ───────────────────────────────────────────────────────────────────────

func now() string { return time.Now().Format("2006-01-02 15:04:05") }

// safeFsName 把版本号清成可作目录名(去掉路径分隔符等)。
func safeFsName(v string) string {
	v = strings.TrimSpace(v)
	var b strings.Builder
	for _, r := range v {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "ver"
	}
	return b.String()
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// unzipTo 解压 zip 到 dest 目录(保留 unix 权限位;防 zip-slip 路径穿越)。
func unzipTo(zipPath, dest string) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer zr.Close()
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return err
	}
	destAbs, err := filepath.Abs(dest)
	if err != nil {
		return err
	}
	for _, f := range zr.File {
		target := filepath.Join(dest, filepath.FromSlash(f.Name))
		// 防 zip-slip:解压目标必须落在 dest 内
		if rel, err := filepath.Rel(destAbs, target); err != nil || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) || rel == ".." {
			return fmt.Errorf("非法的压缩包路径: %s", f.Name)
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
		// 只取普通权限位(.Perm() = & 0o777),剥掉 setuid/setgid/sticky——
		// 绝不从发布包继承特权位(纵深防御:即便中心被植入也不会落地 setuid-root 后门,评审 #5)。
		mode := f.Mode().Perm()
		if mode == 0 {
			mode = 0o644
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
		if err != nil {
			rc.Close()
			return err
		}
		if _, err := io.Copy(out, rc); err != nil {
			out.Close()
			rc.Close()
			return err
		}
		out.Close()
		rc.Close()
	}
	return nil
}

// spawnDetached 以「脱离父进程会话」的方式启动 updater(平台相关属性见 update_unix.go / update_windows.go),
// 这样在 updater 停掉本 geo-server 后仍能继续完成替换与重启。输出重定向到 logPath。
func (s *UpdateService) spawnDetached(name string, args []string, logPath string) error {
	cmd := exec.Command(name, args...)
	cmd.Dir = s.deployDir
	if logPath != "" {
		if lf, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
			cmd.Stdout = lf
			cmd.Stderr = lf
			defer lf.Close()
		}
	}
	cmd.SysProcAttr = detachSysProcAttr()
	if err := cmd.Start(); err != nil {
		return err
	}
	// 不 Wait:让 updater 在后台独立完成。Release 释放父侧资源句柄。
	go func() { _ = cmd.Wait() }()
	return nil
}
