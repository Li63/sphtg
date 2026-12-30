// Package main · geo-server 主进程入口。
//
// 双模式启动（参考 sale-server）：
//
//	未装态 (configs/install.lock 不存在)
//	  └─ runInstallMode：仅挂安装向导 API + admin/portal SPA 占位
//
//	已装态
//	  └─ runFullMode：完整 App（连 DB/Redis、装所有业务路由）
//
// 安装完成后通过 onComplete 触发自重启：
//   - Linux：syscall.Exec 替换映像（PID 不变）
//   - Windows：启动子进程 + 当前进程退出（PID 变化，需配合 start.sh 重新写 .pid）
package main

import (
	"context"
	"embed"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"

	"go.uber.org/zap"

	"github.com/yuanxujie/geo-system/internal/app"
	"github.com/yuanxujie/geo-system/internal/config"
	"github.com/yuanxujie/geo-system/internal/domain/install"
	"github.com/yuanxujie/geo-system/internal/domain/node"
	"github.com/yuanxujie/geo-system/internal/infra/embedder"
	"github.com/yuanxujie/geo-system/internal/pkg/logger"
	"github.com/yuanxujie/geo-system/internal/pkg/version"
)

//go:embed admin-web/dist
var adminFS embed.FS

//go:embed portal-web/dist
var portalFS embed.FS

//go:embed agent-web/dist
var agentFS embed.FS

func main() {
	var (
		configPath = flag.String("config", "configs/config.yaml", "config file path")
		showVer    = flag.Bool("version", false, "print version and exit")
	)
	flag.Parse()

	if *showVer {
		v := version.Current()
		fmt.Printf("geo-server %s (tag=%s commit=%s built=%s)\n",
			v.Version, v.BuildTag, v.Commit, v.BuildTime)
		return
	}

	cfg, err := config.Load(*configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "load config: %v\n", err)
		os.Exit(1)
	}

	log, err := logger.New(cfg.Logger.Level, cfg.Logger.Filename,
		cfg.Logger.MaxSizeMB, cfg.Logger.MaxBackups, cfg.Logger.MaxAgeDays)
	if err != nil {
		fmt.Fprintf(os.Stderr, "init logger: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = log.Sync() }()

	// embedding worker 子进程模式:命令行带 --embed-worker 时不启动 server,
	// 进入 stdin/stdout JSON 协议循环。主进程通过同一个 binary 拉起 worker,
	// 隔离 fastembed/sugarme/tokenizer 的潜在 panic,挂了不影响主进程。
	// 不带该 flag 时下面这行直接 return,主流程继续。
	embedder.RunWorkerIfFlagged(log)

	// 把 embed 资产注入 app 层。app 包不持有 embed 字段，避免 import cycle。
	app.SetAdminFS(adminFS)
	app.SetPortalFS(portalFS)
	app.SetAgentFS(agentFS)

	if !isInstalled() {
		// 节点二进制未装态:安装向导页也用节点默认端口 8300(装好后 writeConfig 会持久化),
		// 避免安装在 8200、装完跳 8300 造成端口前后不一致。仅在沿用中心默认时调整,尊重显式自定义。
		if node.IsNode() && cfg.Server.Addr == config.DefaultCentralAddr {
			cfg.Server.Addr = config.DefaultNodeAddr
		}
		runInstallMode(cfg, log, *configPath)
		return
	}

	runFullMode(cfg, log, *configPath)
}

func isInstalled() bool {
	abs, _ := filepath.Abs(install.InstallLockFile)
	info, err := os.Stat(abs)
	return err == nil && !info.IsDir()
}

func runInstallMode(cfg *config.Config, log *zap.Logger, configPath string) {
	var ia *app.InstallApp
	onComplete := func() {
		log.Info("install completed, performing self-restart ...")
		ctx, cancel := context.WithTimeout(context.Background(), cfg.Server.ShutdownTimeout)
		_ = ia.Shutdown(ctx)
		cancel()
		selfRestart(log)
	}

	ia = app.NewInstallApp(cfg, log, configPath, onComplete)

	go func() {
		if err := ia.Run(); err != nil {
			log.Fatal("install-mode run failed", zap.Error(err))
		}
	}()

	log.Info("geo-server (install mode) started",
		zap.String("addr", cfg.Server.Addr),
		zap.String("version", version.Version))

	waitSignal()
	log.Info("shutdown signal received")
	ctx, cancel := context.WithTimeout(context.Background(), cfg.Server.ShutdownTimeout)
	defer cancel()
	_ = ia.Shutdown(ctx)
}

func runFullMode(cfg *config.Config, log *zap.Logger, configPath string) {
	a, err := app.New(cfg, log, configPath)
	if err != nil {
		log.Fatal("app init failed", zap.Error(err))
	}

	go func() {
		if err := a.Run(); err != nil {
			log.Fatal("server run failed", zap.Error(err))
		}
	}()

	v := version.Current()
	log.Info("geo-server started",
		zap.String("version", v.Version),
		zap.String("tag", v.BuildTag),
		zap.String("commit", v.Commit),
		zap.String("build_time", v.BuildTime),
		zap.String("addr", cfg.Server.Addr),
	)

	waitSignal()
	log.Info("shutdown signal received")

	ctx, cancel := context.WithTimeout(context.Background(), cfg.Server.ShutdownTimeout)
	defer cancel()
	if err := a.Shutdown(ctx); err != nil {
		log.Error("graceful shutdown failed", zap.Error(err))
	}
}

func waitSignal() {
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, os.Interrupt, syscall.SIGTERM)
	<-quit
}

// selfRestart 安装完成后重启进程加载新配置。
//   - Linux/macOS：syscall.Exec 替换映像（PID 不变，systemd / pm2 不会误判停服）
//   - Windows：os.exec 启动副本 + 当前进程退出
func selfRestart(log *zap.Logger) {
	exePath, err := os.Executable()
	if err != nil {
		log.Error("self-restart: get executable failed", zap.Error(err))
		os.Exit(0)
	}

	if runtime.GOOS == "windows" {
		cmd := exec.Command(exePath, os.Args[1:]...)
		cmd.Stdin = os.Stdin
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Start(); err != nil {
			log.Error("self-restart: start child failed", zap.Error(err))
		} else {
			log.Info("self-restart: child started, exiting", zap.Int("child_pid", cmd.Process.Pid))
		}
		os.Exit(0)
	}

	args := append([]string{exePath}, os.Args[1:]...)
	if err := syscall.Exec(exePath, args, os.Environ()); err != nil {
		log.Error("self-restart: syscall.Exec failed", zap.Error(err))
		os.Exit(1)
	}
}
