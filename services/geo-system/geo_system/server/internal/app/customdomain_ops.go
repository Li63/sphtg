package app

import (
	"strings"

	"github.com/yuanxujie/geo-system/internal/config"
	"github.com/yuanxujie/geo-system/internal/domain/systemsettings"
	"github.com/yuanxujie/geo-system/internal/infra/nginx"
)

// 「客户自有域名 HTTPS 一键全自动」需要的 App 能力(零重启热生效)。
//
// 这些方法实现 handlers.CustomDomainOps 接口(在 handlers 包定义),由 handler 通过接口调用,
// 避免 handlers → app 形成 import 环。全部并发安全。

// SetTLSToken 设置 tls-pending 当前生效令牌(热值)。
func (a *App) SetTLSToken(t string) {
	v := t
	a.tlsToken.Store(&v)
}

// CurrentTLSToken 读取当前生效令牌。
func (a *App) CurrentTLSToken() string {
	if p := a.tlsToken.Load(); p != nil {
		return *p
	}
	return ""
}

// SetACMEEmail 设置 ACME 注册邮箱热值。
func (a *App) SetACMEEmail(e string) {
	v := e
	a.acmeEmail.Store(&v)
}

// ACMEEmail 读取当前生效 ACME 邮箱热值(供体检/装置即时反映,不必等重启)。
func (a *App) ACMEEmail() string {
	if p := a.acmeEmail.Load(); p != nil {
		return *p
	}
	return ""
}

// Reconciler 返回当前生效的 nginx reconciler(可能为 nil = 未启用)。
func (a *App) Reconciler() *nginx.Reconciler {
	a.reconcilerMu.Lock()
	defer a.reconcilerMu.Unlock()
	return a.nginxReconciler
}

// ReconcilerRunning 对账是否已构造并在跑。
func (a *App) ReconcilerRunning() bool {
	return a.Reconciler() != nil
}

// ConfigPath 启动时 config.yaml 路径(可空)。
func (a *App) ConfigPath() string { return a.configPath }

// kickReconcile 稳定 hook:把「域名集合变更」转发给当前生效的 reconciler(nil 则 no-op)。
// service 的 hook 字段在启动期一次性指向本方法,运行时热换 reconciler 不再碰 hook 字段。
func (a *App) kickReconcile() {
	if r := a.Reconciler(); r != nil {
		r.Kick()
	}
}

// EnableReconcile 运行时(热)构造并启动客户域名对账;已在跑则先停旧实例、再起新实例(幂等)。
// 域名来源与启动期口径一致:代理白标已校验 + 企业官网已发布且有 ICP。
// 不碰 service 的 hook 字段(恒指向 a.kickReconcile),故无新旧双跑、无 hook 竞态。
func (a *App) EnableReconcile(confPath, testCmd, reloadCmd string) error {
	a.reconcilerMu.Lock()
	defer a.reconcilerMu.Unlock()

	// 先彻底停旧实例,确保任一时刻最多一个 reconciler 在写同一 conf 文件 / 跑 nginx 命令。
	if a.nginxReconciler != nil {
		a.nginxReconciler.Stop() // 幂等、有界等待
		a.nginxReconciler = nil
	}
	r := nginx.New(nginx.Config{
		ConfPath:  confPath,
		TestCmd:   testCmd,
		ReloadCmd: reloadCmd,
		Sources: []nginx.DomainSource{
			a.brandingSvc.VerifiedCustomDomains, // 代理白标域名绑定
			a.siteSvc.CertEligibleDomains,       // 企业 AI 官网域名绑定
		},
		Log: a.log,
	})
	r.Start() // 内部首次全量对账放后台,不阻塞
	a.nginxReconciler = r
	return nil
}

// PersistSite 持久化少量被超管动作改动的 site 项到 config.yaml(使重启后仍生效)。
//
// 关键一:不就地改写共享的 a.cfg —— a.cfg 装配后即视为只读,被全局多处无锁读(启动期与请求期),
// 就地改它会与那些无锁读形成数据竞争。故这里维护一份独立的「持久化视图」a.cfgPersist,只在
// cfgWriteMu 下读写,与「a.cfg 启动后不可变」的既有不变量互不影响。
//
// 关键二:a.cfgPersist 必须【累积】历次改动,绝不能每次都从 a.cfg 重新浅拷贝。否则同一请求内的
// 多次 PersistSite 会互相覆盖:典型如「一键配置」先存 ACME 邮箱(第一次 PersistSite),随后存
// 令牌/对账参数(第二次 PersistSite)——运行时改动只进原子热值、从不回写 a.cfg,故 a.cfg 的
// AutocertEmail 恒为启动值;若第二次再从 a.cfg 浅拷贝,就会把刚落盘的邮箱清空,重启后邮箱即丢失。
//
// 运行进程不依赖内存 cfg 反映这些改动:令牌走原子热值、reconciler 参数在 EnableReconcile 显式传入。
func (a *App) PersistSite(mutate func(*config.SiteConfig)) error {
	a.cfgWriteMu.Lock()
	defer a.cfgWriteMu.Unlock()
	if strings.TrimSpace(a.configPath) == "" {
		return nil // 无路径(测试/特殊部署):无处持久化
	}
	// 懒初始化持久化视图:a.cfg 装配后不可变,首次浅拷贝即代表磁盘上的完整配置;之后只在其上累积改动。
	// (Config 内仅 Site 被本函数改,均为标量字段;与 a.cfg 共享的 slice 字段本函数从不写入,故无竞态。)
	if a.cfgPersist == nil {
		cp := *a.cfg
		a.cfgPersist = &cp
	}
	if mutate != nil {
		mutate(&a.cfgPersist.Site)
	}
	return config.Save(a.cfgPersist, a.configPath)
}

// liveCNAMETarget 运行时读取 storefront_cname_target(供域名校验 handler 零重启认新靶点)。
func (a *App) liveCNAMETarget() string {
	if a.settingsSvc == nil {
		return ""
	}
	return strings.TrimSpace(a.settingsSvc.String(systemsettings.CatGeneral, systemsettings.KeyStorefrontCNAMETarget))
}
