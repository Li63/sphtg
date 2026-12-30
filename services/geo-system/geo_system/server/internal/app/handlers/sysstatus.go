// sysstatus.go 超管端系统状态 endpoint。
//
// 返回:
//   - schema 版本(golang-migrate)
//   - DB / Redis ping 结果
//   - 文章生成 worker 当前活动线程数
//   - 平台 binary 版本 / 编译信息
//   - 已注册的发布平台列表
package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/domain/browserengine"
	"github.com/yuanxujie/geo-system/internal/domain/generation"
	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/selfmedia"
	"github.com/yuanxujie/geo-system/internal/domain/systemsettings"
	"github.com/yuanxujie/geo-system/internal/infra/browser"
	"github.com/yuanxujie/geo-system/internal/infra/db"
	"github.com/yuanxujie/geo-system/internal/infra/embedder"
	"github.com/yuanxujie/geo-system/internal/infra/pybrowser"
	"github.com/yuanxujie/geo-system/internal/pkg/version"
)

type SysStatusHandler struct {
	DB           *gorm.DB
	Rdb          *redis.Client
	Worker       *generation.Worker
	Installer    *browser.Installer
	DepInstaller *browser.DepInstaller

	// 内置 embedding 模型(可空,nil 时 endpoint 返回 503)
	EmbedderInstaller    *embedder.Installer
	EmbedderDepInstaller *embedder.DepInstaller

	// Settings 给 EmbedderGHProxyHost 读写 system_settings 用
	Settings *systemsettings.Service

	// IsNode 节点形态:节点的内置 embedding 模型直接从中心拉取,不配置下载源
	//(GitHub 加速器 / 模型 URL / onnxruntime URL),故 EmbedderSetSetting 在节点直接拒绝。
	IsNode bool

	// pybrowser 运维面:子进程健康/池统计/chromium 状态透传 + browser_engine flag 读写。
	PyClient   *pybrowser.Client
	PyResolver *browserengine.Resolver
}

// Status GET /api/v1/admin/sys/status。
func (h *SysStatusHandler) Status(c *gin.Context) {
	resp := gin.H{
		"version": version.Current(),
		"time":    time.Now().Format(time.RFC3339),
	}

	// schema 版本
	if h.DB != nil {
		v, dirty, err := db.Status(h.DB)
		schema := gin.H{}
		if err != nil {
			schema["error"] = err.Error()
		} else {
			schema["version"] = v
			schema["dirty"] = dirty
		}
		resp["schema"] = schema
	}

	// DB ping
	resp["db"] = pingDB(h.DB)
	// Redis ping
	resp["redis"] = pingRedis(h.Rdb)

	// Worker 当前活动并发数
	if h.Worker != nil {
		resp["worker"] = gin.H{
			"current_concurrency": h.Worker.CurrentConcurrency(),
		}
	}

	// 已注册的发布平台
	resp["platforms"] = platform.Known()

	// chromium 安装/路径状态(给 UI 展示 + 触发重装)
	if h.Installer != nil {
		resp["chromium"] = h.Installer.Status()
	}

	// 内置 embedding 模型安装状态(同样形态,UI 复用渲染逻辑)
	if h.EmbedderInstaller != nil {
		st := h.EmbedderInstaller.Status()
		// 把 admin 可配的 GitHub 加速器 host 一并下发,前端直接渲染到输入框,不用再多发一次请求
		stMap := map[string]any{
			"state":              st.State,
			"message":            st.Message,
			"model_id":           st.ModelID,
			"model_dim":          st.ModelDim,
			"model_dir":          st.ModelDir,
			"runtime_path":       st.RuntimePath,
			"source":             st.Source,
			"started_at":         st.StartedAt,
			"updated_at":         st.UpdatedAt,
			"progress":           st.Progress,
			"supported_platform": st.SupportedPlatform,
			"platform":           st.Platform,
		}
		if h.Settings != nil {
			stMap["gh_proxy_host"] = h.Settings.String(systemsettings.CatEmbedder, systemsettings.KeyEmbedderGHProxyHost)
			stMap["model_url"] = h.Settings.String(systemsettings.CatEmbedder, systemsettings.KeyEmbedderModelURL)
			stMap["onnxruntime_url"] = h.Settings.String(systemsettings.CatEmbedder, systemsettings.KeyEmbedderOnnxRuntimeURL)
		}
		stMap["gh_proxy_host_default"] = embedder.DefaultGHProxyHost
		resp["embedder"] = stMap
	}

	c.JSON(http.StatusOK, resp)
}

// embedderSettingKeys 允许通过 EmbedderSetSetting 改的 key 白名单。
// 不在白名单的 key 一律 400,防止 admin 把无关 setting(如 publish.* / security.*)误改到。
var embedderSettingKeys = map[string]bool{
	systemsettings.KeyEmbedderGHProxyHost:    true,
	systemsettings.KeyEmbedderModelURL:       true,
	systemsettings.KeyEmbedderOnnxRuntimeURL: true,
}

// EmbedderSetSetting POST /api/v1/admin/sys/embedder/setting
//
// body: {key: "gh_proxy_host"|"model_url"|"onnxruntime_url", value: "..."}
// 空 value = "用默认值"(从 system_settings 角度等同于把字符串置空)。
// 校验:value 非空时必须 http(s) 前缀,防止 admin 填 "cdn.gh-proxy.org" 没带协议的。
// 改完立即生效:下次相关 asset 的 Source 取值会读到新值。
// 通常 admin 改完点"重新安装"复试。
func (h *SysStatusHandler) EmbedderSetSetting(c *gin.Context) {
	// 节点不配置下载源:模型直接从中心拉取(前端已隐藏输入框,这里后端兜底防绕过)。
	if h.IsNode {
		c.JSON(http.StatusForbidden, gin.H{"error": "节点无需配置 embedding 下载源:模型直接从中心拉取"})
		return
	}
	if h.Settings == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "settings service 未初始化"})
		return
	}
	var req struct {
		Key   string `json:"key" binding:"required"`
		Value string `json:"value"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if !embedderSettingKeys[req.Key] {
		c.JSON(http.StatusBadRequest, gin.H{"error": "unknown embedder setting key: " + req.Key})
		return
	}
	value := strings.TrimSpace(req.Value)
	if value != "" && !strings.HasPrefix(value, "https://") && !strings.HasPrefix(value, "http://") {
		c.JSON(http.StatusBadRequest, gin.H{"error": "URL 必须以 https:// 或 http:// 开头"})
		return
	}
	if err := h.Settings.Set(systemsettings.CatEmbedder, req.Key, value); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	// effective 字段方便前端 toast 显示真正生效的值(尤其是清空 → 显示默认)
	effective := value
	if req.Key == systemsettings.KeyEmbedderGHProxyHost {
		effective = embedder.GHProxyHost()
	}
	// model_url 由空 → 非空 时自动触发一次 Reinstall(installer 从 needs_config 切到下载)
	// 否则 admin 还要手动点"立即安装"按钮,体验差。其它 key 改完 admin 自然会点。
	autoTriggered := false
	if req.Key == systemsettings.KeyEmbedderModelURL && value != "" && h.EmbedderInstaller != nil {
		st := h.EmbedderInstaller.Status()
		if st.State == "needs_config" || st.State == "failed" {
			h.EmbedderInstaller.Reinstall(context.Background())
			autoTriggered = true
		}
	}
	c.JSON(http.StatusOK, gin.H{
		"ok":             true,
		"key":            req.Key,
		"value":          value,
		"effective":      effective,
		"auto_triggered": autoTriggered,
	})
}

// EmbedderReinstall POST /api/v1/admin/sys/embedder/reinstall
//
// 立即触发后台重新解析(下载缺失资产 + 构造 backend)。已就绪也会重新跑,
// 因为 admin 通常在"切了模型 / 镜像"后想强制重试。
//
// 注意 ctx:用 context.Background 而不是 c.Request.Context() —— handler 返回后
// HTTP 请求 ctx 会被立即取消,下载会失败。Reinstall 内部用此 ctx 派生 cancel
// 由 Installer.Reinstall(后续触发) 控制取消。
func (h *SysStatusHandler) EmbedderReinstall(c *gin.Context) {
	if h.EmbedderInstaller == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "embedder installer 未初始化"})
		return
	}
	h.EmbedderInstaller.Reinstall(context.Background())
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// EmbedderPreflight GET /api/v1/admin/sys/embedder/preflight
//
// 检测 onnxruntime 运行依赖。Linux 跑 ldd,Windows 查 VC++ 注册表,macOS 直接 OK。
// 不修改任何状态。
func (h *SysStatusHandler) EmbedderPreflight(c *gin.Context) {
	runtimePath := ""
	if h.EmbedderInstaller != nil {
		runtimePath = h.EmbedderInstaller.Status().RuntimePath
	}
	res := embedder.PreflightCheck(runtimePath)
	c.JSON(http.StatusOK, res)
}

// EmbedderInstallDeps POST /api/v1/admin/sys/embedder/install-deps
//
// 触发后台安装 onnxruntime 缺失的系统库(libstdc++ / libgomp 等)。
func (h *SysStatusHandler) EmbedderInstallDeps(c *gin.Context) {
	if h.EmbedderDepInstaller == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "embedder dep installer 未初始化"})
		return
	}
	runtimePath := ""
	if h.EmbedderInstaller != nil {
		runtimePath = h.EmbedderInstaller.Status().RuntimePath
	}
	pre := embedder.PreflightCheck(runtimePath)
	if pre.OK {
		c.JSON(http.StatusOK, gin.H{"ok": true, "note": "依赖已满足,无需安装"})
		return
	}
	if err := h.EmbedderDepInstaller.Install(pre); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "install_cmd": pre.InstallCmd})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "command": pre.InstallCmd})
}

// EmbedderInstallDepsProgress GET /api/v1/admin/sys/embedder/install-deps/progress
func (h *SysStatusHandler) EmbedderInstallDepsProgress(c *gin.Context) {
	if h.EmbedderDepInstaller == nil {
		c.JSON(http.StatusOK, embedder.InstallProgress{})
		return
	}
	c.JSON(http.StatusOK, h.EmbedderDepInstaller.Progress())
}

// ChromiumReinstall POST /api/v1/admin/sys/chromium/reinstall
//
// 手动触发 chromium 重新下载。立即返回,实际下载在后台 goroutine 跑,
// 进度通过 GET /sys/status 的 chromium.state 字段轮询。
func (h *SysStatusHandler) ChromiumReinstall(c *gin.Context) {
	if h.Installer == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "installer 未初始化"})
		return
	}
	h.Installer.Reinstall(c.Request.Context())
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// ChromiumPreflight GET /api/v1/admin/sys/chromium/preflight
//
// 检测 chromium 二进制运行时缺哪些系统 .so 库,给出对应包管理器的安装命令。
// 不修改任何状态(纯只读),admin "Chromium 状态卡"加载时调一次。
func (h *SysStatusHandler) ChromiumPreflight(c *gin.Context) {
	binPath := ""
	if h.Installer != nil {
		binPath = h.Installer.BinPath()
	}
	res := browser.PreflightCheck(binPath)
	c.JSON(http.StatusOK, res)
}

// ChromiumInstallDeps POST /api/v1/admin/sys/chromium/install-deps
//
// 触发后台安装缺失的系统依赖库。立即返回,实际 apt-get/yum 在 goroutine 跑。
// 进度通过 GET /sys/chromium/install-deps/progress 轮询。
func (h *SysStatusHandler) ChromiumInstallDeps(c *gin.Context) {
	if h.DepInstaller == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "dep installer 未初始化"})
		return
	}
	binPath := ""
	if h.Installer != nil {
		binPath = h.Installer.BinPath()
	}
	pre := browser.PreflightCheck(binPath)
	if pre.OK {
		c.JSON(http.StatusOK, gin.H{"ok": true, "note": "依赖已满足,无需安装"})
		return
	}
	if err := h.DepInstaller.Install(pre); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "install_cmd": pre.InstallCmd})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "command": pre.InstallCmd})
}

// ChromiumInstallDepsProgress GET /api/v1/admin/sys/chromium/install-deps/progress
func (h *SysStatusHandler) ChromiumInstallDepsProgress(c *gin.Context) {
	if h.DepInstaller == nil {
		c.JSON(http.StatusOK, browser.InstallProgress{})
		return
	}
	c.JSON(http.StatusOK, h.DepInstaller.Progress())
}

// PyBrowserStats GET /api/v1/admin/sys/pybrowser/stats
//
// 汇总 geo-pybrowser 子进程运维视图:supervisor 健康/启用 + 子进程 /v1/pool/stats +
// /v1/chromium/status 透传。子进程未启用或不健康时,只回 healthy=false,不报 500
// (运维面要能稳定渲染"未就绪"态,绝不因探针失败让整页 500)。
func (h *SysStatusHandler) PyBrowserStats(c *gin.Context) {
	resp := gin.H{"enabled": false, "healthy": false}
	if h.PyClient == nil {
		c.JSON(http.StatusOK, resp)
		return
	}
	resp["enabled"] = h.PyClient.Enabled()
	healthy := h.PyClient.Healthy()
	resp["healthy"] = healthy
	if !healthy {
		c.JSON(http.StatusOK, resp) // 未就绪:不再探子端点(必失败),直接回
		return
	}
	if raw, err := h.PyClient.GetJSON(c.Request.Context(), "/v1/pool/stats"); err != nil {
		resp["pool_error"] = err.Error()
	} else {
		resp["pool"] = raw
	}
	if raw, err := h.PyClient.GetJSON(c.Request.Context(), "/v1/chromium/status"); err != nil {
		resp["chromium_error"] = err.Error()
	} else {
		resp["chromium"] = raw
	}
	c.JSON(http.StatusOK, resp)
}

// PyBrowserDistStatus GET /api/v1/admin/sys/pybrowser/dist-status
//
// geo-pybrowser 二进制「运行期获取/更新」状态机:拉取阶段(检查/下载/校验/解压)+ 字节进度 +
// 来源/版本(sha)+ 失败原因 + 是否有新版可更新。供运维面实时展示节点从中心拉取 Python 引擎的进度,
// 不再只能翻 zap 日志。子进程未启用/未就绪也稳定返回(不报 500)。
func (h *SysStatusHandler) PyBrowserDistStatus(c *gin.Context) {
	resp := gin.H{"enabled": false, "healthy": false}
	if h.PyClient == nil {
		resp["dist"] = pybrowser.DistStatus{State: pybrowser.DistIdle}
		c.JSON(http.StatusOK, resp)
		return
	}
	resp["enabled"] = h.PyClient.Enabled()
	resp["healthy"] = h.PyClient.Healthy()
	resp["dist"] = h.PyClient.DistStatus()
	c.JSON(http.StatusOK, resp)
}

// PyBrowserRefresh POST /api/v1/admin/sys/pybrowser/refresh
//
// 主动检查中心是否有新版 geo-pybrowser,版本不一致则「先取后换」原子拉取入缓存(失败沿用旧缓存),再按需热重启换新。
// 异步执行(下载可能数十~上百 MB,数分钟):立即返回,前端轮询 dist-status 看进度;
// 错误写入 dist 状态机(state=failed,message=原因)。supervisor 内有单飞保护,重复点击安全。
func (h *SysStatusHandler) PyBrowserRefresh(c *gin.Context) {
	if h.PyClient == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "geo-pybrowser 未就绪"})
		return
	}
	// 形态级拒绝(未启用 / 外部模式 / 显式 bin_path)同步反馈:异步 Refresh 的早退错误无法回传前端,
	// 否则运维点了只得到假「已触发」却毫无动作。
	if ok, reason := h.PyClient.CanRefresh(); !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": reason})
		return
	}
	// 异步执行(下载可能数十~上百 MB):用 background 不被请求 ctx 取消;进度/结果经 dist 状态机暴露,前端轮询。
	go func() { _, _ = h.PyClient.Refresh(context.Background()) }()
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// browserEngineKeys browser_engine 分类下 admin 可读写的全部 key(白名单防越权写到无关 setting)。
var browserEngineKeys = []string{
	browserengine.KeyMetricDefault, browserengine.KeySelfmediaDefault,
	browserengine.KeyMetricPlatform, browserengine.KeySelfmediaPlatform,
	browserengine.KeyMetricTenant, browserengine.KeySelfmediaTenant,
	browserengine.KeyMetricTenantPlatform, browserengine.KeySelfmediaTenantPlatform,
	browserengine.KeyMetricShadow,
}

func isBrowserEngineKey(k string) bool {
	for _, kk := range browserEngineKeys {
		if kk == k {
			return true
		}
	}
	return false
}

// BrowserEngineGet GET /api/v1/admin/sys/browser-engine
// 回传 browser_engine 分类全部 flag 当前值(前端渲染引擎切换面板)。
func (h *SysStatusHandler) BrowserEngineGet(c *gin.Context) {
	if h.Settings == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "settings service 未初始化"})
		return
	}
	items := make(map[string]string, len(browserEngineKeys))
	for _, k := range browserEngineKeys {
		items[k] = h.Settings.String(browserengine.Category, k)
	}
	c.JSON(http.StatusOK, gin.H{"category": browserengine.Category, "items": items})
}

// BrowserEnginePut PUT /api/v1/admin/sys/browser-engine
// body: {key:"metric_default", value:"python"}
// 单 key 写入(白名单 + 取值/JSON 形态校验);热刷新即生效(resolver 5s 内读到新值)。
// browser_engine 是中心灰度策略:节点形态直接拒写,防节点代理误改中心引擎路由。
func (h *SysStatusHandler) BrowserEnginePut(c *gin.Context) {
	if h.IsNode {
		c.JSON(http.StatusForbidden, gin.H{"error": "节点不可修改浏览器引擎策略(中心灰度开关)"})
		return
	}
	if h.Settings == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "settings service 未初始化"})
		return
	}
	var req struct {
		Key   string `json:"key" binding:"required"`
		Value string `json:"value"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if !isBrowserEngineKey(req.Key) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "unknown browser_engine key: " + req.Key})
		return
	}
	value := strings.TrimSpace(req.Value)
	// 形态校验:default/shadow 是标量(go|python / true|false);其余是 JSON map。
	switch req.Key {
	case browserengine.KeyMetricDefault, browserengine.KeySelfmediaDefault:
		if value != browserengine.EngineGo && value != browserengine.EnginePython {
			c.JSON(http.StatusBadRequest, gin.H{"error": "引擎只能是 go 或 python"})
			return
		}
	case browserengine.KeyMetricShadow:
		if value != "true" && value != "false" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "影子开关只能是 true 或 false"})
			return
		}
	default: // 覆盖类:必须是合法 JSON object
		if value == "" {
			value = "{}"
		}
		var m map[string]string
		if err := json.Unmarshal([]byte(value), &m); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "覆盖项必须是 JSON 对象,如 {\"doubao\":\"python\"}"})
			return
		}
	}
	if err := h.Settings.Set(browserengine.Category, req.Key, value); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "key": req.Key, "value": value})
}

// SelfmediaPlatforms GET /api/v1/admin/sys/selfmedia-platforms
//
// 给「浏览器引擎」引擎路由覆盖面板提供自媒体平台 code→中文名下拉数据源(来自静态 spec.All(),无 DB)。
// 测评平台前端复用 /admin/metric/rules(动态规则表),各取天然数据源,故此处只回自媒体。
func (h *SysStatusHandler) SelfmediaPlatforms(c *gin.Context) {
	type plat struct {
		Code string `json:"code"`
		Name string `json:"name"`
	}
	specs := selfmedia.All()
	out := make([]plat, 0, len(specs))
	for _, s := range specs {
		out = append(out, plat{Code: s.Code, Name: s.Name})
	}
	c.JSON(http.StatusOK, gin.H{"items": out})
}

func pingDB(gdb *gorm.DB) gin.H {
	if gdb == nil {
		return gin.H{"ok": false, "error": "no db"}
	}
	sqlDB, err := gdb.DB()
	if err != nil {
		return gin.H{"ok": false, "error": err.Error()}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := sqlDB.PingContext(ctx); err != nil {
		return gin.H{"ok": false, "error": err.Error()}
	}
	stats := sqlDB.Stats()
	return gin.H{
		"ok":       true,
		"open":     stats.OpenConnections,
		"in_use":   stats.InUse,
		"idle":     stats.Idle,
		"wait_dur": stats.WaitDuration.String(),
	}
}

func pingRedis(rdb *redis.Client) gin.H {
	if rdb == nil {
		return gin.H{"ok": false, "error": "no redis"}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := rdb.Ping(ctx).Err(); err != nil {
		return gin.H{"ok": false, "error": err.Error()}
	}
	return gin.H{"ok": true}
}
