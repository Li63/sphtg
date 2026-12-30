package customdomain

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"
)

// SetupProgress acme 安装(geo-cert-setup.sh)进度。形态对齐 browser/embedder 的 InstallProgress,前端复用渲染。
type SetupProgress struct {
	Running   bool   `json:"running"`
	Success   bool   `json:"success"`
	StartedAt string `json:"started_at,omitempty"`
	EndedAt   string `json:"ended_at,omitempty"`
	Command   string `json:"command,omitempty"`
	Output    string `json:"output,omitempty"`
	Error     string `json:"error,omitempty"`
}

// Setup 串行化执行 geo-cert-setup.sh(装 acme.sh + 注册账户 + 写 crontab),进程内单例,供轮询进度。
type Setup struct {
	mu   sync.Mutex
	prog SetupProgress
}

// setupTimeout acme 安装/试签整体超时(总闸)。脚本内每个外网步骤已各自 timeout,这里给足余量
// (官方源60 + gitee120 + 两家注册各90 + 试签180 累计远小于此),仅防脚本整体异常时兜底回收。
const setupTimeout = 12 * time.Minute

// Progress 返回当前进度快照(并发安全)。
func (s *Setup) Progress() SetupProgress {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.prog
}

// Run 在后台执行 geo-cert-setup.sh <email>。已在运行则返回错误(幂等,避免并发重复安装)。
// 立即返回,实际执行在 goroutine;通过 Progress() 轮询。
//
// env:GEO_CONFIG=configPath(脚本据此读 tls_cron_token / custom_certs_dir),
//
//	GEO_API_BASE=apiBase(本机后端,中心 8200 / 节点 8300),
//	GEO_WEBROOT=webroot(ACME HTTP-01 目录,须与 nginx 站点 /.well-known root 一致;
//	            脚本会把它写进 crontab 行,确保 cron 续期与 nginx 用同一 webroot——节点形态非默认值时尤其关键)。
func (s *Setup) Run(scriptPath, email, configPath, apiBase, webroot string) error {
	if scriptPath == "" {
		return fmt.Errorf("未找到 geo-cert-setup.sh(发布包 deploy/scripts/)")
	}
	if _, err := os.Stat(scriptPath); err != nil {
		return fmt.Errorf("geo-cert-setup.sh 不存在: %s", scriptPath)
	}
	if email == "" {
		return fmt.Errorf("缺 ACME 注册邮箱")
	}
	s.mu.Lock()
	if s.prog.Running {
		s.mu.Unlock()
		return fmt.Errorf("acme 安装正在进行中")
	}
	s.prog = SetupProgress{
		Running:   true,
		StartedAt: time.Now().Format(time.RFC3339),
		Command:   fmt.Sprintf("bash %s %s", scriptPath, email),
	}
	s.mu.Unlock()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), setupTimeout)
		defer cancel()
		cmd := exec.CommandContext(ctx, "bash", scriptPath, email)
		cmd.Env = append(os.Environ(), "GEO_CONFIG="+configPath, "GEO_API_BASE="+apiBase, "GEO_WEBROOT="+webroot)
		// 边跑边把输出累加进 progress.Output(前端 2s 轮询即可实时看到「正在 clone / 注册 / 试签…」),
		// 取代原先 CombinedOutput 跑完才一次性回显的黑盒。stdout/stderr 指向同一 writer,exec 合用一条
		// 管道单 goroutine 写,liveWriter 再用 s.mu 与 Progress() 的读互斥。
		lw := &liveWriter{s: s}
		cmd.Stdout = lw
		cmd.Stderr = lw
		err := cmd.Run()

		s.mu.Lock()
		s.prog.Running = false
		s.prog.EndedAt = time.Now().Format(time.RFC3339)
		if err != nil {
			s.prog.Success = false
			s.prog.Error = err.Error()
		} else {
			s.prog.Success = true
		}
		s.mu.Unlock()
	}()
	return nil
}

// maxLiveOutput Output 缓冲上限(只保留尾部),防长输出无限增长撑爆内存/响应。
const maxLiveOutput = 64 * 1024

// liveWriter 把子进程输出实时累加进 Setup.prog.Output;并发安全(经 s.mu)。
type liveWriter struct{ s *Setup }

func (w *liveWriter) Write(p []byte) (int, error) {
	w.s.mu.Lock()
	out := w.s.prog.Output + string(p)
	if len(out) > maxLiveOutput {
		out = out[len(out)-maxLiveOutput:]
	}
	w.s.prog.Output = out
	w.s.mu.Unlock()
	return len(p), nil
}

// scriptCandidates geo-cert-setup.sh 的候选位置(相对可执行文件目录 / 工作目录 / 常见安装目录)。
func scriptCandidates() []string {
	rel := filepath.Join("deploy", "scripts", "geo-cert-setup.sh")
	var c []string
	if exe, err := os.Executable(); err == nil {
		c = append(c, filepath.Join(filepath.Dir(exe), rel))
	}
	if cwd, err := os.Getwd(); err == nil {
		c = append(c, filepath.Join(cwd, rel))
	}
	c = append(c, "/www/geo/"+rel, "/www/wwwroot/geo/"+rel)
	return c
}

// ResolveSetupScript 返回首个存在的 geo-cert-setup.sh 绝对路径;都不在返回空。
func ResolveSetupScript() string {
	for _, p := range scriptCandidates() {
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			abs, err := filepath.Abs(p)
			if err != nil {
				continue // 路径无法绝对化(罕见),跳过该候选
			}
			return abs
		}
	}
	return ""
}
