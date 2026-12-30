// Package nginx 维护 stock nginx 的「客户自有域名」server_name 清单文件并触发 reload。
//
// 为什么需要它:stock nginx(非 OpenResty/Caddy)不会「按需」接管任意 host —— 必须让每个
// 客户自有域名出现在某个 server 块的 server_name 里,nginx 才会用该块(变量证书 + 反代)
// 来服务它。否则客户域名解析过来会落到隐式 default server(平台自家站),Host 不匹配 →
// 客户看到的是平台站而非自己的白标站。共享 IP 混部下不能用 default_server(会抢别站流量),
// 所以只能精确列出已接入的客户域名 —— 这份清单就由本 reconciler 据库内状态自动维护。
//
// 工作方式:把「应被服务的客户域名集合」渲染成一行 server_name 写进 ConfPath(被
// geo-nginx-stock.conf 的客户块 include),做 nginx -t 校验,通过则 reload。
//   - 内容不变 → 跳过 reload(幂等,避免无谓 reload);
//   - nginx -t 失败 → 回滚到旧内容(不让本文件阻塞全局 reload),记错误;
//   - reload 失败(常见:Go 进程无权限)→ 文件已落盘且校验通过,不更新基线 → 下次对账重试。
//
// 域名来源(与 /api/v1/public/tls-pending 同口径,单一事实来源):
//   - 代理白标自有域名:已 DNS 校验通过(domain_verified_at 非空);
//   - 企业 AI 官网自有域名:已发布 + 有 ICP 备案号。
//
// 已知限制:域名不随其归属企业/代理被停用/删除而退出(来源 SQL 未 join organizations.status),
// 与 tls-pending / autocert 签证口径一致 —— 若要"停用即停服自有域名",需在上游来源 SQL 统一收口,非本包职责。
//
// 触发:启动全量对账一次 + 域名增删/校验后 Kick 立即对账 + 定时兜底对账(防漏触发点)。
//
// 权限:Go 进程通常以 www 运行,nginx -t / -s reload 需要权限,建议给它配 sudo NOPASSWD
// (见 docs/custom-domain-tls.md)。命令可在 config 覆盖,经 sh -c 执行(支持整串 sudo …)。
package nginx

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.uber.org/zap"
)

// noCustomerPlaceholder 无任何客户域名时写入的占位 server_name(永不解析,确保指令非空)。
// 与 deploy/nginx/geo-customer-domains.conf 的初始占位保持一致。
const noCustomerPlaceholder = "geo-no-customer-domain.invalid"

// fqdnRe 完整 FQDN:至少一个点、各 label 1-63 位、不以 - 开头/结尾。
// 与后端 isValidDomain / cron 脚本白名单同口径,挡 ..、前导点、无点串等异常值进入 server_name。
var fqdnRe = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// DomainSource 返回一批「应被服务」的客户域名(顺序/大小写不敏感,reconciler 自行归一去重)。
type DomainSource func() ([]string, error)

// Config 装配参数。
type Config struct {
	ConfPath   string         // 客户域名清单文件绝对路径(被 geo-nginx-stock.conf include)
	TestCmd    string         // nginx 配置校验命令,默认 "nginx -t"
	ReloadCmd  string         // nginx reload 命令,默认 "nginx -s reload"
	Interval   time.Duration  // 定时兜底对账间隔,默认 2m
	CmdTimeout time.Duration  // 单条命令超时,默认 20s
	Sources    []DomainSource // 域名来源(app 注入 branding.VerifiedCustomDomains / site.CertEligibleDomains)
	Log        *zap.Logger
}

// maxCustomerDomains server_name 单行域名数量软上限。超过仅告警(不截断,避免误丢真实域名),
// 提示运维调大 nginx 的 server_names_hash_max_size / server_names_hash_bucket_size。
const maxCustomerDomains = 2000

// Reconciler 维护 server_name 清单文件并 reload nginx。零值不可用,须经 New 构造。
type Reconciler struct {
	cfg     Config
	log     *zap.Logger
	mu      sync.Mutex         // 串行化 文件写 + nginx 命令(进程内单写者)
	kick    chan struct{}      // 立即对账信号(coalesce,buffer=1)
	stop    chan struct{}      // close 通知 loop 退出
	done    chan struct{}      // loop 退出后 close,供 Stop 等待收尾
	ctx     context.Context    // 派生命令 ctx 的根;Stop 时 cancel 以打断在跑的 nginx 命令
	cancel  context.CancelFunc //
	started atomic.Bool        // loop 是否已启动(决定 Stop 是否需要等待 done)

	startOnce sync.Once // 保证 Start 幂等(只起一个 loop)
	stopOnce  sync.Once // 保证 Stop 的 close(stop)+cancel 幂等且并发安全

	last string // 上次成功 reload 的文件内容(进程内 diff,避免无谓 reload)
}

// New 构造。Log / 命令 / 间隔为空时补默认。
func New(cfg Config) *Reconciler {
	if cfg.Log == nil {
		cfg.Log = zap.NewNop()
	}
	if strings.TrimSpace(cfg.TestCmd) == "" {
		cfg.TestCmd = "nginx -t"
	}
	if strings.TrimSpace(cfg.ReloadCmd) == "" {
		cfg.ReloadCmd = "nginx -s reload"
	}
	if cfg.Interval <= 0 {
		cfg.Interval = 2 * time.Minute
	}
	if cfg.CmdTimeout <= 0 {
		cfg.CmdTimeout = 20 * time.Second
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Reconciler{
		cfg:    cfg,
		log:    cfg.Log,
		kick:   make(chan struct{}, 1),
		stop:   make(chan struct{}),
		done:   make(chan struct{}),
		ctx:    ctx,
		cancel: cancel,
	}
}

// Start 启动:确保文件存在,然后在后台做首次全量对账并起对账循环。幂等(重复调用只起一个 loop)。
// 首次对账放后台,避免 nginx -t/reload(各有 CmdTimeout)阻塞主 goroutine 的 HTTP 起监听。
// nil 接收者安全(未启用时)。
func (r *Reconciler) Start() {
	if r == nil {
		return
	}
	r.startOnce.Do(func() {
		r.ensureFile()
		r.started.Store(true)
		go func() {
			if err := r.Apply(); err != nil {
				r.log.Warn("初次客户域名对账失败(后续 tick 会重试)", zap.Error(err))
			}
			r.loop()
		}()
	})
}

// Stop 停止后台循环:通知退出 + 打断在跑的 nginx 命令,并有界等待 loop 收尾。
// 幂等且并发安全(sync.Once)。nil 接收者安全。
func (r *Reconciler) Stop() {
	if r == nil {
		return
	}
	r.stopOnce.Do(func() {
		close(r.stop) // 通知 loop 退出
		r.cancel()    // 打断正在执行的 nginx -t / reload
	})
	if !r.started.Load() {
		return // loop 从未启动,done 不会被 close,无需等待
	}
	select {
	case <-r.done:
	case <-time.After(3 * time.Second): // 兜底,避免 Stop 自身被无限拖住
	}
}

// Kick 请求一次立即对账(非阻塞、合并)。供域名增删/校验后调用。nil 接收者安全。
func (r *Reconciler) Kick() {
	if r == nil {
		return
	}
	select {
	case r.kick <- struct{}{}:
	default:
	}
}

func (r *Reconciler) loop() {
	defer close(r.done) // 退出后通知 Stop 收尾完成
	t := time.NewTicker(r.cfg.Interval)
	defer t.Stop()
	for {
		select {
		case <-r.stop:
			return
		case <-r.kick:
		case <-t.C:
		}
		// 具体失败原因 Apply 内部已 log,这里只负责驱动节奏。
		_ = r.Apply()
	}
}

// Domains 当前应被服务的客户域名(已归一/去重/排序),供 admin 查看。nil 接收者返回 nil。
func (r *Reconciler) Domains() []string {
	if r == nil {
		return nil
	}
	return r.collect()
}

// Apply 同步执行一次对账:渲染 → 内容不变则跳过 → 写文件 → nginx -t(失败回滚)→ reload。
// 供启动 / 定时 / Kick / admin 强制触发共用。nil 接收者安全(返回 nil)。
func (r *Reconciler) Apply() error {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	domains := r.collect()
	desired := r.render(domains)
	if desired == r.last {
		return nil // 已是目标态且已 reload 过,无需任何动作
	}

	backup, _ := os.ReadFile(r.cfg.ConfPath) // 不存在则 backup==nil,回滚时退到占位内容
	if err := writeFileAtomic(r.cfg.ConfPath, []byte(desired)); err != nil {
		r.log.Error("写客户域名清单文件失败", zap.String("path", r.cfg.ConfPath), zap.Error(err))
		return err
	}

	if err := r.run(r.cfg.TestCmd); err != nil {
		// 校验失败:回滚到旧内容(或占位),避免本文件让全局 nginx -t 一直失败、阻塞他人 reload。
		rollback := backup
		if rollback == nil {
			rollback = []byte(r.render(nil))
		}
		_ = writeFileAtomic(r.cfg.ConfPath, rollback)
		r.last = "" // 磁盘已被回滚到 rollback、可能偏离已提交态;清空基线,确保下轮 Apply 不因 desired==last 跳过
		r.log.Error("nginx -t 校验失败,已回滚客户域名清单(请排查 nginx 全局配置)", zap.Error(err))
		return err
	}

	if err := r.run(r.cfg.ReloadCmd); err != nil {
		// reload 失败:文件已落盘且校验通过,但不更新 last → 下次对账(Kick/定时)因 desired!=last 会
		// 再次写入相同内容并重跑 nginx -t 后重试 reload(幂等重复写,无害)。
		r.log.Warn("nginx reload 失败(文件已写且校验通过,下次对账重试;建议给 Go 进程配 sudo nginx reload 权限)", zap.Error(err))
		return err
	}

	r.last = desired
	r.log.Info("客户域名清单已对账并 reload nginx", zap.Int("domains", len(domains)))
	return nil
}

// collect 汇总所有来源,归一化(小写去端口)、FQDN 过滤、去重、排序。
func (r *Reconciler) collect() []string {
	seen := make(map[string]bool, 16)
	out := make([]string, 0, 16)
	for _, src := range r.cfg.Sources {
		if src == nil {
			continue
		}
		ds, err := src()
		if err != nil {
			r.log.Warn("拉取客户域名来源失败,本轮跳过该来源", zap.Error(err))
			continue
		}
		for _, d := range ds {
			d = normalizeHost(d)
			// len(d) <= 253:不依赖 DB 列宽的 FQDN 总长兜底;fqdnRe 只约束单 label ≤63。
			if d == "" || len(d) > 253 || seen[d] || !fqdnRe.MatchString(d) {
				continue
			}
			seen[d] = true
			out = append(out, d)
		}
	}
	sort.Strings(out) // 排序使内容稳定,避免来源顺序抖动触发无谓 reload
	if len(out) > maxCustomerDomains {
		// 仅告警不截断:域名过多时单条 server_name 行可能撑爆 nginx server_names_hash_*,
		// 提示运维调大 server_names_hash_max_size / server_names_hash_bucket_size。
		r.log.Warn("客户域名数量超过软上限,server_name 行可能撑爆 nginx server_names_hash_*,请调大相关参数",
			zap.Int("count", len(out)), zap.Int("limit", maxCustomerDomains))
	}
	return out
}

// render 把域名集合渲染成 nginx include 片段(单条 server_name)。无域名时用占位,确保指令非空。
func (r *Reconciler) render(domains []string) string {
	var b strings.Builder
	b.WriteString("# 本文件由 geo-server 自动维护(客户自有域名 server_name 清单),请勿手改。\n")
	b.WriteString("# 来源 = 代理白标已校验域名 + 企业官网已发布且有 ICP 域名;增删后 geo-server 自动 nginx reload。\n")
	if len(domains) == 0 {
		b.WriteString("server_name ")
		b.WriteString(noCustomerPlaceholder)
		b.WriteString(";\n")
		return b.String()
	}
	b.WriteString("server_name")
	for _, d := range domains {
		b.WriteByte(' ')
		b.WriteString(d)
	}
	b.WriteString(";\n")
	return b.String()
}

// run 经 sh -c 执行配置命令(支持 "sudo nginx -s reload" 这类整串),带超时;失败时 debug 打印输出。
func (r *Reconciler) run(cmdline string) error {
	cmdline = strings.TrimSpace(cmdline)
	if cmdline == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(r.ctx, r.cfg.CmdTimeout) // 派生自 r.ctx,Stop 时可被打断
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-c", cmdline)
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.log.Debug("nginx 命令执行失败", zap.String("cmd", cmdline), zap.ByteString("output", out), zap.Error(err))
		return err
	}
	return nil
}

// ensureFile 确保清单文件存在(首次部署时给占位),使后续读取 / 回滚总有基线。
func (r *Reconciler) ensureFile() {
	if r.cfg.ConfPath == "" {
		return
	}
	if _, err := os.Stat(r.cfg.ConfPath); err == nil {
		return
	}
	if err := writeFileAtomic(r.cfg.ConfPath, []byte(r.render(nil))); err != nil {
		r.log.Warn("初始化客户域名清单文件失败", zap.String("path", r.cfg.ConfPath), zap.Error(err))
	}
}

// normalizeHost 小写、去端口、去首尾空白。客户域名为 FQDN,简单按首个冒号截断端口即可。
func normalizeHost(host string) string {
	host = strings.ToLower(strings.TrimSpace(host))
	if i := strings.IndexByte(host, ':'); i >= 0 {
		host = host[:i]
	}
	return host
}

// writeFileAtomic 同目录 tmp 写完再 rename 落定,避免 nginx 读到半截内容;rename 失败清理 tmp。
// 写前自动建父目录(自托底:全新机器无需运维预建 /www/wwwroot/geo)。
// conf 文件不含敏感信息,用 0o644(nginx 可读)。
func writeFileAtomic(path string, data []byte) error {
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
