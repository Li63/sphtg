// install_app.go 持有未装态下的最小 HTTP 服务。
//
// 路由：
//
//	GET  /api/v1/health             健康检查
//	GET  /api/v1/version            版本信息
//	GET  /api/v1/install/status     安装状态
//	POST /api/v1/install/db/test    DB 连接测试
//	POST /api/v1/install/redis/test Redis 连接测试
//	POST /api/v1/install/run        执行完整安装
//	GET  /admin/*                   admin SPA (embed)
//	GET  /portal/*                  portal SPA (embed)
//	GET  /                          重定向到 /admin/
//
// 安装成功后通过 service.OnComplete 异步触发 main 的 selfRestart。
package app

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/yuanxujie/geo-system/internal/config"
	"github.com/yuanxujie/geo-system/internal/domain/install"
	"github.com/yuanxujie/geo-system/internal/domain/node"
	"github.com/yuanxujie/geo-system/internal/pkg/version"
)

// InstallApp 未装态下的轻量级 HTTP 服务。
//
// 关键约束：
//   - 不连 DB / Redis（此时它们大概率还没就绪）
//   - 只挂安装向导 API 与 SPA 静态资源
//   - 安装成功后通过 onComplete 通知 main 触发自重启
type InstallApp struct {
	cfg        *config.Config
	log        *zap.Logger
	configPath string
	onComplete func()

	srv *http.Server
}

// NewInstallApp 构造未装态 App。
func NewInstallApp(cfg *config.Config, log *zap.Logger, configPath string, onComplete func()) *InstallApp {
	return &InstallApp{
		cfg:        cfg,
		log:        log,
		configPath: configPath,
		onComplete: onComplete,
	}
}

// Run 阻塞跑 HTTP 服务，直到 Shutdown 被调用。
func (a *InstallApp) Run() error {
	gin.SetMode(modeOf(a.cfg.Server.Mode))
	r := gin.New()
	r.Use(gin.Recovery())
	r.Use(corsForInstallMode(a.cfg.CORS))

	// 健康检查 / 版本
	r.GET("/api/v1/health", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{
			"status": "ok",
			"mode":   "install",
		})
	})
	r.GET("/api/v1/version", func(c *gin.Context) {
		c.JSON(http.StatusOK, version.Current())
	})

	// 安装向导 API
	installSvc := install.New(a.cfg, a.configPath)
	installSvc.OnComplete = a.onComplete
	install.Register(r.Group("/api/v1/install"), &install.Handler{Svc: installSvc})

	// SPA 静态资源（embed）；节点形态不挂载 /agent 代理控制台 SPA
	mountSPAs(r, node.IsNode() || a.cfg.Node.Mode == "node")

	a.srv = &http.Server{
		Addr:         a.cfg.Server.Addr,
		Handler:      r,
		ReadTimeout:  a.cfg.Server.ReadTimeout,
		WriteTimeout: a.cfg.Server.WriteTimeout,
	}

	err := a.srv.ListenAndServe()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// Shutdown 优雅停止。超时由调用方通过 ctx 控制。
func (a *InstallApp) Shutdown(ctx context.Context) error {
	if a.srv == nil {
		return nil
	}
	return a.srv.Shutdown(ctx)
}

// OnComplete 暴露给阶段 C 的 install handler，在安装成功时调用。
//
// 调用约定：handler 内部必须用 go 异步触发，否则 onComplete 里的 Shutdown
// 会同步等到当前 in-flight 请求结束 → 死锁。
// install.Service.TriggerComplete() 已正确实现异步触发。
func (a *InstallApp) OnComplete() {
	if a.onComplete != nil {
		a.onComplete()
	}
}

// corsForInstallMode 安装期允许 vite dev server（前端本地）跨域访问安装 API。
// CORS.Enabled=false 时本中间件全程透传（不写任何 CORS header）。
// 已装态的 CORS 在阶段 D 的 app.go 完整装配。
func corsForInstallMode(cfg config.CORSConfig) gin.HandlerFunc {
	allowed := make(map[string]struct{}, len(cfg.AllowOrigins))
	for _, o := range cfg.AllowOrigins {
		allowed[strings.TrimSpace(o)] = struct{}{}
	}
	return func(c *gin.Context) {
		if !cfg.Enabled {
			c.Next()
			return
		}
		origin := c.GetHeader("Origin")
		if origin != "" {
			if _, ok := allowed[origin]; ok {
				c.Header("Access-Control-Allow-Origin", origin)
				c.Header("Access-Control-Allow-Credentials", "true")
				c.Header("Access-Control-Allow-Methods", "GET,POST,OPTIONS")
				c.Header("Access-Control-Allow-Headers", "Content-Type,Authorization")
			}
		}
		if c.Request.Method == http.MethodOptions {
			c.AbortWithStatus(http.StatusNoContent)
			return
		}
		c.Next()
	}
}
