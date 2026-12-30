// app.go 持有已装态下的完整 HTTP 服务装配。
package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"go.uber.org/zap"
	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/app/handlers"
	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/config"
	"github.com/yuanxujie/geo-system/internal/domain/announcement"
	"github.com/yuanxujie/geo-system/internal/domain/apikey"
	"github.com/yuanxujie/geo-system/internal/domain/apiprovider"
	"github.com/yuanxujie/geo-system/internal/domain/article"
	"github.com/yuanxujie/geo-system/internal/domain/articlecategory"
	"github.com/yuanxujie/geo-system/internal/domain/articlerule"
	"github.com/yuanxujie/geo-system/internal/domain/articleshare"
	"github.com/yuanxujie/geo-system/internal/domain/articleshortvideo"
	"github.com/yuanxujie/geo-system/internal/domain/audit"
	"github.com/yuanxujie/geo-system/internal/domain/auth"
	"github.com/yuanxujie/geo-system/internal/domain/automation"
	"github.com/yuanxujie/geo-system/internal/domain/automationexec"
	"github.com/yuanxujie/geo-system/internal/domain/b2bshop"
	"github.com/yuanxujie/geo-system/internal/domain/batchpublish"
	"github.com/yuanxujie/geo-system/internal/domain/batchtask"
	"github.com/yuanxujie/geo-system/internal/domain/branding"
	"github.com/yuanxujie/geo-system/internal/domain/browserengine"
	"github.com/yuanxujie/geo-system/internal/domain/chat"
	"github.com/yuanxujie/geo-system/internal/domain/conversiongoal"
	"github.com/yuanxujie/geo-system/internal/domain/credit"
	"github.com/yuanxujie/geo-system/internal/domain/customdomain"
	"github.com/yuanxujie/geo-system/internal/domain/customsite"
	"github.com/yuanxujie/geo-system/internal/domain/desktoplogin"
	"github.com/yuanxujie/geo-system/internal/domain/douyinlife"
	"github.com/yuanxujie/geo-system/internal/domain/embedding"
	"github.com/yuanxujie/geo-system/internal/domain/expiry"
	"github.com/yuanxujie/geo-system/internal/domain/generation"
	"github.com/yuanxujie/geo-system/internal/domain/geocheckup"
	"github.com/yuanxujie/geo-system/internal/domain/imagecategory"
	"github.com/yuanxujie/geo-system/internal/domain/imagegen"
	"github.com/yuanxujie/geo-system/internal/domain/imagejob"
	"github.com/yuanxujie/geo-system/internal/domain/install"
	"github.com/yuanxujie/geo-system/internal/domain/keywordgroup"
	"github.com/yuanxujie/geo-system/internal/domain/keywordtarget"
	"github.com/yuanxujie/geo-system/internal/domain/knowledge"
	"github.com/yuanxujie/geo-system/internal/domain/knowledgecategory"
	"github.com/yuanxujie/geo-system/internal/domain/knowledgeqnr"
	"github.com/yuanxujie/geo-system/internal/domain/lead"
	domainllm "github.com/yuanxujie/geo-system/internal/domain/llm"
	"github.com/yuanxujie/geo-system/internal/domain/media"
	"github.com/yuanxujie/geo-system/internal/domain/meiti"
	"github.com/yuanxujie/geo-system/internal/domain/metric"
	metricprober "github.com/yuanxujie/geo-system/internal/domain/metric/prober"
	metricrule "github.com/yuanxujie/geo-system/internal/domain/metric/rule"
	metrictemplate "github.com/yuanxujie/geo-system/internal/domain/metric/template"
	"github.com/yuanxujie/geo-system/internal/domain/migration"
	"github.com/yuanxujie/geo-system/internal/domain/node"
	"github.com/yuanxujie/geo-system/internal/domain/payment"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/domain/pricing"
	"github.com/yuanxujie/geo-system/internal/domain/prompt"
	"github.com/yuanxujie/geo-system/internal/domain/proxy"
	"github.com/yuanxujie/geo-system/internal/domain/scheduler"
	"github.com/yuanxujie/geo-system/internal/domain/selfmedia"
	"github.com/yuanxujie/geo-system/internal/domain/sensitivephrase"
	"github.com/yuanxujie/geo-system/internal/domain/site"
	"github.com/yuanxujie/geo-system/internal/domain/stationgroup"
	"github.com/yuanxujie/geo-system/internal/domain/systemsettings"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	"github.com/yuanxujie/geo-system/internal/domain/user"
	"github.com/yuanxujie/geo-system/internal/domain/wallet"
	"github.com/yuanxujie/geo-system/internal/domain/wechatmp"
	"github.com/yuanxujie/geo-system/internal/infra/browser"
	"github.com/yuanxujie/geo-system/internal/infra/db"
	"github.com/yuanxujie/geo-system/internal/infra/embedder"
	"github.com/yuanxujie/geo-system/internal/infra/nginx"
	"github.com/yuanxujie/geo-system/internal/infra/pybrowser"
	"github.com/yuanxujie/geo-system/internal/infra/queue"
	infraredis "github.com/yuanxujie/geo-system/internal/infra/redis"
	"github.com/yuanxujie/geo-system/internal/infra/sitetls"
	"github.com/yuanxujie/geo-system/internal/infra/tenantqueue"
	"github.com/yuanxujie/geo-system/internal/infra/vector"
	"github.com/yuanxujie/geo-system/internal/mcp"
	"github.com/yuanxujie/geo-system/internal/pkg/crypto"
	"github.com/yuanxujie/geo-system/internal/pkg/jwt"
	"github.com/yuanxujie/geo-system/internal/pkg/version"
	siterender "github.com/yuanxujie/geo-system/internal/render/site"
)

// App 已装态完整服务。
type App struct {
	cfg *config.Config
	log *zap.Logger

	db     *gorm.DB
	rdb    *redis.Client
	cipher *crypto.Cipher
	signer *jwt.Signer
	vec    *vector.Store

	// domain services
	tenantSvc            *tenant.Service
	userSvc              *user.Service
	authSvc              *auth.Service
	apiKeySvc            *apikey.Service
	providerSvc          *apiprovider.Service
	embeddingSvc         *embedding.Service
	llmSvc               *domainllm.Service
	promptSvc            *prompt.Service
	knowledgeSvc         *knowledge.Service
	knowledgeCategorySvc *knowledgecategory.Service
	knowledgeQnrSvc      *knowledgeqnr.Service // 知识库问卷问答(备语料,迁移0157)
	articleSvc           *article.Service
	articleShareSvc      *articleshare.Service
	articleShortVideoSvc *articleshortvideo.Service
	articleCategorySvc   *articlecategory.Service
	imageCategorySvc     *imagecategory.Service
	batchTaskSvc         *batchtask.Service
	genSvc               *generation.Service

	platformAccountSvc *platformaccount.Service
	desktopLoginSvc    *desktoplogin.Service
	desktopCleanupStop context.CancelFunc
	desktopCleanupWG   sync.WaitGroup
	videoBridgeStop    context.CancelFunc
	videoBridgeWG      sync.WaitGroup
	videoAccountSendMu sync.Mutex
	settingsSvc        *systemsettings.Service
	announcementSvc    *announcement.Service

	// 货币地基(P1):余额钱包 + 算力值
	walletSvc *wallet.Service
	creditSvc *credit.Service
	// 支付(P2):收款通道 + 充值订单
	paymentSvc  *payment.Service
	wechatMpSvc *wechatmp.Service
	// 差价计费 + 三方分账(P4)
	pricingSvc *pricing.Service
	// 套牌品牌 + 域名(P5)
	brandingSvc *branding.Service
	// 代理独立部署:节点授权(P6)
	nodeSvc                *node.Service
	nodeReleaseSvc         *node.ReleaseService
	nodeUpdateSvc          *node.UpdateService // 仅 node 模式非 nil:节点自更新(一键拉中心最新可分发版本)
	fedClient              *node.FedClient     // 仅 node 模式非 nil:节点→中心 联邦客户端
	nodeAgentID            atomic.Int64        // 仅 node 模式:本节点所属代理 id(从中心 fed.Account 学得),供新建企业锚定归属
	nodeFabricationAllowed atomic.Bool         // 仅 node 模式:中心是否授权本代理「看板真假参半」(fed.Account 下发);默认 false=fail-closed 纯真
	nodeSelfmediaAllowed   atomic.Bool         // 仅 node 模式:中心是否授权本代理「自媒体发文」能力(fed.Account 下发);默认 false=fail-closed,未授权时节点不能为客户开启自媒体
	nodeCustomSiteAllowed  atomic.Bool         // 仅 node 模式:中心是否授权本代理「自定义站点」能力(fed.Account 下发,迁移0169);默认 false=fail-closed

	mediaSquareSvc            *meiti.Service
	batchPublishSvc           *batchpublish.Service
	selfmediaSvc              *selfmedia.Service
	customsiteSvc             *customsite.Service // 自定义站点发布(HTTP 直发客户自有网站,迁移0169)
	convGoalSvc               *conversiongoal.Service
	sensitiveSvc              *sensitivephrase.Service    // 敏感话术模板(备语料,迁移0154)
	articleRuleSvc            *articlerule.Service        // 文章规则模板(备语料,五阶段分类,迁移0155)
	geoCheckupSvc             *geocheckup.Service         // GEO体检报告发起记录(迁移0158;执行复用 metric)
	stationGroupSvc           *stationgroup.Service       // 站群接入账号(url+key)控制面,迁移0165
	stationGroupPublishWorker *stationgroup.PublishWorker // 持久化站群发布 worker,迁移0175
	keywordGroupSvc           *keywordgroup.Service
	keywordTargetSvc          *keywordtarget.Service
	mediaSvc                  *media.Service
	imageGenSvc               *imagegen.Service
	imageJobSvc               *imagejob.Service
	proxySvc                  *proxy.Service
	automationSvc             *automation.Service
	auditSvc                  *audit.Service
	autoExecSvc               *automationexec.Service
	schedulerSvc              *scheduler.Service
	siteSvc                   *site.Service
	leadSvc                   *lead.Service
	chatSvc                   *chat.Service
	siteRenderEngine          *siterender.Engine
	// 客户自有域名 server_name 清单维护(stock nginx 方案;仅 site.nginx_reconcile_enabled=true 时非 nil)。
	// 可由「系统状态→自有域名 HTTPS 一键配置」运行时热构造,故访问统一过 reconcilerMu。
	nginxReconciler *nginx.Reconciler
	reconcilerMu    sync.Mutex
	// configPath:启动时的 config.yaml 路径,供运行时持久化少量超管动作改动(PersistSite)。
	configPath string
	cfgWriteMu sync.Mutex // 串行化 config.yaml 重写
	// cfgPersist:config.yaml 的「持久化视图」,仅在 cfgWriteMu 下被 PersistSite 读写。
	// 必须独立于 a.cfg 并【累积】历次运行时改动:a.cfg 装配后视为只读、被多处无锁读,就地改它会
	// 引发数据竞争;而运行时改动(邮箱/令牌等)只进原子热值、从不回写 a.cfg,若每次都从 a.cfg 重拷贝,
	// 同一请求内多次 PersistSite 会互相覆盖(详见 PersistSite 注释)。
	cfgPersist *config.Config
	// tlsToken:tls-pending 当前生效令牌(热值),「一键配置」可运行时换发,零重启即生效。
	tlsToken atomic.Pointer[string]
	// acmeEmail:ACME 注册邮箱热值(与 tlsToken 同理)。config 装配后视为只读,故运行时改动走热值而非改 cfg。
	acmeEmail atomic.Pointer[string]
	// customDomainSetup:acme 安装(geo-cert-setup.sh)异步进度,进程内单例供轮询。
	customDomainSetup *customdomain.Setup
	uploadsDir        string
	metricShotRoot    string // metric 截图根目录(迁移导出/导入 storage 文件用)

	queue                *queue.Client
	worker               *generation.Worker
	browser              *browser.Manager
	chromiumInstaller    *browser.Installer
	chromiumDepInstaller *browser.DepInstaller
	// pybrowserSup:独立 Python 浏览器服务子进程管理器(纯新增,默认关闭→不启动)。
	pybrowserSup *pybrowser.Supervisor
	// pyClient:geo-pybrowser HTTP 客户端;browserEngineResolver:动作×租户×平台引擎路由(默认全 go)。
	pyClient              *pybrowser.Client
	browserEngineResolver *browserengine.Resolver

	// 内置 embedding 模型(bge-small-zh + onnxruntime),首启动自动下载到 storage/embed。
	// embedding.Service 持有它作为"无 provider 时的兜底真模型"。
	embedderInstaller    *embedder.Installer
	embedderDepInstaller *embedder.DepInstaller

	// metric(测效果)
	metricRepo        *metric.Repository
	metricRuleSvc     *metricrule.Service
	metricTemplateSvc *metrictemplate.Service
	metricProberFac   *metricprober.Factory
	metricSvc         *metric.Service
	metricAnalyzer    *metric.Analyzer
	metricScheduler   *metric.Scheduler

	srv     *http.Server
	tlsSrv  *http.Server // 仅 cfg.Site.AutocertEnabled=true 时启用
	tlsHTTP *http.Server // 仅 cfg.Site.AutocertEnabled=true 时启用,80 端口 challenge + 跳 https
}

// nodeHealthURL 由监听地址(如 ":8300" / "127.0.0.1:8300")拼出本机健康检查 URL,供节点自更新脚本验活。
func nodeHealthURL(addr string) string {
	addr = strings.TrimSpace(addr)
	port := "8300"
	if i := strings.LastIndex(addr, ":"); i >= 0 && i+1 < len(addr) {
		port = addr[i+1:]
	}
	return "http://127.0.0.1:" + port + "/api/v1/health"
}

// stationGroupTenantEnabled 是 portal、worker 共用的执行期总闸，避免路由与后台状态机规则漂移。
func (a *App) stationGroupTenantEnabled(tenantID int64) bool {
	if node.IsNode() || (a.cfg != nil && a.cfg.Node.Mode == "node") {
		if a.settingsSvc == nil {
			return true
		}
		return !a.settingsSvc.Bool(systemsettings.CatGeneral, systemsettings.KeyNodeStationGroupOff)
	}
	if a.tenantSvc == nil {
		return false
	}
	parentID := a.tenantSvc.ParentAgentID(tenantID)
	return parentID == 0 || a.tenantSvc.StationGroupAgentEnabled(parentID)
}

// seedDefaultKnowledgeForTenant 为新建企业异步插入 7 份默认知识库模板(白标 {{占位符}})。
//
// 触发点(统一入口,三处建企业共用一份逻辑):
//   - tenant.Service.Create 成功建 enterprise 后的回调 OnEnterpriseCreated → 覆盖「超管建企业」「代理建客户」;
//   - 自助注册 SignupHandler.Signup 提交事务成功后(不走 tenant.Create,经注入的同名引用调用)。
//
// 设计(best-effort,绝不阻断/失败企业创建):
//   - 整段在独立 goroutine 异步执行,用 context.Background()+60s 超时(不借用请求事务 / 请求 ctx);
//   - 用各 domain service 自带的 DB 句柄;
//   - 先用 knowledgecategory.EnsureByName 把「品牌/案例/服务」解析或创建成 category_id,失败的分类落默认桶(0);
//   - 再调 knowledge.SeedDefaults(按 title 幂等去重;createdBy=0 仅审计);
//   - 任何失败(含 embedding 失败)只记日志;SeedDefaults 幂等,重复触发只 skip。
func (a *App) seedDefaultKnowledgeForTenant(tenantID int64) {
	if tenantID <= 0 || a.knowledgeSvc == nil {
		return
	}
	go func() {
		defer func() {
			if r := recover(); r != nil {
				a.log.Error("seed default knowledge: panic recovered",
					zap.Int64("tenant_id", tenantID), zap.Any("recover", r))
			}
		}()
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()

		// 防孤儿:代理建客户路径在 tenants.Create 成功后即异步播种,但若随后建管理员失败会软删该组织
		// (createOrgWithAdmin 回滚)。这里再校验组织仍存在且未软删、且为 enterprise,避免给已回滚的租户
		// 写入孤儿知识/分类。Get 用 db.First 走 GORM 软删 scope,软删组织取不到 → 跳过。
		if a.tenantSvc != nil {
			org, err := a.tenantSvc.Get(tenantID)
			if err != nil || org == nil || org.OrgType != "enterprise" {
				a.log.Warn("seed default knowledge: tenant not active enterprise, skip",
					zap.Int64("tenant_id", tenantID), zap.Error(err))
				return
			}
		}

		// 解析/创建模板分类(品牌/案例/服务)→ category_id 映射;单个分类失败不致命,落默认分类(0)。
		catIDByName := make(map[string]int64, len(knowledge.DefaultCategoryNames))
		if a.knowledgeCategorySvc != nil {
			for _, name := range knowledge.DefaultCategoryNames {
				id, err := a.knowledgeCategorySvc.EnsureByName(tenantID, 0, name)
				if err != nil {
					a.log.Warn("seed default knowledge: ensure category failed (fallback default bucket)",
						zap.Int64("tenant_id", tenantID), zap.String("category", name), zap.Error(err))
					continue
				}
				if id > 0 {
					catIDByName[name] = id
				}
			}
		}

		created, skipped, embedFailed, err := a.knowledgeSvc.SeedDefaults(ctx, tenantID, 0, catIDByName)
		if err != nil {
			a.log.Warn("seed default knowledge: seed failed",
				zap.Int64("tenant_id", tenantID), zap.Error(err))
			return
		}
		a.log.Info("seed default knowledge: done",
			zap.Int64("tenant_id", tenantID),
			zap.Int("created", created), zap.Int("skipped", skipped), zap.Int("embed_failed", embedFailed))
	}()
}

// New 装配 App:连 DB / Redis / cipher / signer / 各 domain service / 跑 AutoMigrate。
// configPath 为启动时 config.yaml 路径,供运行时少量超管动作持久化(可空 → 退化为不落盘)。
func New(cfg *config.Config, log *zap.Logger, configPath string) (*App, error) {
	if cfg == nil {
		return nil, errors.New("nil config")
	}

	// DB
	gdb, err := db.Open(cfg.Database)
	if err != nil {
		return nil, fmt.Errorf("open db: %w", err)
	}
	// Redis
	rdb, err := infraredis.Open(cfg.Redis)
	if err != nil {
		_ = db.Close(gdb)
		return nil, fmt.Errorf("open redis: %w", err)
	}
	// 批量生成队列(geo:queue:generate)是普通 Redis List:Redis 无持久化时,重启 / maxmemory
	// 逐出会丢未消费的 job,对应 batch_task 会卡住(由 worker 周期 reconcile 兜底标 failed)。
	// 启动期尽力探测并告警,提醒运维开启 AOF/RDB;CONFIG GET 被禁用时静默跳过,不误报。
	if ok, detail := infraredis.CheckPersistence(rdb); !ok {
		log.Warn("redis persistence not enabled", zap.String("detail", detail))
	}
	// AutoMigrate(已装态启动期自动跑 pending migration)
	if err := db.AutoMigrate(gdb); err != nil {
		_ = db.Close(gdb)
		_ = rdb.Close()
		return nil, fmt.Errorf("auto migrate: %w", err)
	}
	log.Info("db migrated to latest")

	// Cipher / Signer
	cipher, err := crypto.New(cfg.Crypto.MasterKey)
	if err != nil {
		_ = db.Close(gdb)
		_ = rdb.Close()
		return nil, fmt.Errorf("cipher: %w", err)
	}
	signer, err := jwt.New(cfg.JWT.Secret, cfg.JWT.Issuer)
	if err != nil {
		_ = db.Close(gdb)
		_ = rdb.Close()
		return nil, fmt.Errorf("jwt: %w", err)
	}

	a := &App{
		cfg:               cfg,
		log:               log,
		db:                gdb,
		rdb:               rdb,
		cipher:            cipher,
		signer:            signer,
		configPath:        configPath,
		customDomainSetup: &customdomain.Setup{},
	}
	// tls-pending 令牌 / ACME 邮箱热值初值 = 启动期 config 值(之后「一键配置」可热改、零重启生效)。
	a.SetTLSToken(cfg.Site.TLSCronToken)
	a.SetACMEEmail(cfg.Site.AutocertEmail)

	// Domain services
	a.tenantSvc = tenant.NewService(gdb)
	a.userSvc = user.NewService(gdb)
	a.userSvc.SetAccountSyncEnqueuer(a.enqueueVideoAccountTx)
	// 建号时校验 role↔org_type 一致性(agent_* 只能在代理组织、org_* 只能在企业组织)。
	a.userSvc.SetOrgTypeResolver(a.tenantSvc.OrgTypeOf)
	a.authSvc = auth.NewService(gdb, rdb, signer, a.userSvc, cfg.JWT.AdminTTL, cfg.JWT.AccessTTL)
	a.apiKeySvc = apikey.NewService(gdb)
	a.providerSvc = apiprovider.NewService(gdb, cipher)

	// 内置 embedding 模型 Installer:storage/embed 目录,首启动后台异步下载,
	// 失败不阻塞 server 启动;首个 RAG 请求触发时若仍未就绪,Service.Embed 会
	// 自然回退到 LLM provider(若配置)或返回 ErrNoProvider。
	// admin "立即安装"按钮调 Reinstall。
	embedDir, _ := cfg.StoragePath("embed")
	// node 模式:在 embedder 预热 goroutine 启动【之前】注入"从中心拉取"下载源(URL 指向中心
	// /api/v1/node/embedder/model,带 license 头)。必须早于 Resolve:resolve() 的 needs_config 门禁
	// (IsModelURLConfigured)会在 onnxruntime 已存在、跳过网络下载时几乎瞬时命中,若此时 provider 尚未注入,
	// 节点会误判"无可用源"进入 needs_config 而永不自动从中心拉模型。只依赖 cfg/编译期常量,可安全前移。
	if node.IsNode() || cfg.Node.Mode == "node" {
		lic := strings.TrimSpace(cfg.Node.LicenseKey)
		centralBase := node.CentralAPI()
		embedder.SetNodeCenterSourceProvider(func(assetID string) *embedder.Source {
			if lic == "" || centralBase == "" || assetID != "model" {
				return nil
			}
			return &embedder.Source{
				Label:   "中心源",
				URL:     centralBase + "/api/v1/node/embedder/model",
				Region:  "custom",
				Headers: map[string]string{"X-Node-License": lic},
			}
		})
	}
	a.embedderInstaller = embedder.NewInstaller(embedder.InstallOptions{
		BaseDir: embedDir,
		Logger:  log,
	})
	a.embedderDepInstaller = embedder.NewDepInstaller()
	go a.embedderInstaller.Resolve(context.Background())

	a.embeddingSvc = embedding.NewService(a.providerSvc, a.embedderInstaller)
	a.llmSvc = domainllm.NewService(a.providerSvc)
	textModelQueue := tenantqueue.New(rdb, "text-model")
	a.llmSvc.SetTenantQueue(textModelQueue)
	// 注入「企业选定模型」解析器:把 tenantID 解析成 organizations.llm_provider_id(0=平台默认)。
	// 轻量直查(只取一列,主键命中);中心与节点共用——节点解析本地 org 选的中心 provider id 透传中心履约。
	// 组织不存在/已软删 → 0(回落平台默认)。企业 llm_provider_id=0 的行为与升级前完全一致(向后兼容)。
	a.llmSvc.SetModelResolver(func(tenantID int64) int64 {
		if tenantID <= 0 {
			return 0
		}
		var pid int64
		gdb.Table("organizations").Select("llm_provider_id").
			Where("id = ? AND deleted_at IS NULL", tenantID).Scan(&pid)
		return pid
	})
	a.promptSvc = prompt.NewService(gdb)
	if !node.IsNode() && cfg.Node.Mode != "node" {
		a.promptSvc.SetSharedPlatformAllowed(a.tenantSvc.PlatformPromptsAllowed)
		removed, cleanupErr := a.promptSvc.RemoveLegacyPlatformCopies()
		if cleanupErr != nil {
			return nil, fmt.Errorf("remove legacy platform prompt copies: %w", cleanupErr)
		}
		if removed > 0 {
			log.Info("removed legacy platform prompt copies", zap.Int64("count", removed))
		}
	}
	// 转换文案的四套内置提示词只作为首次初始化默认值；平台后台后续保存的
	// 正文/启停/版本均在 prompt_templates 中持久化，启动时绝不覆盖。
	if err := a.promptSvc.EnsureArticleConversionPrompts(handlers.ArticleConversionPromptSeeds()); err != nil {
		log.Warn("初始化文章转换文案提示词失败", zap.Error(err))
	}

	// Vector store(chromem-go 持久化目录 = storage/vectors)
	vecDir, err := cfg.StoragePath(cfg.Storage.VectorsDir)
	if err != nil {
		_ = db.Close(gdb)
		_ = rdb.Close()
		return nil, fmt.Errorf("vectors dir: %w", err)
	}
	vec, err := vector.Open(vecDir, true, a.embeddingSvc.Factory())
	if err != nil {
		_ = db.Close(gdb)
		_ = rdb.Close()
		return nil, fmt.Errorf("open vector store: %w", err)
	}
	a.vec = vec
	a.knowledgeSvc = knowledge.NewService(gdb, vec, a.embeddingSvc, log)
	a.knowledgeCategorySvc = knowledgecategory.NewService(gdb)
	a.knowledgeQnrSvc = knowledgeqnr.NewService(gdb) // 问卷问答:状态机+存取(AI 编排在 handler)

	// 系统设置中心(worker 依赖它,所以放最前);启动期写默认 spec(已存在保留旧值)。
	a.announcementSvc = announcement.NewService(gdb, log)
	a.settingsSvc = systemsettings.NewService(gdb)
	if err := a.settingsSvc.RegisterDefaults(systemsettings.AllSpecs()); err != nil {
		log.Warn("register default settings failed (continuing)", zap.Error(err))
	}
	// 新建企业默认试用期(天)取自系统设置,运行时可调;tenant.Create 据此收口默认到期,绝不默认永久。
	a.tenantSvc.TrialDaysFn = func() int {
		return a.settingsSvc.Int(systemsettings.CatGeneral, systemsettings.KeyTrialDays)
	}
	// 新建企业(超管建企业 / 代理建客户,均走 tenant.Create)成功后,异步为其插入 7 份默认知识库模板。
	// 仅 org_type=enterprise 触发(守卫在 tenant.Create 内,建代理不灌知识库);best-effort,不阻断建企业。
	// 自助注册(signup)不走 tenant.Create,另在 SignupHandler 注入同一方法(见下方 signupH)。
	a.tenantSvc.OnEnterpriseCreated = a.seedDefaultKnowledgeForTenant
	// 货币地基(P1):余额钱包 + 算力值(固定兑换率走 system_settings 的 billing 分类)。
	a.walletSvc = wallet.NewService(gdb, log)
	a.creditSvc = credit.NewService(gdb, a.walletSvc, a.settingsSvc, log)
	if err := a.settingsSvc.RegisterDefaults(credit.BillingSettings()); err != nil {
		log.Warn("register billing settings failed (continuing)", zap.Error(err))
	}
	// 支付(P2):收款通道配置 + 充值订单;回调 URL 拼自 cfg.Site.URL。
	a.paymentSvc = payment.NewService(gdb, cipher, a.walletSvc, cfg.Site.URL, log)
	a.wechatMpSvc = wechatmp.NewService(gdb, cipher) // 公众号对接(R12),密钥经 master_key 加密
	// 独立节点:本地 platform 行即节点代理自己的公众号,ResolveForTenant 一律解析到它
	// (节点客户 parent_agent_id 是中心侧代理 id,节点库无对应 agent 号,中心语义会永远落空)。
	a.wechatMpSvc.SetNodeMode(node.IsNode() || cfg.Node.Mode == "node")
	// 差价计费 + 三方分账(P4)
	a.pricingSvc = pricing.NewService(gdb, a.walletSvc, a.creditSvc, log)
	// 套牌品牌 + 域名(P5):平台主域从 cfg.Site.URL 推导,用于二级域名解析。
	a.brandingSvc = branding.NewService(gdb, log, cfg.Site.URL)
	// 登录入口隔离的灰度降级:让 auth 能判断某代理是否已配置可解析入口(未配则其客户暂走中心)。
	a.authSvc.SetAgentEntranceChecker(a.brandingSvc.HasEntrance)
	// 自有域名手动上传证书的落盘目录(须与 nginx 变量证书读取路径一致)。
	a.brandingSvc.SetCustomCertsDir(cfg.Site.CustomCertsDir)
	// 代理独立部署:节点授权签发/校验(P6)。
	a.nodeSvc = node.NewService(gdb, log)
	// 发布包「中心现编现打」(P6.2):产物落 storage/releases。
	releasesDir, _ := cfg.StoragePath(cfg.Storage.ReleasesDir)
	toolchainDir, _ := cfg.StoragePath("toolchain") // Go 工具链一键自动安装的落地目录
	a.nodeReleaseSvc = node.NewReleaseService(gdb, log, node.ReleaseBuildConfig{
		SourceDir:    cfg.Release.SourceDir,
		GoBin:        cfg.Release.GoBin,
		OutputDir:    releasesDir,
		TargetOS:     cfg.Release.TargetOS,
		TargetArch:   cfg.Release.TargetArch,
		ToolchainDir: toolchainDir,
		GoProxy:      cfg.Release.GoProxy,
	})
	// 进程重启/崩溃会遗留 building 状态的发布记录(其构建 goroutine 已不存在),启动时清扫为 failed,
	// 避免前端永久轮询、版本号被占用。
	a.nodeReleaseSvc.ReconcileStuckBuilds()
	// node 模式:扣费/退款转调中心(pricing 分流到 fed)+ 启动连通性自检。
	// 形态以编译期固化的 compiledMode 为准(节点构建恒为 node),兼容 config 显式 node。
	if node.IsNode() || cfg.Node.Mode == "node" {
		fed := node.NewFedClient(cfg.Node.LicenseKey)
		a.fedClient = fed
		// 0194 的默认提示词迁移在中心/节点共用。节点必须先把尚无中心来源标记的种子行
		// 置为不可用，只有完成一次受 license 保护的同步后才能向企业开放二次优化。
		if err := a.promptSvc.PrepareNodeArticleRewritePromptCache(); err != nil {
			log.Warn("node 模式:初始化文章二次优化提示词缓存失败", zap.Error(err))
		}
		if err := a.promptSvc.PrepareNodeArticleConversionPromptCache(); err != nil {
			log.Warn("node 模式:初始化转换文案提示词缓存失败", zap.Error(err))
		}
		// 节点自更新服务(一键拉中心最新可分发版本)。healthURL 取本机监听端口的健康检查地址。
		a.nodeUpdateSvc = node.NewUpdateService(fed, version.Current().Version, nodeHealthURL(cfg.Server.Addr), log)
		// 注入「进程内原地重启」触发器:节点自更新替换好二进制后调它 —— 先优雅停机(排空 in-flight + 关 DB/Redis),
		// 再 syscall.Exec 自换映像(PID 不变)。宝塔「Go 项目管理」守护进程看不到进程消失:不会抢端口、也不
		// 依赖宝塔是否会自动拉起,从根上绕开旧「分离式 bash 重启器 + 守护」双重管理冲突(线上表现:更新后停止、需人工重启)。
		a.nodeUpdateSvc.SetRestartTrigger(func(execPath string) {
			go func() {
				a.log.Info("节点自更新:优雅停机后原地重启", zap.String("exec", execPath))
				ctx, cancel := context.WithTimeout(context.Background(), a.cfg.Server.ShutdownTimeout)
				_ = a.Shutdown(ctx)
				cancel()
				// syscall.Exec 替换本进程映像为新二进制(Linux/macOS;Windows 走 manual 路径不会到这)。
				// 成功则永不返回;失败极罕见(已 -version 预检过),此时已停机无法回滚,退出让守护拉起新二进制。
				if err := node.ReExecInPlace(execPath, os.Args, os.Environ()); err != nil {
					a.log.Error("节点自更新:原地重启 exec 失败,进程退出交由守护拉起", zap.Error(err))
					os.Exit(1)
				}
			}()
		})
		if fed.Enabled() {
			a.pricingSvc.EnableNodeMode(fed) // 文章/图片/媒体扣费回中心计量
			a.creditSvc.SetNodeMode(true)    // 节点禁本地余额自助兑换算力(防绕过代理预扣池串池)
			// syncAccount 拉中心账户:学得本节点所属代理 id(锚定新建企业归属)+ 同步「看板真假参半」授权位。
			// 失败不改缓存位(保持上次/初始 false=fail-closed 纯真),避免短暂网络抖动放开真假参半。
			syncAccount := func() {
				if acct, err := fed.Account(); err != nil {
					log.Warn("node 模式:无法连接中心(检查 license_key 与网络)", zap.Error(err))
				} else {
					a.nodeAgentID.Store(acct.AgentTenantID) // 学得本节点所属代理 id,供新建企业锚定归属
					a.nodeFabricationAllowed.Store(acct.DashboardFabricationAllowed)
					a.nodeSelfmediaAllowed.Store(acct.SelfmediaAgentEnabled)   // 「自媒体发文」代理能力位:节点为客户开关自媒体须此授权
					a.nodeCustomSiteAllowed.Store(acct.CustomSiteAgentEnabled) // 「自定义站点」代理能力位同口径(迁移0169)
					// 兑换率严格遵循中心、代理不可改:把中心权威 CreditsPerYuan 同步进节点本地 billing 设置,
					// 使节点显示/估算与中心一致;代理在节点改了也会被下轮同步覆盖。真实兑换本就用中心值(ConvertNodePoolToCredits)。
					if acct.CreditsPerYuan > 0 {
						if e := a.settingsSvc.Set(credit.SettingsCategory, credit.KeyCreditsPerYuan, fmt.Sprintf("%d", acct.CreditsPerYuan)); e != nil {
							log.Warn("node 模式:同步中心兑换率失败", zap.Error(e))
						}
					}
					log.Info("node 模式:已连接中心",
						zap.Int64("agent_tenant_id", acct.AgentTenantID),
						zap.Int64("credits", acct.Credits), zap.Int64("balance_cents", acct.BalanceCents),
						zap.Bool("dashboard_fabrication_allowed", acct.DashboardFabricationAllowed),
						zap.Bool("selfmedia_agent_enabled", acct.SelfmediaAgentEnabled))
				}
			}
			go syncAccount()
			// 节点启动期对账:续做/回滚上次进程崩溃残留的 pending「余额兑算力」记录,消除「中心已折算但本地未提交」漂移。
			go a.pricingSvc.ReconcilePendingConverts()
			// 节点启动期对账:续做残留 pending 的「删除客户→返还代理」记录(本地已清零客户但中心退回未完成),绝不丢代理的钱。
			go a.pricingSvc.ReconcilePendingReclaims()
			// 预付费改造存量赦免:把节点存量本地客户余额合计写入代理预扣池而【不补扣代理】(平台认历史),
			// 使存量客户既有余额在「消费核销预扣池」新模型下仍可消费。
			// 【不在启动自动执行】:启动 goroutine 与并发充值有竞态(充值同笔可能被既入池又计入赦免合计→双计)。
			// 改为运维显式一次性触发:节点运营者升级后在「代理钱包」点「赦免存量额度」(NodeAccountHandler.AmnestySeed),
			// 此时无并发充值,合计准确;中心按 license 幂等只认一次。无线上存量节点时无需执行。
			// 节点定价规则同步:供本地算「客户应付价=底价+代理加价」。代理在中心改加价不频繁,
			// 故用【长间隔】(随 30min 上报)同步,不能太短(避免频繁打中心);资源/底价则在客户请求时实时拉中心。
			syncPricing := func() {
				var pr struct {
					Rules  []pricing.PricingRule   `json:"rules"`
					Prices []pricing.CreditPricing `json:"prices"`
				}
				if err := fed.FetchPricing(&pr); err != nil {
					log.Warn("node 定价规则同步失败(代理加价暂沿用上次/为 0)", zap.Error(err))
				} else if e := a.pricingSvc.ImportForNode(pr.Rules, pr.Prices); e != nil {
					log.Warn("node 定价规则落库失败", zap.Error(e))
				}
			}
			go syncPricing() // 启动先拉一次
			// 平台托管的文章提示词自动同步：启动立即拉取，此后每分钟按版本检查。
			// 网络失败时保留最后一次成功缓存；从未成功同步的节点保持 disabled。
			syncManagedArticlePrompts := func() {
				if _, err := node.SyncArticleRewritePrompt(fed, a.promptSvc); err != nil {
					log.Warn("node 文章二次优化提示词同步失败(沿用最后缓存)", zap.Error(err))
				}
				if _, err := node.SyncArticleConversionPrompts(fed, a.promptSvc); err != nil {
					log.Warn("node 转换文案提示词同步失败(沿用最后缓存)", zap.Error(err))
				}
			}
			go syncManagedArticlePrompts()
			go func() {
				t := time.NewTicker(time.Minute)
				defer t.Stop()
				for range t.C {
					syncManagedArticlePrompts()
				}
			}()
			// 内容统计周期上报中心(供超管查阅)+ 周期重同步定价规则(代理加价更新随之生效)。
			go func() {
				report := func() {
					var tenants, articles, kb, images int64
					gdb.Table("organizations").Where("org_type = ?", "enterprise").Count(&tenants)
					gdb.Table("articles").Count(&articles)
					gdb.Table("knowledge_items").Count(&kb)
					gdb.Table("media_items").Count(&images)
					if err := fed.Report(node.ContentStats{
						Tenants: int(tenants), Articles: int(articles),
						KnowledgeItems: int(kb), Images: int(images),
						BaseURL: cfg.Site.URL, // 上报本地公网地址,供中心"代入代理端"跳转
					}); err != nil {
						log.Warn("node 内容上报失败", zap.Error(err))
					}
				}
				time.Sleep(30 * time.Second) // 启动后稍等中心可达
				report()
				t := time.NewTicker(30 * time.Minute)
				defer t.Stop()
				for range t.C {
					report()
					syncPricing()                           // 周期重同步(长间隔)
					syncAccount()                           // 周期重同步代理 id + 「看板真假参半」授权位(超管改授权后随之生效)
					a.pricingSvc.ReconcilePendingReclaims() // 周期续做残留 pending 的删除返还(把"必回"最坏延迟从下次重启降到 ≤30min)
					if aid := a.nodeAgentID.Load(); aid > 0 {
						a.pricingSvc.CheckNodePoolConsistency(aid) // 周期对账:池!=Σ客户本地则告警(价表漂移等)
					}
				}
			}()
		} else {
			log.Warn("node 模式已开启,但 license_key 未配置,扣费仍走本地(请尽快配置授权)")
		}
	}
	// 把"读 GitHub 加速器 host"的能力暴露给 embedder 包,让运维在 admin 端改完
	// system_settings.embedder.gh_proxy_host 后,下次 onnxruntime 下载请求立即生效。
	// 注:embedderInstaller 启动期 Resolve goroutine 此时可能已在跑,
	// 它在调 OnnxRuntimeAsset() 时才查 host,所以这里注入只要在第一次下载发生前完成即可——
	// 实际上下载前会先做网络探测、TCP 拨号,几毫秒延迟足够;不严格保证也只是首启动短暂用 default。
	embedder.SetGHProxyHostProvider(func() string {
		return a.settingsSvc.String(systemsettings.CatEmbedder, systemsettings.KeyEmbedderGHProxyHost)
	})
	// 类似地,把"读自定义模型 URL / onnxruntime URL"的能力暴露给 embedder。
	// admin 在 UI 上填的 URL 优先于默认源(GCS / GitHub),便于国内服务器走自家镜像。
	embedder.SetCustomURLProvider(func(key string) string {
		return a.settingsSvc.String(systemsettings.CatEmbedder, key)
	})

	// 转化目标 service 提前到 genSvc 之前初始化:文章生成需要 ConversionGoalID 注入 prompt
	a.convGoalSvc = conversiongoal.NewService(gdb)
	// 备语料两模板域(迁移 0154/0155):敏感话术模板(生成禁用词)+ 文章规则模板(生成参数一键预设)
	a.sensitiveSvc = sensitivephrase.NewService(gdb)
	a.articleRuleSvc = articlerule.NewService(gdb)
	// GEO 体检报告发起记录(迁移 0158;体检执行完全复用 metric 域)
	a.geoCheckupSvc = geocheckup.NewService(gdb)
	// 站群控制面(迁移0165):账号 api_key 经 master_key(AAD=station-group)加密
	a.stationGroupSvc = stationgroup.NewService(gdb, cipher, cfg.Server.OutboundDevAllowedHosts...)
	a.stationGroupSvc.SetPricing(a.pricingSvc)

	// 文章生成域
	a.articleSvc = article.NewService(gdb)
	a.articleShareSvc = articleshare.NewService(gdb, cipher)
	a.articleShortVideoSvc = articleshortvideo.NewService(gdb)
	a.articleCategorySvc = articlecategory.NewService(gdb)
	a.imageCategorySvc = imagecategory.NewService(gdb)
	a.batchTaskSvc = batchtask.NewService(gdb)
	a.genSvc = generation.NewService(a.promptSvc, a.knowledgeSvc, a.llmSvc, a.providerSvc, a.articleSvc, a.convGoalSvc, log)
	a.genSvc.SetTenantQueue(textModelQueue)
	// 模板内建变量({{company_name}}/{{brand}}/{{industry}} 等)的企业信息来源:
	// AI 生成与代理下发的模板按「系统已填真实值」契约设计,这里兑现契约(见 generation.buildMessages)。
	a.genSvc.SetOrgInfoResolver(func(tenantID int64) generation.OrgInfo {
		o, err := a.tenantSvc.Get(tenantID)
		if err != nil || o == nil {
			return generation.OrgInfo{}
		}
		name := o.DisplayName
		if name == "" {
			name = o.Name
		}
		return generation.OrgInfo{Name: name, Industry: o.Industry}
	})
	a.queue = queue.NewClient(rdb)
	// worker 并发度由 generation 包内部固定(workerConcurrency),不再走 systemsettings。
	// imageJobs / articles 此处暂传 nil:imageJobSvc 在下方 ~319 行才初始化 — Start()
	// 调用前再通过 SetImageJobs 注入,使得批量任务也能触发 AutoCover/AutoInline 后置任务。
	a.worker = generation.NewWorker(a.queue, a.genSvc, a.batchTaskSvc, nil, a.articleSvc, a.pricingSvc, log)
	a.stationGroupPublishWorker = stationgroup.NewPublishWorker(
		gdb, a.stationGroupSvc, a.genSvc, a.articleSvc, a.pricingSvc, a.stationGroupTenantEnabled, log,
	)

	// 企业 AI 官网 + 留资 + AI 客服
	a.siteSvc = site.NewService(gdb)
	a.leadSvc = lead.NewService(gdb)
	a.chatSvc = chat.NewService(gdb)
	// 启动期 seed 系统主题(幂等)。失败仅 warn,不阻塞 server 启动。
	if err := a.siteSvc.SeedSystem(); err != nil {
		log.Warn("seed system themes failed (continuing)", zap.Error(err))
	}
	// SSR 渲染引擎(模板在启动期一次性解析)
	engine, err := siterender.NewEngine()
	if err != nil {
		_ = db.Close(gdb)
		_ = rdb.Close()
		return nil, fmt.Errorf("init site render engine: %w", err)
	}
	a.siteRenderEngine = engine

	// 客户自有域名 server_name 清单维护(stock nginx 方案,共享 IP 混部必需)。
	// 域名来源同时覆盖两条绑定线(与 /tls-pending 同口径,缺一不可):
	//   - 代理白标自有域名:branding.VerifiedCustomDomains(已 DNS 校验)
	//   - 企业 AI 官网自有域名:site.CertEligibleDomains(已发布 + 有 ICP)
	// 仅 cfg.Site.NginxReconcileEnabled=true 时启用(Windows 开发 / 未用 stock 方案时保持 nil = 全程 no-op)。
	if cfg.Site.NginxReconcileEnabled {
		a.nginxReconciler = nginx.New(nginx.Config{
			ConfPath:  cfg.Site.CustomDomainsConf,
			TestCmd:   cfg.Site.NginxTestCmd,
			ReloadCmd: cfg.Site.NginxReloadCmd,
			Sources: []nginx.DomainSource{
				a.brandingSvc.VerifiedCustomDomains, // 代理白标域名绑定
				a.siteSvc.CertEligibleDomains,       // 企业 AI 官网域名绑定
			},
			Log: log,
		})
	}
	// hook 恒指向稳定的 a.kickReconcile(内部按当前 reconciler 路由)。这样「系统状态一键配置」
	// 运行时热构造/替换 reconciler 时无需改 service 的 hook 字段——既避免与并发 kickReconcile 读取
	// 形成数据竞争,也杜绝新旧两个 reconciler 同时在跑。reconciler 为 nil 时 kickReconcile 自然 no-op。
	a.brandingSvc.SetReconcileHook(a.kickReconcile)
	a.siteSvc.SetReconcileHook(a.kickReconcile)
	// 认证守卫下沉为服务层不变量:站点发布是对外动作,与 portal 的 CertVerifiedGate 同语义,
	// 但不依赖路由挂载——任何调用 PublishSite 的路径都强制企业认证已通过。
	a.siteSvc.SetCertGuard(a.tenantSvc.EnsureCertVerified)

	// 关键词矩阵 / 媒体库 / 代理池
	a.keywordGroupSvc = keywordgroup.NewService(gdb)
	// 注入 LLM 句柄供「AI 智能拓词」用(建矩阵/刷新时生成自然长尾词缓存);llmSvc 已在上方创建。
	a.keywordGroupSvc.SetGenerator(a.llmSvc, a.log)
	a.keywordTargetSvc = keywordtarget.NewService(gdb)
	a.mediaSvc = media.NewService(gdb)
	a.imageGenSvc = imagegen.NewService(a.providerSvc, log)
	// 节点模式:LLM/图片调用代理到中心(node 本地 provider 池为空,且不允许代理自带 key 绕过中心计费)。
	if a.fedClient != nil && a.fedClient.Enabled() {
		aiProxy := centralAIProxy{fed: a.fedClient}
		a.llmSvc.SetCentral(aiProxy)
		a.imageGenSvc.SetCentral(aiProxy)
	}
	a.proxySvc = proxy.NewService(gdb, cipher)
	a.proxySvc.SetNodeMode(node.IsNode() || cfg.Node.Mode == "node")
	if report, err := a.proxySvc.ReconcileFixedRoutes(context.Background()); err != nil {
		log.Warn("reconcile enterprise fixed proxy routes failed (continuing)", zap.Error(err))
	} else if report.Assigned > 0 || report.Pending > 0 || report.Released > 0 {
		fields := []zap.Field{
			zap.Int("assigned", report.Assigned),
			zap.Int("pending", report.Pending),
			zap.Int64("released", report.Released),
			zap.Strings("warnings", report.Warnings),
		}
		if report.Pending > 0 {
			log.Warn("enterprise fixed proxy routes reconciled with pending assignments", fields...)
		} else {
			log.Info("enterprise fixed proxy routes reconciled", fields...)
		}
	}
	a.automationSvc = automation.NewService(gdb)
	a.automationSvc.SetPlatformPromptAllowed(a.promptSvc.IsCenter(), a.tenantSvc.PlatformPromptsAllowed)
	a.auditSvc = audit.NewService(gdb)

	// browser.Manager:metric(测效果)扫码登录 + 探针执行依赖;平台规则发文已下线。
	// 带 Installer:自动检测 chromium 是否就绪,缺失时按国内外镜像
	// (npmmirror / google)智能下载到 storage/chromium。
	chromiumCacheDir, _ := cfg.StoragePath("chromium")
	a.chromiumInstaller = browser.NewInstaller(browser.InstallOptions{
		CacheDir: chromiumCacheDir,
		Logger:   log,
	})
	a.chromiumDepInstaller = browser.NewDepInstaller()
	a.browser = browser.New(browser.Options{
		Headless:  true,
		Installer: a.chromiumInstaller,
	})
	// 启动期 warm-up:**主动**调一次 Resolve,把"检测系统 chrome / 下载 chromium"
	// 的等待提前到服务启动期,而不是首个用户请求阻塞数分钟。
	//
	// 后台 goroutine 跑——下载失败也不让 server 启动失败(允许"先跑起来,有 chromium
	// 需求时再触发懒下载")。日志能看到下载进度;首次任务时若 Resolve 仍未完成会自然等候。
	go func() {
		bin, err := a.chromiumInstaller.Resolve(context.Background())
		if err != nil {
			log.Warn("chromium 启动期 warm-up 失败,首次任务会再尝试", zap.Error(err))
			return
		}
		log.Info("chromium ready", zap.String("path", bin))
	}()

	// 独立 Python 浏览器服务(geo-pybrowser)子进程管理器。
	// 纯新增:cfg.PyBrowser.Enabled 默认 false → Start 立即返回、不启动任何子进程,
	// 现有 Go 浏览器路径零影响。chromium 路径复用 installer 解析后经 env 透传。
	pyCacheDir, _ := cfg.StoragePath("pybrowser")
	pyOpts := pybrowser.Options{
		Enabled:          cfg.PyBrowser.Enabled,
		BinPath:          cfg.PyBrowser.BinPath,
		CacheDir:         pyCacheDir,
		Host:             cfg.PyBrowser.Host,
		Port:             cfg.PyBrowser.Port,
		Headless:         cfg.PyBrowser.HeadlessOrDefault(),
		Driver:           cfg.PyBrowser.Driver,
		StorageDir:       cfg.Storage.Root,
		DistArchive:      cfg.PyBrowser.DistArchive, // 空则 New() 默认 <exeDir>/dist/pybrowser/...
		DistURL:          cfg.PyBrowser.DistURL,     // 通用兜底(Bearer),优先级最低
		DistToken:        cfg.PyBrowser.DistToken,
		ExternalURL:      cfg.PyBrowser.ExternalURL, // 外部模式(本地联调/sidecar 容器):非空则不 spawn,直连
		ExternalToken:    cfg.PyBrowser.ExternalToken,
		ChromiumResolver: a.chromiumInstaller.Resolve,
		Logger:           log,
	}
	// 节点:中心 pybrowser 分发端点用 X-Node-License 头鉴权(非 Bearer),故经 fedClient 注入回调拉取,
	// 优先于通用 DistURL。闭包解耦 —— supervisor 不 import node 包。
	if a.fedClient != nil && a.fedClient.Enabled() {
		fed := a.fedClient
		pyOpts.Fetch = fed.DownloadPyBrowser
		pyOpts.FetchSha256 = fed.PyBrowserSHA256
	}
	a.pybrowserSup = pybrowser.New(pyOpts)
	go func() {
		if err := a.pybrowserSup.Start(context.Background()); err != nil {
			log.Warn("pybrowser supervisor 启动异常", zap.Error(err))
		}
	}()
	// 浏览器引擎路由(纯新增):client 直连子进程,resolver 按 flag×租户×平台 + 熔断选 go/python。
	// 默认全 go;子进程未启用/不健康时 resolver 恒回落 go,对现有路径零影响。
	a.pyClient = pybrowser.NewClient(a.pybrowserSup)
	a.browserEngineResolver = browserengine.NewResolver(a.settingsSvc, a.pyClient)
	// 知识库导入(需求5):网页渲染抓取 + PDF 扫描件 OCR 兜底,经 pybrowser。
	a.knowledgeSvc.SetDocFetcher(a.pyClient)
	if err := a.settingsSvc.RegisterDefaults(browserengine.Settings()); err != nil {
		log.Warn("register browser_engine settings failed (continuing)", zap.Error(err))
	}
	// 平台账号服务:metric 扫码登录把 cookies 写在 platform_accounts(GetWithCookies)。
	// 平台规则发文(体系A)已下线,故不再构造 publish.Service / 发布快照 / 账号活性巡检。
	a.platformAccountSvc = platformaccount.NewService(gdb, cipher)
	a.desktopLoginSvc = desktoplogin.NewService(gdb, cipher)
	a.desktopLoginSvc.SetAccessSigner(signer)
	if err := a.settingsSvc.RegisterDefaults(desktoplogin.Settings()); err != nil {
		log.Warn("register desktop_login settings failed (continuing)", zap.Error(err))
	}
	uploadsDir, err := cfg.StoragePath(cfg.Storage.UploadsDir)
	if err != nil {
		_ = db.Close(gdb)
		_ = rdb.Close()
		return nil, fmt.Errorf("uploads dir: %w", err)
	}
	a.uploadsDir = uploadsDir

	// 生图任务域服务:portal 用户手动 AI 生图 / SSE 单篇生成自动配封面 / automation
	// 模板执行器自动配封面,全部通过 imagejob 入口走"任务表 + 后台 worker"模型,
	// 前端立即拿到 job_id 即可离开页面,不再 HTTP 长连接等 10 分钟。
	{
		jobRepo := imagejob.NewRepository(gdb)
		a.imageJobSvc = imagejob.NewService(
			jobRepo, a.imageGenSvc, a.llmSvc, a.mediaSvc, a.tenantSvc, a.knowledgeSvc, a.articleSvc,
			a.pricingSvc, a.uploadsDir, "/uploads", cfg.Site.URL, log,
		)
		a.imageJobSvc.SetTenantQueue(tenantqueue.New(rdb, "image-job"))
		a.imageJobSvc.SetEmbedder(a.embeddingSvc) // 图库语义选图(R8)
		// 启动期把上次进程崩溃留下的 pending/running 僵尸任务标 failed,前端会看到
		// "服务已重启,生图任务被中断,请重新发起"并自行决定是否重发。
		if err := a.imageJobSvc.RestartZombies(context.Background()); err != nil {
			log.Warn("imagejob restart zombies failed at startup", zap.Error(err))
		}
		// 批量生成 worker 在此前(~230 行)已初始化,但 imageJobSvc 必须等
		// uploadsDir 解析后才能 NewService。此处补注入,让批量任务的
		// AutoCover/AutoInline 也能像单篇生成一样异步触发配图。
		if a.worker != nil {
			a.worker.SetImageJobs(a.imageJobSvc)
		}
	}

	// 媒体广场(对接外部代理 API)。
	// publicBase 拼自 cfg.Site.URL,因为外部代理需要可访问的 https URL 抓取稿件预览。
	// 若 cfg.Site.URL 为空(本地开发未配置),凭 PreviewURL 会报错,审核动作时显式提示运维补配置。
	{
		credsSvc := meiti.NewCredentialsService(gdb, cipher)
		resRepo := meiti.NewResourceRepository(gdb)
		syncSvc := meiti.NewSyncService(gdb, resRepo, log)
		publicBase := strings.TrimRight(strings.TrimSpace(cfg.Site.URL), "/") + "/uploads"
		preview := meiti.NewLocalArticlePreview(a.articleSvc, a.uploadsDir, publicBase, log)
		a.mediaSquareSvc = meiti.NewService(
			gdb, credsSvc, resRepo, syncSvc,
			a.articleSvc, preview, a.pricingSvc, log,
		)
	}
	// 认证守卫下沉为服务层不变量:媒体广场投放是对外发布+扣费动作。Place 是唯一下单入口,
	// 这一道挡住所有未认证企业——既覆盖 HTTP 路由(与 CertVerifiedGate 双保险),也覆盖后台
	// 自动任务(scheduler→automationexec→Place)这条不经中间件的旁路。
	if a.mediaSquareSvc != nil {
		a.mediaSquareSvc.SetCertGuard(a.tenantSvc.EnsureCertVerified)
	}
	// 节点模式:媒体广场资源/底价实时拉中心、下单/状态经中心履约(node 不对接供应商;加价仍本地)。
	if a.fedClient != nil && a.fedClient.Enabled() && a.mediaSquareSvc != nil {
		a.mediaSquareSvc.SetCentral(centralAIProxy{fed: a.fedClient})
	}
	// 节点模式:周期拉取中心攒下的供应商回调事件并应用到本地订单(命名空间订单的回调只打中心,
	// 经此回流节点 → near-real-time;节点懒轮询 getOrderStatus 仍作最终兜底)。
	if a.fedClient != nil && a.fedClient.Enabled() && a.mediaSquareSvc != nil && a.mediaSquareSvc.IsNode() {
		fed, media := a.fedClient, a.mediaSquareSvc
		pullOnce := func() {
			// 逐轮 recover:单条事件的 panic 不得终结整个回流 goroutine(对齐仓库长循环防御约定)。
			defer func() {
				if r := recover(); r != nil {
					log.Error("node 媒体回调处理 panic,已恢复", zap.Any("recover", r))
				}
			}()
			evs, perr := fed.PullMediaCallbacks()
			if perr != nil {
				log.Debug("node 媒体回调拉取失败(将重试,懒轮询兜底)", zap.Error(perr))
				return
			}
			applied := make([]int64, 0, len(evs))
			for _, e := range evs {
				aerr := media.ApplyCallback(e.ProviderID, e.Event, e.LocalOrderID, e.StatusCode, e.Detail)
				// 暂时性失败 → 不 ack,下轮重试;本地确无该订单(ErrRecordNotFound)→ drop+ack,避免无限重试。
				if aerr != nil && !errors.Is(aerr, gorm.ErrRecordNotFound) {
					log.Warn("node 应用中心转发回调失败(下轮重试)",
						zap.Int64("order_id", e.LocalOrderID), zap.Error(aerr))
					continue
				}
				applied = append(applied, e.ID)
			}
			if len(applied) > 0 {
				if aerr := fed.AckMediaCallbacks(applied); aerr != nil {
					// 下轮会重复应用:status 三类经 applyExternalStatus 幂等;rewrite 两类可能重复一条留言(见 meiti.ApplyCallback)。
					log.Warn("node 回执已应用回调失败(下轮会重复应用)", zap.Error(aerr))
				}
			}
		}
		go func() {
			t := time.NewTicker(15 * time.Second)
			defer t.Stop()
			for {
				pullOnce()
				<-t.C
			}
		}()
	}

	// 自动任务执行器 + 调度器
	//   - AutoCover=1 → 提交异步生图任务,worker 跑完回写 article.cover_url
	//   - 模板 MediaSquare 已启用 → 文章 approved 后创建媒体广场 pending 投放,
	//     再由超管在 admin 「媒体广场审核」里逐条放行
	a.autoExecSvc = automationexec.NewService(
		a.automationSvc, a.keywordGroupSvc,
		a.genSvc, a.articleSvc, a.imageJobSvc,
		a.mediaSquareSvc, a.pricingSvc, a.llmSvc,
		log,
	)
	a.autoExecSvc.SetTenants(a.tenantSvc)      // 「标题带品牌词」取企业品牌名(R7)
	a.autoExecSvc.SetSensitive(a.sensitiveSvc) // 自动任务挂敏感话术模板:每次运行展开禁用词注入生成(迁移0154/0156)
	a.schedulerSvc = scheduler.NewService(a.automationSvc, a.autoExecSvc, a.proxySvc, log)

	// 批量生成「自动发布」对账器:每篇文章正文 + 配图都完成后,自动投放媒体广场(每篇独立触发)。
	// 依赖 mediaSquareSvc(投放下单,内含 certGuard 拦未认证)+ tenantSvc(读 article_review_required 决定免审)。
	// 注入生成 worker:批量 auto_publish=1 时,worker 写文章 + 提配图后写一条 pending 出箱意图。
	a.batchPublishSvc = batchpublish.NewService(gdb, a.mediaSquareSvc, a.tenantSvc, log)
	if a.worker != nil {
		a.worker.SetPublishIntents(a.batchPublishSvc)
	}

	// 媒体广场夜间全量同步:凌晨 03:30 自动从上游全量拉取(避开营业时段),倒序采集 + 失败页二次重试,
	// 避免资源丢失。企业端手动同步已下线,平台同步仅靠此 cron + 超管端「立即全量同步」。
	if a.mediaSquareSvc != nil {
		a.schedulerSvc.RegisterCron("media-square-full-sync", meiti.AutoFullSyncCron, func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
			defer cancel()
			if err := a.mediaSquareSvc.SyncAllEnabled(ctx, 0); err != nil {
				log.Warn("nightly media-square full sync failed", zap.Error(err))
			}
		})
		// 节点回调 outbox 兜底清理:删 30 天前的转发事件(离线/吊销 license 永不 pull 的未投递孤儿行也一并回收;
		// 节点懒轮询 getOrderStatus 仍是订单状态最终兜底,故过期事件可直接删)。
		a.schedulerSvc.RegisterCron("media-square-outbox-purge", "30 4 * * *", func() {
			if n, err := a.mediaSquareSvc.PurgeStaleNodeCallbacks(30 * 24 * time.Hour); err != nil {
				log.Warn("media-square outbox 清理失败", zap.Error(err))
			} else if n > 0 {
				log.Info("media-square outbox 已清理过期转发事件", zap.Int64("deleted", n))
			}
		})
	}

	// 企业服务期提醒只在中心启用，避免独立节点向公司群发送客户信息。
	if !node.IsNode() && cfg.Node.Mode == "central" {
		expiry.Register(a.schedulerSvc.RegisterCron, gdb, log, os.Getenv("GEO_ENTERPRISE_EXPIRY_WECOM_WEBHOOK"))
	}

	// 充值订单 sweeper:每分钟兜底「回调丢失」(主动向通道查单,成功则走与回调同一幂等出口入账)+ 收口过期订单。
	// 中心专属:节点无本地支付通道(充值回中心收款),节点上查不到已配通道故自然 no-op,仍按 isNode gate 省去空跑。
	if !(node.IsNode() || cfg.Node.Mode == "node") && a.paymentSvc != nil {
		a.schedulerSvc.RegisterCron("recharge-order-sweep", "* * * * *", func() {
			a.paymentSvc.SweepPendingOrders()
		})
	}

	// 测效果 metric domain:rules service + 启动期 seed 八个平台内置规则
	//
	// 失败的影响:portal 选不到平台 / 扫码 modal 是空 / 平台规则页空表。
	// **不能静默 swallow**——改 ERROR 级别让运维一眼看到;同时超管端有
	// "重置默认规则"按钮兜底(POST /admin/metric/rules/reset-defaults)。
	a.metricRuleSvc = metricrule.NewService(gdb)
	if err := a.metricRuleSvc.SeedDefaults(context.Background()); err != nil {
		log.Error("seed metric rules failed; super-admin can hit /admin/metric/rules/reset-defaults to retry",
			zap.Error(err))
	} else {
		log.Info("metric rules seeded", zap.Int("platforms", len(metricrule.BuiltinRules())))
	}
	a.metricRepo = metric.NewRepository(gdb)
	a.metricTemplateSvc = metrictemplate.NewService(gdb)
	a.metricProberFac = metricprober.NewFactory(a.metricRuleSvc)
	a.metricAnalyzer = metric.NewAnalyzer(a.metricRepo, a.llmSvc, a.knowledgeSvc, a.tenantSvc, log)
	// 截图根目录:storage/metric-screenshots 绝对路径,scheduler 写文件 + service 读文件都用它
	metricShotRoot, err := cfg.StoragePath("metric-screenshots")
	if err != nil {
		_ = db.Close(gdb)
		_ = rdb.Close()
		return nil, fmt.Errorf("metric screenshots dir: %w", err)
	}
	a.metricShotRoot = metricShotRoot // 迁移导出/导入 storage 文件用
	a.metricSvc = metric.NewService(
		a.metricRepo, a.metricProberFac, a.metricRuleSvc, a.metricTemplateSvc,
		a.platformAccountSvc, a.proxySvc, a.settingsSvc, a.tenantSvc,
		a.convGoalSvc, a.knowledgeSvc, a.llmSvc, a.browser,
		a.keywordGroupSvc, a.articleSvc, log,
	)
	// Desktop validation may outlive the request that observed tenant-owned
	// account mode. Re-check under the organizations row lock in the exact
	// credential/delete transaction so switching to the platform pool wins the
	// race across processes.
	a.desktopLoginSvc.SetAccountWriteGuard(func(tx *gorm.DB, tenantID int64, kind string) error {
		if kind != desktoplogin.KindMetric {
			return nil
		}
		if err := a.metricSvc.LockMetricAccountWritable(tx, tenantID); err != nil {
			if errors.Is(err, metric.ErrPlatformAccountManaged) {
				return desktoplogin.ErrAccountManaged
			}
			return err
		}
		return nil
	})
	a.metricSvc.SetScreenshotRoot(metricShotRoot)
	// 注入上传根目录 + web 前缀(与 LogoUploadHandler 的 PublicBase 一致),让 PDF 导出能把 logo 的
	// web 路径(/uploads/branding/x.png)映射回磁盘真实文件,代理/平台上传的 logo 才能进 PDF。
	a.metricSvc.SetUploadsDir(a.uploadsDir, "/uploads")
	// PDF 报告导出 + AI 总报告生成走 Redis 固定窗口限流,防刷下载/刷 LLM。
	// Redis 故障时 limiter 内部回退到 allow,不阻塞业务。
	a.metricSvc.SetExportLimiter(metric.NewExportLimiter(rdb))
	// 测评按任务扣算力 + 分账(node 模式自动回中心计量)。
	a.metricSvc.SetPricing(a.pricingSvc)
	// 注入浏览器引擎路由(交互式登录选 go/python;默认 go,不健康回落)。与 scheduler 的 Ask 选路平行。
	a.metricSvc.SetEngineRouting(a.pyClient, a.browserEngineResolver)
	a.metricScheduler = metric.NewScheduler(
		a.metricRepo, a.metricProberFac, a.browser,
		a.platformAccountSvc, a.proxySvc, a.settingsSvc, a.tenantSvc,
		a.metricAnalyzer, metricShotRoot, log,
	)
	// 反向注入 svc,让 scheduler.templateLoop 能调 service.PollDueTemplates
	a.metricScheduler.SetService(a.metricSvc)
	// 注入浏览器引擎路由(测评 Ask 选 go/python;默认 go)。
	a.metricScheduler.SetEngineRouting(a.pyClient, a.browserEngineResolver)
	// Python 托管子进程可走本机回环；sidecar/容器模式必须显式配置一个执行器可达的
	// geo-server 基址，避免把 127.0.0.1 误指向 pybrowser 容器自身。
	pyCallbackBase := strings.TrimRight(strings.TrimSpace(a.cfg.PyBrowser.CallbackBaseURL), "/")
	if pyCallbackBase == "" {
		pyCallbackBase = "http://127.0.0.1" + portOf(a.cfg.Server.Addr)
	}
	// 注入验证码「视觉识别」端点；Python 遇「按描述多选」九宫格同步调此拿匹配格子。
	// 与 selfmedia 的 captchaSolveURL 共用同一个执行器可达基址。
	a.metricScheduler.SetCaptchaVisionURL(pyCallbackBase + "/internal/captcha/vision-solve")
	a.metricScheduler.SetCaptchaSolveURL(pyCallbackBase + "/internal/captcha/vendor-solve")
	a.metricScheduler.SetCaptchaAutoAvailable(func() bool {
		return a.llmSvc.HasCentral() || a.providerSvc.HasCaptchaLLM() ||
			(a.settingsSvc.Bool(systemsettings.CatCaptcha, systemsettings.KeyCaptchaEnabled) &&
				a.settingsSvc.String(systemsettings.CatCaptcha, systemsettings.KeyCaptchaToken) != "")
	})
	// 注册 metric 调度参数到 system_settings(默认值)
	if err := a.settingsSvc.RegisterDefaults(metric.MetricSettings()); err != nil {
		log.Warn("register metric settings failed (continuing)", zap.Error(err))
	}
	// 每个工作日北京时间 10:00 对运营 AI 账号各问一次；通知重试只重发 webhook。
	a.schedulerSvc.RegisterCron("metric-operator-account-probe", metric.OperatorAccountProbeCron, func() {
		if err := a.metricScheduler.RunOperatorAccountProbeSweep(context.Background()); err != nil {
			log.Warn("metric operator account probe sweep failed", zap.Error(err))
		}
	})
	a.schedulerSvc.RegisterCron("metric-operator-account-probe-recovery", "*/5 * * * *", func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		if err := a.metricScheduler.RecoverOperatorAccountProbes(ctx); err != nil {
			log.Warn("metric operator account probe recovery failed", zap.Error(err))
		}
	})

	// 自媒体发文(铺矩阵·自媒体账号管理):企业自助登录各平台 → 选文发布到自有账号(免审,留记录)。
	// 复用 platform_accounts/publish_records;浏览器经 browser.NewProvider 适配成 platform.BrowserProvider;
	// 发布器(9 个 platform.Publisher 子包)经 selfmedia 包空导入触发 init() 注册。
	a.selfmediaSvc = selfmedia.NewService(
		gdb,
		browser.NewProvider(a.browser),
		a.platformAccountSvc,
		a.articleSvc,
		a.tenantSvc,
		a.settingsSvc,
		a.proxySvc, // 企业固定代理出口(与 metric 共用代理池与绑定表)
		a.uploadsDir, "/uploads",
		log,
	)
	// B站专栏发布会弹「字符图片验证码」(gaia),注入本地 OCR 识别器自动过码(失败回落人工)。
	// 识别器懒构造:复用内置 embedding 的 onnxruntime 共享库(同一进程同一份 runtime),
	// 首次过码时若 runtime 尚未下载完成则报错让该次回落人工,下次重试自然就绪。CGO=0 编译时
	// captchaocr 是 stub(返回 ErrNotCompiled),Recognize 报错 → 同样优雅回落人工,不影响发布。
	a.selfmediaSvc.SetCaptcha(newLazyCaptcha(a.embedderInstaller, log))
	// 注入浏览器引擎路由(自媒体发文选 go/python;默认 go)。
	a.selfmediaSvc.SetEngineRouting(a.pyClient, a.browserEngineResolver)
	// unknown 记录只允许经独立的只读管理页契约核验；该适配器没有发布、
	// 编辑或重试方法。Python 端尚未验收的平台会返回 unsupported 并保持 unknown。
	a.selfmediaSvc.SetUnknownReadOnlyVerifier(
		selfmedia.NewPyBrowserUnknownReadOnlyVerifier(a.pyClient),
	)
	// 注入 engine=python 发文进度/验证码识别回调基址。
	a.selfmediaSvc.SetCallbackBase(pyCallbackBase)
	if err := a.settingsSvc.RegisterDefaults(selfmedia.Settings()); err != nil {
		log.Warn("register selfmedia settings failed (continuing)", zap.Error(err))
	}
	// 自媒体账号每天北京时间 02:00 只读验证登录态。scheduler 已固定北京时区，
	// 巡检内部按 ID 分页并限制浏览器并发，不触发真实发文。
	a.schedulerSvc.RegisterCron("selfmedia-nightly-health", "0 2 * * *", func() {
		if err := a.selfmediaSvc.NightlyHealthSweep(context.Background()); err != nil {
			log.Warn("nightly selfmedia account check failed", zap.Error(err))
		}
	})
	// 自媒体通道注入自动发布链路(批量生成出箱 + 自动任务模板):二者构造早于 selfmediaSvc,故用 setter。
	if a.batchPublishSvc != nil {
		a.batchPublishSvc.SetSelfmedia(a.selfmediaSvc)
	}
	// 微信公众号(运营学堂)主动推送:各业务域在终态收敛点经 WechatNotifier 钩子推送给"绑定到本企业的
	// 运营关注者"(在其上级代理/中心号上)。wechatMpSvc 需公网基址拼跳转链接;全部用 setter 注入(避免域间循环依赖)。
	if a.wechatMpSvc != nil {
		a.wechatMpSvc.SetSiteURL(a.cfg.Site.URL)
		if a.metricScheduler != nil {
			a.metricScheduler.SetWechatNotifier(a.wechatMpSvc) // AI 测评报告/评分告警
		}
		if a.batchPublishSvc != nil {
			a.batchPublishSvc.SetWechatNotifier(a.wechatMpSvc) // 批量发布完成
		}
		if a.genSvc != nil {
			a.genSvc.SetWechatNotifier(a.wechatMpSvc) // 文章生成成功(单篇)
		}
		if a.autoExecSvc != nil {
			a.autoExecSvc.SetWechatNotifier(a.wechatMpSvc) // 自动任务执行完成
		}
		if a.announcementSvc != nil {
			a.announcementSvc.SetWechatNotifier(a.wechatMpSvc) // 运营学堂上新
		}
		if a.mediaSquareSvc != nil {
			a.mediaSquareSvc.SetWechatNotifier(a.wechatMpSvc) // 媒体广场订单状态(已发布/已退稿)
		}
		if a.selfmediaSvc != nil {
			a.selfmediaSvc.SetWechatNotifier(a.wechatMpSvc) // 自媒体单平台发布成功
		}
	}
	if a.autoExecSvc != nil {
		a.autoExecSvc.SetSelfmedia(a.selfmediaSvc)
	}

	// 自定义站点发布(迁移0169):客户自有网站 HTTP 直发通道(wordpress/webhook)。
	// 凭据 AAD=custom-site 加密;siteBase=cfg.Site.URL 供 link 模式图片绝对化(可空,见 NewService 注释)。
	a.customsiteSvc = customsite.NewService(gdb, cipher, a.tenantSvc, a.articleSvc, a.uploadsDir, cfg.Site.URL, log)
	a.customsiteSvc.ConfigureCluster(a.llmSvc, cfg.Server.OutboundDevAllowedHosts)
	if err := a.customsiteSvc.LoadPlatform(configPath); err != nil {
		log.Error("站群平台配置无效，已暂停站群接入", zap.Error(err))
	}
	if a.batchPublishSvc != nil {
		a.batchPublishSvc.SetCustomsite(a.customsiteSvc)
	}
	if a.autoExecSvc != nil {
		a.autoExecSvc.SetCustomsite(a.customsiteSvc)
	}

	return a, nil
}

// Run 阻塞跑 HTTP 服务。
func (a *App) Run() error {
	gin.SetMode(modeOf(a.cfg.Server.Mode))
	r := gin.New()
	r.Use(middleware.Recovery(a.log))
	r.Use(middleware.RequestLog(a.log))
	r.Use(middleware.CORS(a.cfg.CORS))

	a.registerRoutes(r)
	if a.videoBridgeEnabled() {
		bridgeCtx, cancel := context.WithCancel(context.Background())
		a.videoBridgeStop = cancel
		a.videoBridgeWG.Add(2)
		go func() {
			defer a.videoBridgeWG.Done()
			a.syncVideoAccounts(bridgeCtx)
			ticker := time.NewTicker(10 * time.Minute)
			defer ticker.Stop()
			for {
				select {
				case <-bridgeCtx.Done():
					return
				case <-ticker.C:
					a.syncVideoAccounts(bridgeCtx)
				}
			}
		}()
		go func() {
			defer a.videoBridgeWG.Done()
			a.drainVideoAccountEvents(bridgeCtx)
			ticker := time.NewTicker(30 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-bridgeCtx.Done():
					return
				case <-ticker.C:
					a.drainVideoAccountEvents(bridgeCtx)
				}
			}
		}()
	}

	// 候选凭据是高敏感短期数据：周期性清理过期会话，并收敛进程崩溃后遗留的
	// validating 状态。3 分钟宽限大于单次 90 秒验活上限，避免多实例互相抢占。
	if a.desktopLoginSvc != nil {
		cleanupCtx, cleanupCancel := context.WithCancel(context.Background())
		a.desktopCleanupStop = cleanupCancel
		a.desktopCleanupWG.Add(1)
		go func() {
			defer a.desktopCleanupWG.Done()
			cleanup := func() {
				if _, err := a.desktopLoginSvc.CleanupAbandoned(cleanupCtx, 3*time.Minute); err != nil && cleanupCtx.Err() == nil {
					a.log.Warn("desktop login cleanup failed", zap.Error(err))
				}
			}
			cleanup()
			ticker := time.NewTicker(time.Minute)
			defer ticker.Stop()
			for {
				select {
				case <-cleanupCtx.Done():
					return
				case <-ticker.C:
					cleanup()
				}
			}
		}()
	}

	// 启动批量生成 worker(消费 Redis 队列)
	if a.worker != nil {
		a.worker.Start()
	}
	if a.stationGroupPublishWorker != nil {
		a.stationGroupPublishWorker.Start()
	}
	// 启动批量自动发布对账 loop(等配图齐后投放媒体广场)
	if a.batchPublishSvc != nil {
		a.batchPublishSvc.Start()
	}
	// 启动自媒体发文对账 loop(消费 pending 发布记录,两层限流跑浏览器发文)
	if a.selfmediaSvc != nil {
		a.selfmediaSvc.Start()
	}
	// 启动媒体广场后台对账 loop(兜底"外投不确定/扣费后崩溃孤儿单/回调丢失"等长期卡单,主动查上游收敛)
	if a.mediaSquareSvc != nil {
		a.mediaSquareSvc.Start()
	}
	// 启动自定义站点发布 loop(认领 pending 记录 HTTP 直发客户自有网站,退避重试)
	if a.customsiteSvc != nil {
		a.customsiteSvc.Start()
	}
	// 启动自动任务调度器
	if a.schedulerSvc != nil {
		a.schedulerSvc.Start()
	}
	// 启动自动任务「渠道发布意图」worker(认领+退避重试;顺带收尸僵尸运行记录,迁移0178)
	if a.autoExecSvc != nil {
		a.autoExecSvc.Start()
	}
	// 启动节点退款 outbox 重试 loop(仅节点模式生效;中心模式内部 no-op,迁移0178)
	if a.pricingSvc != nil {
		a.pricingSvc.StartRefundOutbox()
	}
	// 启动测效果调度器
	if a.metricScheduler != nil {
		a.metricScheduler.Start()
	}
	// 启动客户自有域名 server_name 清单对账(stock nginx 方案;未启用时 nginxReconciler 为 nil)
	if a.nginxReconciler != nil {
		a.nginxReconciler.Start()
	}

	a.srv = &http.Server{
		Addr:         a.cfg.Server.Addr,
		Handler:      r,
		ReadTimeout:  a.cfg.Server.ReadTimeout,
		WriteTimeout: a.cfg.Server.WriteTimeout,
	}

	// 自定义域名 autocert 自动 TLS:
	//   cfg.Site.AutocertEnabled = true 时,在主 server.Addr 之外额外起 80/443 双端口监听
	//   - :80 由 manager.HTTPHandler 接管 ACME HTTP-01 challenge + 兜底跳 https
	//   - :443 用 manager.TLSConfig + 同一份 gin handler
	//   主 a.srv.Addr(默认 :8200)继续监听,留给反代/本地开发
	if a.cfg.Site.AutocertEnabled {
		cacheDir := a.cfg.Site.AutocertCacheDir
		if cacheDir == "" {
			cacheDir, _ = a.cfg.StoragePath("certs")
		}
		mgr, err := sitetls.NewManager(sitetls.Config{
			Sites:    a.siteSvc,
			Extra:    a.brandingSvc, // 代理套牌自有域名也放行签证书
			CacheDir: cacheDir,
			Email:    a.cfg.Site.AutocertEmail,
		})
		if err != nil {
			a.log.Error("autocert init failed, fallback to plain HTTP", zap.Error(err))
		} else {
			// 80 端口 ACME challenge + 跳 https
			a.tlsHTTP = &http.Server{Addr: ":80", Handler: mgr.HTTPHandler(nil)}
			go func() {
				if err := a.tlsHTTP.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
					a.log.Warn("autocert :80 http server error", zap.Error(err))
				}
			}()
			// 443 TLS 主服务
			a.tlsSrv = &http.Server{
				Addr:         ":443",
				Handler:      r,
				TLSConfig:    mgr.TLSConfig(),
				ReadTimeout:  a.cfg.Server.ReadTimeout,
				WriteTimeout: a.cfg.Server.WriteTimeout,
			}
			go func() {
				// 空 cert/key 让 TLSConfig 走 autocert
				if err := a.tlsSrv.ListenAndServeTLS("", ""); err != nil && !errors.Is(err, http.ErrServerClosed) {
					a.log.Warn("autocert :443 https server error", zap.Error(err))
				}
			}()
			a.log.Info("autocert enabled", zap.String("cache_dir", cacheDir))
		}
	}

	err := a.srv.ListenAndServe()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// Shutdown 优雅停止。超时由调用方通过 ctx 控制。
//
// 顺序:停 HTTP → 停 worker(等 in-flight job 完成,有 ctx 超时兜底) → 关 redis/db。
func (a *App) Shutdown(ctx context.Context) error {
	var firstErr error
	// 小工具:首次出错保存,后续 err 只记不覆盖 — 避免 nilness 把"firstErr == nil"
	// 当作 tautological(因为第一次 check 时一定为 nil)
	keep := func(err error) {
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if a.tlsSrv != nil {
		keep(a.tlsSrv.Shutdown(ctx))
	}
	if a.tlsHTTP != nil {
		keep(a.tlsHTTP.Shutdown(ctx))
	}
	if a.srv != nil {
		keep(a.srv.Shutdown(ctx))
	}
	if a.desktopCleanupStop != nil {
		a.desktopCleanupStop()
		a.desktopCleanupWG.Wait()
	}
	if a.videoBridgeStop != nil {
		a.videoBridgeStop()
		a.videoBridgeWG.Wait()
	}
	if a.schedulerSvc != nil {
		a.schedulerSvc.Stop()
	}
	if a.autoExecSvc != nil {
		a.autoExecSvc.Stop()
	}
	if a.pricingSvc != nil {
		a.pricingSvc.StopRefundOutbox()
	}
	if a.metricScheduler != nil {
		a.metricScheduler.Stop(ctx)
	}
	if a.nginxReconciler != nil {
		a.nginxReconciler.Stop()
	}
	// 通知 metric 后台 worker(扫码会话等)优雅退出,避免它们等到自然超时(5min)
	if a.metricSvc != nil {
		a.metricSvc.Shutdown()
	}
	// 通知自媒体发文对账 loop + 登录 worker 优雅退出
	if a.selfmediaSvc != nil {
		a.selfmediaSvc.Shutdown()
	}
	// 通知媒体广场后台对账 loop 优雅退出
	if a.mediaSquareSvc != nil {
		a.mediaSquareSvc.Shutdown()
	}
	// 通知自定义站点发布 loop 优雅退出
	if a.customsiteSvc != nil {
		a.customsiteSvc.Shutdown()
	}
	// 取消 imagejob rootCtx,在跑的生图 worker 收到 ctx.Done 提前退出
	// (不会丢任务进度,失败的会在下次启动 RestartZombies 时统一标 failed)
	if a.imageJobSvc != nil {
		a.imageJobSvc.Shutdown()
	}
	if a.stationGroupPublishWorker != nil {
		keep(a.stationGroupPublishWorker.Stop(ctx))
	}
	if a.worker != nil {
		a.worker.Stop(ctx)
	}
	// 停止批量自动发布对账 loop(pending 出箱不丢,下次启动继续对账)
	if a.batchPublishSvc != nil {
		a.batchPublishSvc.Shutdown()
	}
	// 优雅停 Python 浏览器子进程(SIGTERM 留 30s 优雅窗口 + 超时 SIGKILL),先于关 Go 浏览器。
	if a.pybrowserSup != nil {
		_ = a.pybrowserSup.Stop(ctx)
	}
	if a.browser != nil {
		_ = a.browser.Close()
	}
	if a.rdb != nil {
		_ = a.rdb.Close()
	}
	if a.db != nil {
		_ = db.Close(a.db)
	}
	return firstErr
}

// registerRoutes 把所有路由挂到 engine 上。
func (a *App) registerRoutes(r *gin.Engine) {
	// 健康检查 / 版本
	r.GET("/api/v1/health", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	})
	r.GET("/api/v1/version", func(c *gin.Context) {
		c.JSON(http.StatusOK, version.Current())
	})

	// 自定义域名 → site 反查中间件。挂在所有路由之前,Host 命中已发布的 custom_domain 时,
	// 把 URL.Path 改写成 /s/{slug}{原 path},然后继续走 SSR 流程。
	// 平台主域 + storefront_cname_target 都视为"自家域",不走 site 反查。
	primaryHosts := middleware.ParseHostsFromURL(a.cfg.Site.URL)
	var brandingCNAMETarget string
	if a.settingsSvc != nil {
		if ct := strings.TrimSpace(a.settingsSvc.String(systemsettings.CatGeneral, systemsettings.KeyStorefrontCNAMETarget)); ct != "" {
			primaryHosts = append(primaryHosts, ct)
			brandingCNAMETarget = ct
		}
	}
	r.Use(middleware.SiteHost(r, middleware.SiteHostConfig{
		Sites:        a.siteSvc,
		PrimaryHosts: primaryHosts,
	}))

	// 形态判定:独立部署节点(编译期 node 模式或 config 显式 node)。提前到此处计算,
	// 供公开登录路由 / SPA 挂载 / 各路由组一并按形态裁剪(节点不提供中心代理控制台 /agent)。
	isNode := node.IsNode() || a.cfg.Node.Mode == "node"
	if !isNode {
		a.registerVideoBridgeRoutes(r)
	}

	// 「AI 数据看板·真假参半」授权门禁(逐代理,中心超管控制):
	//   - 中心:查归属代理的 dashboard_fabrication_allowed(超管直客恒允许)
	//   - node:用启动/周期从中心 fed.Account 拉到的缓存位(连不上中心 fail-closed 纯真)
	// 公开看板装配 / 设置接口 / GetDashboard 三处复用,装配时为权威门禁。
	dashFab := handlers.DashboardFabGate{
		Tenants:     a.tenantSvc,
		NodeMode:    isNode,
		NodeAllowed: func() bool { return a.nodeFabricationAllowed.Load() },
	}

	// 公开路由(登录 + 登出)
	// 登出放公开:即使 cookie 已过期/无效,用户也应能调登出来清 cookie。
	authH := &handlers.AuthHandler{
		ProxySvc:  a.proxySvc,
		Svc:       a.authSvc,
		Tenants:   a.tenantSvc,
		Branding:  a.brandingSvc, // portal 登录按访问 host 判定入口归属代理,做归属隔离
		Settings:  a.settingsSvc, // 读"入口隔离"开关(默认关闭,安全灰度)
		WechatMp:  a.wechatMpSvc, // PortalMe 判定「运营学堂」是否对本企业开放(上级有 enabled 公众号)
		SiteHTTPS: strings.HasPrefix(strings.ToLower(a.cfg.Site.URL), "https://"),
	}
	pub := r.Group("/api/v1/public")
	// 微信公众号(R12):配置/二维码 + 公开回调。一个 handler 实例多组复用。
	wechatMpH := &handlers.WechatMpHandler{Svc: a.wechatMpSvc, SiteURL: a.cfg.Site.URL}
	// 公开回调(微信服务器):GET 验签 + POST 事件。:bindingID 区分公众号(各自 Token 验签)。
	pub.GET("/wechat/mp/callback/:bindingID", wechatMpH.Callback)
	pub.POST("/wechat/mp/callback/:bindingID", wechatMpH.Callback)
	pub.POST("/admin/login", authH.AdminLogin)
	pub.POST("/portal/login", authH.PortalLogin)
	desktopNonces := middleware.RedisDesktopNonceStore{Client: a.rdb}
	desktopH := &handlers.DesktopLoginHandler{
		Auth: a.authSvc, Desktop: a.desktopLoginSvc, Users: a.userSvc, Tenants: a.tenantSvc,
		Branding: a.brandingSvc, Settings: a.settingsSvc, AccountSvc: a.platformAccountSvc,
		Rules: a.metricRuleSvc, Selfmedia: a.selfmediaSvc, Metric: a.metricSvc,
		Proxy: a.proxySvc, Nonces: desktopNonces, Log: a.log,
	}
	pub.POST("/desktop/auth/login", desktopH.Login)
	pub.POST("/desktop/auth/refresh", desktopH.Refresh)
	pub.POST("/admin/logout", authH.Logout("admin"))
	pub.POST("/portal/logout", authH.Logout("portal"))
	if !isNode {
		// 节点不提供中心代理控制台(/agent),故不开放 agent 登录/登出端点(节点上也不存在 agent 账号)。
		pub.POST("/agent/login", authH.AgentLogin)
		pub.POST("/agent/logout", authH.Logout("agent"))
	}

	signupH := &handlers.SignupHandler{
		DB: a.db, Settings: a.settingsSvc, Credit: a.creditSvc,
		EnqueueAccountSync: a.enqueueVideoAccountTx,
		Pricing:            a.pricingSvc,                                 // node:自助注册走代理自费赠送(预扣池)+ 判定 nodeMode
		NodeAgentID:        func() int64 { return a.nodeAgentID.Load() }, // node:自助注册企业锚定所属代理
		Log:                a.log,
		// 自助注册建企业(commit 成功)后,异步插入默认知识库模板(与超管/代理建企业同一份逻辑)。
		SeedDefaultKnowledge: a.seedDefaultKnowledgeForTenant,
	}
	pub.GET("/signup/status", signupH.SignupStatus)
	pub.POST("/signup", signupH.Signup)

	// 公开:按 host 解析代理套牌品牌(SPA 启动时调,与登录无关)
	brandingPublicH := &handlers.BrandingPublicHandler{Svc: a.brandingSvc, Settings: a.settingsSvc}
	pub.GET("/branding", brandingPublicH.Resolve)

	// 公开:企业AI数据看板(免登录,按 ?code=<token> 取数据 + 出品方品牌)。
	// 超管/代理对企业开启看板后生成分享链接 /ai-report?code=<token>,谁拿到都能看。
	aiDashPublicH := &handlers.AIDashboardPublicHandler{
		Tenants:  a.tenantSvc,
		Metric:   a.metricSvc,
		Branding: a.brandingSvc,
		Settings: a.settingsSvc,
		Fab:      dashFab, // 未授权代理的客户看板一律纯真装配(权威门禁)
	}
	pub.GET("/ai-dashboard", aiDashPublicH.Get)

	// 反代按需 TLS 自动签的"是否允许"校验:只给已登记的自有域名(企业官网+ICP / 代理白标已验证)签证。
	// 供 OpenResty lua-resty-auto-ssl 的 allow_domain 或 Caddy on-demand TLS 的 ask 调用。
	tlsAllowedH := &handlers.TLSAllowedHandler{Sites: a.siteSvc, Branding: a.brandingSvc}
	pub.GET("/tls-allowed", tlsAllowedH.Check)
	// 本机 cron 拉取"待自动签"的自有域名清单(令牌保护;令牌空则关闭)。
	tlsPendingH := &handlers.TLSPendingHandler{Sites: a.siteSvc, Branding: a.brandingSvc, Token: a.cfg.Site.TLSCronToken, TokenFn: a.CurrentTLSToken}
	pub.GET("/tls-pending", tlsPendingH.List)

	// 公开:站点表单提交(无需登录,内部按 slug 反查 site → tenant)
	publicLeadH := &handlers.LeadHandler{Svc: a.leadSvc, Site: a.siteSvc}
	pub.POST("/sites/:slug/lead", publicLeadH.PublicSubmit)

	// 公开:媒体广场事件回调(外部代理 POST 通知本系统资源/订单变更)
	mediaSquareH := &handlers.MediaSquareHandler{
		Svc:      a.mediaSquareSvc,
		SiteURL:  a.cfg.Site.URL,
		Articles: a.articleSvc,  // 列表里附带文章标题,避免前端 N+1
		Tenants:  a.tenantSvc,   // 读「文章发布审核」开关决定投放是否免审
		ImageJob: a.imageJobSvc, // 配图就绪硬门禁(R13)
	}
	// 各事件回调路径独立(上游按 URL 区分回调类型);路径需与 handler.notifyEndpoints() 一致。
	pub.POST("/media-square/notify/resource", mediaSquareH.NotifyResource)
	pub.POST("/media-square/notify/order-progress", mediaSquareH.NotifyOrderProgress)
	pub.POST("/media-square/notify/receipt", mediaSquareH.NotifyReceipt)
	pub.POST("/media-square/notify/refund", mediaSquareH.NotifyRefund)
	pub.POST("/media-square/notify/rewrite", mediaSquareH.NotifyRewrite)
	pub.POST("/media-square/notify/rewrite-result", mediaSquareH.NotifyRewriteResult)
	// 多平台回调:路径平台 + app_key 双重校验；上方旧路径继续映射默认平台。
	pub.POST("/media-square/providers/:provider_id/notify/resource", mediaSquareH.NotifyResource)
	pub.POST("/media-square/providers/:provider_id/notify/event", mediaSquareH.NotifyChaojimeijieEvent)
	pub.POST("/media-square/providers/:provider_id/notify/order", mediaSquareH.NotifyKuaiyiboOrder)
	pub.POST("/media-square/providers/:provider_id/notify/order-progress", mediaSquareH.NotifyOrderProgress)
	pub.POST("/media-square/providers/:provider_id/notify/receipt", mediaSquareH.NotifyReceipt)
	pub.POST("/media-square/providers/:provider_id/notify/refund", mediaSquareH.NotifyRefund)
	pub.POST("/media-square/providers/:provider_id/notify/rewrite", mediaSquareH.NotifyRewrite)
	pub.POST("/media-square/providers/:provider_id/notify/rewrite-result", mediaSquareH.NotifyRewriteResult)

	// 公告(需求1):超管/代理管理 + 客户/代理端弹窗与公告中心。一个 handler 注册到 admin/agent/portal 三组。
	announceH := &handlers.AnnouncementHandler{Svc: a.announcementSvc, Tenants: a.tenantSvc, IsNode: isNode, Fed: a.fedClient}

	// 公开:支付异步回调(第三方 POST/GET 通知)。验签在各通道 Provider 内完成。
	paymentNotifyH := &handlers.PaymentNotifyHandler{Svc: a.paymentSvc, Log: a.log}
	pub.POST("/payment/notify/:channel", paymentNotifyH.Notify)
	pub.GET("/payment/notify/:channel", paymentNotifyH.Notify)

	// 公开:AI 客服(无需登录,严格限流;内部按 slug 反查 site)
	chatH := &handlers.ChatHandler{
		Chat: a.chatSvc, Sites: a.siteSvc, Tenants: a.tenantSvc,
		Knowledge: a.knowledgeSvc, LLM: a.llmSvc, Leads: a.leadSvc,
	}
	pub.POST("/sites/:slug/chat/init", chatH.PublicInit)
	pub.POST("/sites/:slug/chat/send", chatH.PublicSend)
	pub.POST("/sites/:slug/chat/feedback", chatH.PublicFeedback)
	pub.POST("/sites/:slug/chat/lead", chatH.PublicChatLead)

	// 已装态也挂 /api/v1/install/status:前端 SPA 启动会调它判断是否装好,
	// 在已装态返回 installed:true,避免前端 router 拿 404 误报。
	installSvc := install.New(a.cfg, "configs/config.yaml")
	r.GET("/api/v1/install/status", func(c *gin.Context) {
		c.JSON(http.StatusOK, installSvc.Status())
	})

	// web_group node 以高熵 license 自证；该心跳不依赖用户 JWT，拒绝结果不泄露授权是否存在。
	stationGroupLicenseH := &handlers.StationGroupLicenseHandler{Svc: a.nodeSvc, Tenants: a.tenantSvc}
	r.POST("/api/v1/stationgroup/license/verify", stationGroupLicenseH.Verify)

	// 桌面端使用独立短期 token + 设备私钥签名，不复用权限更大的 Portal JWT。
	desktopG := r.Group("/api/v1/desktop", middleware.DesktopAuth(middleware.DesktopAuthConfig{
		Service: a.desktopLoginSvc, Users: a.userSvc, Tenants: a.tenantSvc, Nonces: desktopNonces,
	}))
	desktopG.GET("/platforms", desktopH.Platforms)
	desktopG.GET("/accounts", desktopH.Accounts)
	desktopG.POST("/accounts/:id/check", desktopH.CheckAccount)
	desktopG.POST("/accounts/:id/check-sessions", desktopH.CreateAccountCheckSession)
	desktopG.POST("/accounts/:id/check-sessions/:sessionID/complete", desktopH.CompleteAccountCheckSession)
	desktopG.PUT("/accounts/:id/name", desktopH.RenameAccount)
	desktopG.DELETE("/accounts/:id", desktopH.DeleteAccount)
	desktopG.POST("/accounts/:id/open-sessions", desktopH.OpenAccountSession)
	desktopG.GET("/accounts/:id/dry-run-publish-config", desktopH.DryRunPublishConfig)
	desktopG.POST("/accounts/:id/internal-pre-submit-preflight", desktopH.ToutiaoInternalPreSubmitPreflight)
	desktopG.POST("/login-sessions", desktopH.CreateSession)
	desktopG.POST("/login-sessions/:id/credentials", desktopH.UploadCredentials)
	desktopG.POST("/login-sessions/:id/egress-token", desktopH.IssueEgressToken)
	desktopG.GET("/login-sessions/pending", desktopH.PendingSession)
	desktopG.POST("/login-sessions/:id/confirm-candidate", desktopH.ConfirmCandidate)
	desktopG.GET("/login-sessions/:id", desktopH.SessionStatus)
	desktopG.DELETE("/login-sessions/:id", desktopH.CancelSession)
	desktopG.DELETE("/devices/current", desktopH.RevokeCurrentDevice)
	desktopG.POST("/executor/heartbeat", desktopH.ExecutorHeartbeat)
	desktopG.POST("/metric/claim", desktopH.ClaimMetricQuery)
	desktopG.POST("/metric/queries/:id/renew", desktopH.RenewMetricLease)
	desktopG.POST("/metric/queries/:id/screenshot", desktopH.UploadMetricScreenshot)
	desktopG.POST("/metric/queries/:id/complete", desktopH.CompleteMetricQuery)
	desktopG.POST("/metric/queries/:id/release", desktopH.ReleaseMetricQuery)
	desktopG.POST("/publish-tasks/claim", desktopH.ClaimPublishTask)
	desktopG.POST("/dry-runs", desktopH.PrepareDryRun)
	desktopG.GET("/dry-runs/:id/assets/:assetId", desktopH.DryRunAsset)
	desktopG.POST("/dry-runs/:id/complete", desktopH.CompleteDryRun)
	desktopG.GET("/publish-tasks/:id/assets/:assetId", desktopH.PublishTaskAsset)
	desktopG.POST("/publish-tasks/:id/events", desktopH.PublishTaskEvent)
	desktopG.POST("/publish-tasks/:id/lease/renew", desktopH.RenewPublishTaskLease)
	desktopG.POST("/publish-tasks/:id/final-submit-checkpoint", desktopH.FinalSubmitCheckpoint)
	desktopG.POST("/publish-tasks/:id/complete", desktopH.CompletePublishTask)
	desktopG.POST("/publish-tasks/:id/fail", desktopH.FailPublishTask)
	desktopG.POST("/publish-tasks/:id/release", desktopH.ReleasePublishTask)
	// WebSocket uses a one-time, session/device-scoped ticket issued by the
	// signed endpoint above. It deliberately does not accept the desktop JWT.
	r.GET("/api/v1/desktop/egress/:id/ws", desktopH.EgressTunnel)

	// 独立节点形态:中心专属的 admin 能力(代理管理 / 支付 / 差价分账 / 独立部署 / 操作审计)
	// 在 node 上【根本不注册路由】,做后端硬门禁(纵深防御)。与 admin-web 的 CENTRAL_ONLY_KEYS 同口径——
	// 节点本就看不到这些菜单,这里再从后端兜底:即便节点超管直接打这些 URL 也是 404,而非靠"缺资源"软失败。
	// (isNode 已在函数前部计算)

	// ── /api/v1/admin/* ── 仅 super_admin
	adminG := r.Group("/api/v1/admin", middleware.Auth(middleware.AuthConfig{
		Svc:        a.authSvc,
		CookieName: middleware.CookieAdmin,
		AllowRoles: []jwt.Role{jwt.RoleSuperAdmin},
	}))
	adminG.GET("/me", authH.Me)
	b2bShopSvc := b2bshop.NewService(a.db, a.cipher, a.walletSvc)
	b2bHandler := &handlers.B2BShopHandler{Svc: b2bShopSvc}
	if !isNode {
		authH.B2BShopEnabled = b2bShopSvc.IsPortalVisible
		b2bAdmin := adminG.Group("/b2b-shop", middleware.AdminAudit(a.auditSvc))
		b2bAdmin.GET("/config", b2bHandler.Config)
		b2bAdmin.PUT("/config", b2bHandler.Config)
		b2bAdmin.POST("/channel/test", b2bHandler.ChannelTest)
		b2bAdmin.GET("/channel/records", b2bHandler.ChannelRecords)
		b2bAdmin.POST("/channel/charge-item", b2bHandler.ChargeItem)
		b2bAdmin.GET("/agents", b2bHandler.Agents)
		b2bAdmin.PUT("/agents/:agentId", b2bHandler.UpdateAgent)
		b2bAdmin.GET("/orders", b2bHandler.Orders("admin"))
	}

	// 微信公众号(运营学堂)中心号:配置 + 菜单 + 自动回复 + 推送规则 + 关注者(超管)。
	adminG.GET("/wechat-mp", wechatMpH.AdminGet)
	adminG.PUT("/wechat-mp", wechatMpH.AdminSave)
	adminG.GET("/wechat-mp/followers", wechatMpH.AdminFollowers)
	adminG.GET("/wechat-mp/menu", wechatMpH.AdminGetMenu)
	adminG.PUT("/wechat-mp/menu", wechatMpH.AdminSaveMenu)
	adminG.POST("/wechat-mp/menu/publish", wechatMpH.AdminPublishMenu)
	adminG.POST("/wechat-mp/menu/pull", wechatMpH.AdminPullMenu)
	adminG.DELETE("/wechat-mp/menu", wechatMpH.AdminDeleteMenu)
	adminG.GET("/wechat-mp/auto-replies", wechatMpH.AdminListAutoReplies)
	adminG.PUT("/wechat-mp/auto-replies", wechatMpH.AdminSaveAutoReply)
	adminG.DELETE("/wechat-mp/auto-replies/:id", wechatMpH.AdminDeleteAutoReply)
	adminG.GET("/wechat-mp/push-rules", wechatMpH.AdminListPushRules)
	adminG.PUT("/wechat-mp/push-rules", wechatMpH.AdminSavePushRule)
	adminG.GET("/wechat-mp/templates", wechatMpH.AdminListTemplates)

	// rechargeGate 代理/节点级「名下客户自助充值入口」总闸(迁移 0148):
	//   - 节点形态:本节点级开关 node_recharge_off(true=统一关闭名下客户自助充值);
	//   - 中心形态:解析企业归属代理(parent_agent_id),查该代理 agent_recharge_enabled;
	//     超管直属(parent=0)无代理总闸,沿用企业自身 recharge_enabled。
	// 返回 false=该客户当前不可自助充值。payment.CreateRecharge 下单门禁 + portal 入口显示共用同一闭包,
	// 使代理"统一管控其名下全部客户"对已有/新客户即时生效。best-effort:读不到一律按放行。
	rechargeGate := func(tenantID int64) bool {
		if isNode {
			if a.settingsSvc == nil {
				return true
			}
			return !a.settingsSvc.Bool(systemsettings.CatGeneral, systemsettings.KeyNodeRechargeOff)
		}
		if a.tenantSvc == nil {
			return true
		}
		parentAgentID := a.tenantSvc.ParentAgentID(tenantID)
		if parentAgentID == 0 {
			return true
		}
		return a.tenantSvc.AgentRechargeEnabled(parentAgentID)
	}
	if a.paymentSvc != nil {
		a.paymentSvc.SetRechargeGate(rechargeGate) // 下单门禁共用总闸
	}

	// creditExchangeGate 代理/节点级「名下客户余额兑换算力入口」总闸(迁移 0151;与 rechargeGate 对称):
	//   - 节点形态:本节点级开关 node_credit_exchange_off(true=统一关闭名下客户自助兑换);
	//   - 中心形态:解析企业归属代理(parent_agent_id),查该代理 agent_credit_exchange_enabled;
	//     超管直属(parent=0)无代理总闸,沿用企业自身 credit_exchange_enabled。
	// 返回 false=该客户当前不可自助兑换。credit/pricing 兑换门禁 + portal 入口显示共用同一闭包,
	// 使代理"统一管控其名下全部客户"对已有/新客户即时生效。best-effort:读不到一律放行。
	creditExchangeGate := func(tenantID int64) bool {
		if isNode {
			if a.settingsSvc == nil {
				return true
			}
			return !a.settingsSvc.Bool(systemsettings.CatGeneral, systemsettings.KeyNodeCreditExchangeOff)
		}
		if a.tenantSvc == nil {
			return true
		}
		parentAgentID := a.tenantSvc.ParentAgentID(tenantID)
		if parentAgentID == 0 {
			return true
		}
		return a.tenantSvc.AgentCreditExchangeEnabled(parentAgentID)
	}
	if a.creditSvc != nil {
		a.creditSvc.SetExchangeGate(creditExchangeGate) // 中心形态 credit.BuyCredits 兑换门禁共用总闸
	}
	if a.pricingSvc != nil {
		a.pricingSvc.SetExchangeGate(creditExchangeGate) // 节点形态 pricing.BuyCreditsNode 兑换门禁共用总闸
	}

	// academyGate 代理/节点级「运营学堂」显隐总闸(迁移 0153):
	//   - 节点形态:本节点级开关 node_academy_off(true=统一隐藏名下客户运营学堂);
	//   - 中心形态:解析企业归属代理(parent_agent_id),查该代理 agent_academy_enabled;
	//     超管直属(parent=0)无代理总闸,由平台公众号 enabled 决定(既有 ResolveForTenant 语义)。
	// 返回 false=该企业不显示运营学堂。PortalMe 的 wechat_ops_enabled 下发与学堂接口门禁共用同一闭包;
	// 最终可见性 = 本闸 ∧ wechatmp.OperationsAcademyEnabled(上级已配置且启用公众号)。best-effort:读不到放行。
	academyGate := func(tenantID int64) bool {
		if isNode {
			if a.settingsSvc == nil {
				return true
			}
			return !a.settingsSvc.Bool(systemsettings.CatGeneral, systemsettings.KeyNodeAcademyOff)
		}
		if a.tenantSvc == nil {
			return true
		}
		parentAgentID := a.tenantSvc.ParentAgentID(tenantID)
		if parentAgentID == 0 {
			return true
		}
		return a.tenantSvc.AgentAcademyEnabled(parentAgentID)
	}
	authH.AcademyGate = academyGate // PortalMe 下发 wechat_ops_enabled 时折算

	// wechatMpGate 「商学院·公众号推送渠道」能力闸(迁移0161,超管逐代理授权,同 0158 GEO 体检模式):
	//   - 节点形态:节点级开关 node_wechat_mp_off(节点=自己部署的超管,true=整体关闭公众号板块);
	//   - 中心形态:解析企业归属代理,查该代理能力位 wechat_mp_agent_enabled(超管在代理管理开/关);
	//     超管直属(parent=0)不设闸(中心超管直接用 platform 号的 enabled 控制)。
	// 返回 false=表现同"未配置公众号"。注入 wechatmp.ResolveForTenant 作唯一收口:二维码/关注绑定/
	// 业务推送全停,OperationsAcademyEnabled 随之为 false → 名下客户「运营学堂」整体隐藏(完全不显示)。
	// best-effort:读不到放行,防瞬时读障误停存量推送。
	wechatMpGate := func(tenantID int64) bool {
		if isNode {
			if a.settingsSvc == nil {
				return true
			}
			return !a.settingsSvc.Bool(systemsettings.CatGeneral, systemsettings.KeyNodeWechatMpOff)
		}
		if a.tenantSvc == nil {
			return true
		}
		parentAgentID := a.tenantSvc.ParentAgentID(tenantID)
		if parentAgentID == 0 {
			return true
		}
		return a.tenantSvc.WechatMpAgentEnabled(parentAgentID)
	}
	a.wechatMpSvc.SetFeatureGate(wechatMpGate)

	tenantH := &handlers.TenantHandler{
		Svc:         a.tenantSvc,
		ProxySvc:    a.proxySvc, // 删除/暂停企业时主动释放其占用的代理 IP
		Log:         a.log,
		Pricing:     a.pricingSvc, // 超管手工调账
		Wallet:      a.walletSvc,
		Branding:    a.brandingSvc,                                // 看板分享链接:归属代理白标域名优先
		SiteBaseURL: a.cfg.Site.URL,                               // 看板分享链接默认 host
		NodeAgentID: func() int64 { return a.nodeAgentID.Load() }, // node:新建企业锚定所属代理
		Credit:      a.creditSvc,
		Fab:         dashFab,     // 看板真假参半授权门禁(GetDashboard 回传 + node 设比例门禁)
		Metric:      a.metricSvc, // 看板真假对照后台透明视图(诉求2)
		NodeMode:    isNode,
		// node:「自媒体发文」代理能力位(中心超管授权,fed.Account 周期下发缓存;连不上中心 fail-closed)。
		// 节点 admin 的"超管"就是节点代理本人,SetSelfmedia 据此门禁,与中心代理端 SetCustomerSelfmedia 同语义。
		NodeSelfmediaAllowed: func() bool { return a.nodeSelfmediaAllowed.Load() },
		// node:「自定义站点」代理能力位同口径(迁移0169)。
		NodeCustomSiteAllowed: func() bool { return a.nodeCustomSiteAllowed.Load() },
		RechargeGate:          rechargeGate,       // portal 充值入口显示与下单门禁一致
		CreditExchangeGate:    creditExchangeGate, // portal 兑换入口显示与兑换门禁一致(迁移0151)
	}
	// 企业选用 LLM 模型:列可选模型(三端共用)+ 企业自助/代理代设/超管代设。节点经 fed 从中心拉模型池。
	modelH := &handlers.ModelHandler{
		Providers: a.providerSvc, Tenants: a.tenantSvc,
		IsNode: isNode, Fed: a.fedClient,
	}
	adminG.GET("/llm-models", modelH.ListModels)                // 平台可选 LLM 模型(超管 OrgsView 下拉)
	adminG.PATCH("/orgs/:id/llm-model", tenantH.SetLLMProvider) // 超管为企业设置选用的 LLM 模型
	adminG.GET("/orgs", tenantH.List)
	adminG.POST("/orgs", tenantH.Create)
	adminG.GET("/orgs/:id", tenantH.Get)
	adminG.PUT("/orgs/:id", tenantH.Update)
	adminG.PATCH("/orgs/:id/status", tenantH.SetStatus)
	adminG.PATCH("/orgs/:id/storefront", tenantH.SetStorefront)
	adminG.PATCH("/orgs/:id/metric", tenantH.SetMetric)
	if !isNode {
		// 企业使用平台公共 AI 测评账号是中心能力；独立节点没有公共池，不能配置该来源。
		adminG.PATCH("/orgs/:id/metric-account-source", middleware.AdminAudit(a.auditSvc), tenantH.SetMetricAccountSource)
	}
	adminG.PATCH("/orgs/:id/image-gen", tenantH.SetImageGen)                         // AI 生图开关:超管逐企业开/关(默认关闭,迁移 0152)
	adminG.PATCH("/orgs/:id/selfmedia", tenantH.SetSelfmedia)                        // 自媒体发文:超管对直属客户开/关
	adminG.PATCH("/orgs/:id/custom-site", tenantH.SetCustomSite)                     // 自定义站点:超管对直属客户开/关(可顺带调站点数上限,迁移0169)
	adminG.GET("/orgs/:id/proxy-route", tenantH.GetProxyRoute)                       // 企业固定出口 IP:查询当前绑定与健康候选
	adminG.PUT("/orgs/:id/proxy-route", tenantH.PutProxyRoute)                       // 企业固定出口 IP:自动分配/手动换绑/关闭
	adminG.PATCH("/orgs/:id/proxy-dedicated", tenantH.SetProxyDedicated)             // 旧客户端兼容入口
	adminG.PATCH("/orgs/:id/recharge", tenantH.SetRecharge)                          // 充值下单开关:超管逐企业开/关(R5)
	adminG.PATCH("/orgs/:id/credit-exchange", tenantH.SetCreditExchange)             // 余额兑换算力开关:超管逐企业开/关(R5)
	adminG.GET("/orgs/:id/dashboard", tenantH.GetDashboard)                          // 企业AI数据看板:开关/比例/分享链接
	adminG.PATCH("/orgs/:id/dashboard", tenantH.SetDashboard)                        // 开关(开启生成分享链接)
	adminG.PATCH("/orgs/:id/dashboard-ratio", tenantH.SetDashboardRatio)             // 真假数据百分比
	adminG.GET("/orgs/:id/dashboard-transparency", tenantH.GetDashboardTransparency) // 真假对照后台透明视图(诉求2)
	adminG.PATCH("/orgs/:id/article-review", tenantH.SetArticleReview)
	adminG.PATCH("/orgs/:id/automation-review", tenantH.SetAutomationReview)
	adminG.POST("/orgs/:id/extend", tenantH.Extend)
	adminG.POST("/orgs/:id/cert/review", tenantH.ReviewCert)
	adminG.GET("/orgs/:id/wallet", tenantH.WalletInfo)
	adminG.POST("/orgs/:id/wallet/adjust", tenantH.AdjustWallet)
	adminG.DELETE("/orgs/:id", tenantH.Delete)

	// 超管:客户自有域名运维(强制重写 server_name 清单 + nginx reload;聚合企业官网 + 代理白标两类)。
	// 平时由 reconciler 自动对账,这里仅供应急(手改过 nginx / reload 曾失败需补一刀)。
	customDomainsAdminH := &handlers.CustomDomainsAdminHandler{Reconciler: a.nginxReconciler, ReconcilerFn: a.Reconciler}
	adminG.GET("/custom-domains", customDomainsAdminH.List)
	adminG.POST("/custom-domains/reconcile", customDomainsAdminH.Reconcile)

	// 超管:自有域名 HTTPS「一键全自动装置」(控制台 → 系统状态)。零重启热生效。
	cdSetupH := &handlers.CustomDomainSetupHandler{
		Ops:      a,
		Cfg:      a.cfg,
		Settings: a.settingsSvc,
		Setup:    a.customDomainSetup,
		IsNode:   isNode,
	}
	adminG.GET("/sys/customdomain/preflight", cdSetupH.Preflight)
	adminG.POST("/sys/customdomain/provision", cdSetupH.Provision)
	adminG.GET("/sys/customdomain/provision/progress", cdSetupH.ProvisionProgress)
	adminG.POST("/sys/customdomain/cname-target", cdSetupH.SetCNAMETarget)
	adminG.POST("/sys/customdomain/acme-email", cdSetupH.SetACMEEmail)

	// 独立部署数据迁移(节点侧):node 超管从中心拉取本代理名下企业数据并导入本地库。
	// 仅 node 模式注册;经 a.fedClient(license)与中心通信。
	if isNode {
		migrationNodeH := &handlers.MigrationNodeHandler{
			Fed:         a.fedClient,
			Importer:    migration.NewImportService(a.db, a.cipher, a.uploadsDir, a.metricShotRoot, a.log),
			NodeAgentID: func() int64 { return a.nodeAgentID.Load() },
		}
		adminG.GET("/migration/tenants", migrationNodeH.Tenants)
		adminG.POST("/migration/import", migrationNodeH.Import)
	}

	// 代理管理(super_admin 创建/列出代理 + 充值调账/单独加价/重置密码)—— 中心专属,node 不注册。
	if !isNode {
		agentAdminH := &handlers.AgentAdminHandler{
			ProxySvc: a.proxySvc,
			Tenants:  a.tenantSvc, Users: a.userSvc,
			Wallet: a.walletSvc, Credit: a.creditSvc, Pricing: a.pricingSvc,
			Log: a.log,
		}
		adminG.GET("/agents", agentAdminH.ListAgents)
		adminG.POST("/agents", agentAdminH.CreateAgent)
		adminG.PATCH("/agents/:id/proxy-pool", agentAdminH.SetProxyPoolEnabled)
		adminG.GET("/agents/:id/proxies", agentAdminH.ListAgentProxies)
		adminG.PUT("/agents/:id/proxies", agentAdminH.SetAgentProxies)
		adminG.POST("/agents/:id/reset-password", agentAdminH.ResetAgentAdminPassword)
		adminG.GET("/agents/:id/markup", agentAdminH.GetAgentMarkup)
		adminG.PUT("/agents/:id/markup", agentAdminH.SaveAgentMarkup)
		adminG.PATCH("/agents/:id/node-deploy", agentAdminH.SetNodeDeploy)                     // 开/关某代理的「独立部署」入口
		adminG.PATCH("/agents/:id/dashboard-fabrication", agentAdminH.SetDashboardFabrication) // 开/关某代理的「看板真假参半」授权
		adminG.PATCH("/agents/:id/selfmedia", agentAdminH.SetSelfmediaAgent)                   // 授权/收回某代理的「自媒体发文」能力
		adminG.PATCH("/agents/:id/custom-site", agentAdminH.SetCustomSiteAgent)                // 授权/收回某代理的「自定义站点」能力(迁移0169)
		adminG.PATCH("/agents/:id/geo-checkup", agentAdminH.SetGeoCheckup)                     // 授权/收回某代理的「GEO体检报告」能力(默认不开放,迁移0158)
		adminG.PATCH("/agents/:id/station-group", agentAdminH.SetStationGroup)                 // 授权/收回某代理的「站群」能力(默认不开放,迁移0166)
		adminG.PATCH("/agents/:id/wechat-mp", agentAdminH.SetWechatMpAgent)                    // 授权/收回某代理的「商学院·公众号推送渠道」能力(默认不开放,存量已配置者回填开,迁移0161)
	}

	// 超管"代入企业":签发临时 portal token + 写 portal cookie,前端跳 /portal/
	impH := &handlers.ImpersonateHandler{
		Tenants: a.tenantSvc, Users: a.userSvc, Signer: a.signer,
		Nodes: a.nodeSvc, Rdb: a.rdb, // 代入代理端:判定 node 部署 + 一次性 ticket
		SiteHTTPS: strings.HasPrefix(strings.ToLower(a.cfg.Site.URL), "https://"),
		Log:       a.log,
	}
	adminG.POST("/orgs/:id/impersonate", impH.Do)
	// 代入代理端:中心托管代理→本地签 agent 会话跳 /agent/;node 独立部署→发 ticket 跳节点入口。
	// 中心专属(节点无下级代理,且涉及 node-deploy ticket 颁发);代入企业 /orgs/:id/impersonate 节点仍可用。
	if !isNode {
		adminG.POST("/agents/:id/impersonate", impH.DoAgent)
	}

	userH := &handlers.UserHandler{Svc: a.userSvc}
	adminG.GET("/users", userH.AdminList)
	adminG.POST("/users", userH.AdminCreate)
	adminG.POST("/users/:id/reset-password", userH.ResetPassword)
	adminG.PATCH("/users/:id/status", userH.SetStatus)
	adminG.DELETE("/users/:id", userH.Delete)

	providerH := &handlers.ProviderHandler{Svc: a.providerSvc}
	adminG.GET("/providers", providerH.AdminList) // node 只读:看「从中心拉取的模型」
	if !isNode {
		// node 不允许本地配 AI(自带 key 会绕过中心计费);模型一律由中心代理提供。
		adminG.POST("/providers", providerH.AdminSave)
		adminG.PUT("/providers/:id", providerH.AdminSave)
		adminG.DELETE("/providers/:id", providerH.Delete)
	}

	promptH := &handlers.PromptHandler{Svc: a.promptSvc, Knowledge: a.knowledgeSvc, LLM: a.llmSvc, Tenants: a.tenantSvc, Fed: a.fedClient}
	// 提示词模板中心:中心超管维护系统模板(tenant_id=0,正文可见可编辑)。
	// 独立部署节点(node):节点超管(代理)有自己的模板中心 —— 可自建模板 + 从中心「拉取」系统模板到本地,
	// 自建模板正文可见可编辑;从中心拉取的副本 content_locked=1,正文只供服务端生成,接口不下发。
	// 管理路由中心/节点一致注册,差异只剩「仅节点的拉取入口」。
	adminG.GET("/prompts", promptH.AdminList)
	adminG.POST("/prompts", promptH.AdminCreate)
	adminG.POST("/prompts/ai-generate", promptH.AdminAIGenerate)
	adminG.GET("/prompts/:id", promptH.Get)
	adminG.PUT("/prompts/:id", promptH.Update)
	adminG.PATCH("/prompts/:id/enabled", promptH.SetEnabled)
	adminG.DELETE("/prompts/:id", promptH.Delete)
	if !isNode {
		// 平台托管提示词；节点只自动同步缓存，不提供编辑入口。
		adminG.GET("/article-rewrite-prompt", promptH.AdminGetArticleRewritePrompt)
		adminG.PUT("/article-rewrite-prompt", promptH.AdminSaveArticleRewritePrompt)
		adminG.GET("/article-conversion-prompts", promptH.AdminListArticleConversionPrompts)
		adminG.POST("/article-conversion-prompts", promptH.AdminCreateArticleConversionPrompt)
		adminG.PUT("/article-conversion-prompts/:key", promptH.AdminSaveArticleConversionPrompt)
		adminG.PUT("/article-conversion-prompts/:key/details", promptH.AdminUpdateCustomArticleConversionPrompt)
		adminG.DELETE("/article-conversion-prompts/:key", promptH.AdminDeleteCustomArticleConversionPrompt)
	}
	// 提示词模板分类字典(0170,平台作用域):字典行+在用名称合并下发;改名级联同作用域模板。
	adminG.GET("/prompt-categories", promptH.AdminListCategories)
	adminG.POST("/prompt-categories", promptH.AdminCreateCategory)
	adminG.PUT("/prompt-categories/:id", promptH.AdminRenameCategory)
	adminG.DELETE("/prompt-categories/:id", promptH.AdminDeleteCategory)
	if isNode {
		// 节点专属:节点超管(代理)从中心模板中心拉取系统模板到本地(幂等刷新)。
		adminG.POST("/prompts/pull-from-central", promptH.PullFromCentral)
	}

	knowledgeH := &handlers.KnowledgeHandler{Svc: a.knowledgeSvc, Categories: a.knowledgeCategorySvc}
	// admin 只读,必须指定 tenant_id
	adminG.GET("/knowledge", knowledgeH.AdminList)
	// 运维:provider 切换导致向量维度不一致时,清空该 tenant 向量库,等待 portal 重新 embed。
	adminG.POST("/knowledge/reset", knowledgeH.AdminResetVectors)
	// 一步到位:清空 + 全量重新 embed(推荐入口)。异步执行,前端轮询 rebuild/status。
	adminG.POST("/knowledge/rebuild", knowledgeH.AdminRebuildVectors)
	adminG.GET("/knowledge/rebuild/status", knowledgeH.AdminRebuildVectorsStatus)

	// 系统设置中心
	settingsH := &handlers.SettingsHandler{
		Svc:    a.settingsSvc,
		IsNode: isNode,
		// node:「自媒体发文」代理能力位(中心超管授权,fed.Account 周期下发缓存;连不上中心 fail-closed)。
		// 未授权时隐藏并拒写「自媒体发文」配置分类,与企业自媒体开关 / SetSelfmedia 同门禁。
		NodeSelfmediaAllowed: func() bool { return a.nodeSelfmediaAllowed.Load() },
	}
	adminG.GET("/settings", settingsH.List)
	adminG.PUT("/settings", settingsH.Save)
	// 品牌 Logo 安全上传:超管(平台默认 logo)与代理共用同一 handler;节点本地 admin 同一二进制自动生效。
	logoH := &handlers.LogoUploadHandler{UploadsDir: a.uploadsDir, PublicBase: "/uploads"}
	adminG.POST("/branding/logo", logoH.Upload)
	// 操作审计:超管看全部(带归属代理),代理看本代理(/agent/audit)。共用一个 handler。
	// /admin/audit 中心专属(node 隐藏审计菜单);handler 仍声明,供下方 /agent/audit 复用。
	auditH := &handlers.AuditHandler{Svc: a.auditSvc, Tenants: a.tenantSvc}
	if !isNode {
		adminG.GET("/audit", auditH.AdminList)
	}

	// 系统状态(schema 版本 / 健康检查 / worker 当前并发 / chromium 状态)
	sysH := &handlers.SysStatusHandler{
		DB:                   a.db,
		Rdb:                  a.rdb,
		Worker:               a.worker,
		Installer:            a.chromiumInstaller,
		DepInstaller:         a.chromiumDepInstaller,
		EmbedderInstaller:    a.embedderInstaller,
		EmbedderDepInstaller: a.embedderDepInstaller,
		Settings:             a.settingsSvc,
		IsNode:               isNode,
		PyClient:             a.pyClient,
		PyResolver:           a.browserEngineResolver,
	}
	adminG.GET("/sys/status", sysH.Status)
	adminG.POST("/sys/chromium/reinstall", sysH.ChromiumReinstall)
	adminG.GET("/sys/chromium/preflight", sysH.ChromiumPreflight)
	adminG.POST("/sys/chromium/install-deps", sysH.ChromiumInstallDeps)
	adminG.GET("/sys/chromium/install-deps/progress", sysH.ChromiumInstallDepsProgress)
	// 内置 embedding 模型(bge-small-zh)安装与依赖检测,UI 复用 Chromium 卡同款形态
	adminG.POST("/sys/embedder/reinstall", sysH.EmbedderReinstall)
	adminG.GET("/sys/embedder/preflight", sysH.EmbedderPreflight)
	adminG.POST("/sys/embedder/install-deps", sysH.EmbedderInstallDeps)
	adminG.GET("/sys/embedder/install-deps/progress", sysH.EmbedderInstallDepsProgress)
	// 修改 embedder settings(gh_proxy_host / model_url / onnxruntime_url),持久化到 system_settings,立即生效
	adminG.POST("/sys/embedder/setting", sysH.EmbedderSetSetting)
	// geo-pybrowser 运维面:子进程健康/池统计/chromium 状态透传 + 浏览器引擎切换 flag(中心灰度,节点拒写 PUT)
	adminG.GET("/sys/pybrowser/stats", sysH.PyBrowserStats)
	// geo-pybrowser 二进制「运行期获取/更新」状态机 + 主动「检查更新 / 重拉」(节点从中心拉取 Python 引擎)
	adminG.GET("/sys/pybrowser/dist-status", sysH.PyBrowserDistStatus)
	adminG.POST("/sys/pybrowser/refresh", sysH.PyBrowserRefresh)
	adminG.GET("/sys/browser-engine", sysH.BrowserEngineGet)
	adminG.PUT("/sys/browser-engine", sysH.BrowserEnginePut)
	// 引擎路由覆盖面板的自媒体平台 code→中文名下拉源(静态 spec;测评平台前端复用 /admin/metric/rules)
	adminG.GET("/sys/selfmedia-platforms", sysH.SelfmediaPlatforms)

	// 超管仪表盘:跨租户 KPI 聚合(企业数 / 用户 / 文章 / 发布 / 测效果指标)。
	// portal 端的 dashH(行 769)定义在本块之后,这里 inline 实例化避免移动声明顺序;
	// 两个 handler 共享同一个 DB,无状态,多实例不会有副作用。
	adminDashH := &handlers.DashboardHandler{DB: a.db}
	adminG.GET("/dashboard/summary", adminDashH.AdminSummary)
	// 三类审核的待办计数(侧栏角标 / 仪表盘待办卡轮询)
	adminG.GET("/review/pending-counts", adminDashH.AdminPendingCounts)

	// 代理池(super_admin 维护)
	proxyH := &handlers.ProxyHandler{Svc: a.proxySvc}
	adminG.GET("/proxies", proxyH.List)
	adminG.POST("/proxies/import", proxyH.Import)
	adminG.GET("/proxies/:id/bindings", proxyH.ListBindings)
	adminG.POST("/proxies/:id/migrate/preview", proxyH.PreviewMigrate)
	adminG.POST("/proxies/:id/migrate", proxyH.Migrate)
	adminG.POST("/proxies/:id/check", proxyH.CheckHealth)
	adminG.PATCH("/proxies/:id/enabled", proxyH.SetEnabled)
	adminG.PATCH("/proxies/:id/expiry", proxyH.UpdateExpiry)
	adminG.PUT("/proxies/:id/usage", proxyH.SetUsage)
	adminG.DELETE("/proxies/:id", proxyH.Delete)

	// 全部文章管理(super_admin)
	adminArticleH := &handlers.AdminArticleHandler{
		Articles: a.articleSvc,
		Tenants:  a.tenantSvc,
	}
	adminG.GET("/articles", adminArticleH.List)
	adminG.GET("/articles/:id", adminArticleH.Get)
	// 只读预览将展示的正文(标题 + content_html + 字数);复用媒体广场审核同款只读渲染(无副作用)。
	adminG.GET("/articles/:id/preview", mediaSquareH.AdminPreviewArticle)
	adminG.DELETE("/articles/:id", adminArticleH.Delete)

	// 自动任务模板 admin 审核入口 + 审核后让 scheduler 重新加载
	autoH := &handlers.AutomationHandler{Svc: a.automationSvc, Scheduler: a.schedulerSvc, Tenants: a.tenantSvc, Exec: a.autoExecSvc, Log: a.log, Selfmedia: a.selfmediaSvc}
	adminG.GET("/automation-templates", autoH.AdminList)
	adminG.POST("/automation-templates/:id/review", autoH.AdminReview)
	adminG.POST("/review/automation/batch", autoH.AdminBulkReview)

	// 媒体广场(admin)
	// 供应商对接(凭据/同步/上游余额/诊断)—— 中心专属:node 不对接供应商,资源目录与履约由中心代理。
	if !isNode {
		adminG.GET("/media-square/credentials", mediaSquareH.AdminGetCredentials)
		adminG.PUT("/media-square/credentials", mediaSquareH.AdminSaveCredentials)
		adminG.GET("/media-square/providers", mediaSquareH.AdminListProviders)
		adminG.POST("/media-square/providers", mediaSquareH.AdminCreateProvider)
		adminG.PUT("/media-square/providers/:provider_id", mediaSquareH.AdminUpdateProvider)
		adminG.PATCH("/media-square/providers/:provider_id/enabled", mediaSquareH.AdminToggleProvider)
		adminG.GET("/media-square/providers/:provider_id/wallet", mediaSquareH.AdminProviderWallet)
		adminG.POST("/media-square/providers/:provider_id/sync", mediaSquareH.AdminProviderSync)
		adminG.GET("/media-square/providers/:provider_id/sync/status", mediaSquareH.AdminProviderSyncStatus)
		adminG.POST("/media-square/sync", mediaSquareH.AdminSyncAll)
		adminG.GET("/media-square/sync/status", mediaSquareH.AdminSyncStatus)
		// 上游余额查询
		adminG.GET("/media-square/wallet", mediaSquareH.AdminWallet)
		// 同步诊断:直接调上游某页 + 看本地某条 raw
		adminG.GET("/media-square/debug/upstream", mediaSquareH.AdminDebugUpstream)
		adminG.GET("/media-square/debug/resource/:id", mediaSquareH.AdminDebugLocalResource)
	}
	// 投放审核 + 资源价目(node 自审本地投放订单,保留)
	adminG.GET("/media-square/resources", mediaSquareH.AdminListResources)
	adminG.GET("/media-square/facets", mediaSquareH.AdminResourceFacets) // 资源价目筛选下拉(包含停用平台存量资源)
	adminG.GET("/media-square/orders", mediaSquareH.AdminListOrders)
	adminG.GET("/media-square/articles/:id/preview", mediaSquareH.AdminPreviewArticle) // 审核时只读预览将外发正文(需求4)
	adminG.POST("/media-square/orders/:id/review", mediaSquareH.AdminReview)
	adminG.POST("/review/media-square/batch", mediaSquareH.AdminBatchReview)
	adminG.GET("/media-square/orders/:id/rewrite", mediaSquareH.AdminRewriteList)

	// 支付通道配置 + 充值订单总览(super_admin)—— 中心专属(node 充值跳中心收款,本地无支付通道)。
	if !isNode {
		paymentAdminH := &handlers.PaymentAdminHandler{Svc: a.paymentSvc}
		adminG.GET("/payment/channels", paymentAdminH.ListChannels)
		adminG.PUT("/payment/channels/:code", paymentAdminH.SaveChannel)
		adminG.GET("/payment/methods", paymentAdminH.ListMethods)
		adminG.PUT("/payment/methods/:method", paymentAdminH.SaveMethod)
		adminG.GET("/payment/orders", paymentAdminH.ListOrders)
	}

	// 代理套牌品牌只读总览(super_admin)
	brandingAdminH := &handlers.BrandingAdminHandler{Svc: a.brandingSvc}
	adminG.GET("/brandings", brandingAdminH.List)

	// 公告管理(超管):面向 直属客户/代理/非直属客户 三类受众,按页面发布。
	adminG.GET("/announcements", announceH.AdminList)
	adminG.POST("/announcements", announceH.AdminCreate)
	adminG.PUT("/announcements/:id", announceH.AdminUpdate)
	adminG.DELETE("/announcements/:id", announceH.AdminDelete)
	// 批量操作(删除/上下架/置顶)
	adminG.POST("/announcements/batch-delete", announceH.AdminBulkDelete)
	adminG.POST("/announcements/batch-status", announceH.AdminBulkStatus)
	adminG.POST("/announcements/batch-pinned", announceH.AdminBulkPinned)
	// 节点侧:经联邦从中心拉「node_agents」公告(非节点返回空)
	adminG.GET("/central-announcements", announceH.AdminCentralInbox)

	// 节点本地 admin:中心额度(代理钱包)+ 对客户差价(仅 node 模式)。
	if a.fedClient != nil {
		nodeAccountH := &handlers.NodeAccountHandler{
			Fed: a.fedClient, Pricing: a.pricingSvc, Wallet: a.walletSvc, Credit: a.creditSvc,
			Tenants:     a.tenantSvc,                                  // 流水「目标企业」名称按节点本地组织表补齐
			NodeAgentID: func() int64 { return a.nodeAgentID.Load() }, // R4:就地聚合本地 C端企业充值/分成
		}
		adminG.GET("/node-account", nodeAccountH.Account)
		adminG.GET("/node-account/finance-summary", nodeAccountH.FinanceSummary) // C端累计充值 + 我的累计分成收益(R4)
		adminG.GET("/node-account/transactions", nodeAccountH.Transactions)      // 代理钱包流水(经中心,余额/算力两本账)
		adminG.GET("/node-account/payment-methods", nodeAccountH.PaymentMethods) // 节点收银台:只显示中心已开通的支付方式
		adminG.POST("/node-account/recharge", nodeAccountH.Recharge)
		adminG.GET("/node-account/recharge-orders/:orderNo", nodeAccountH.RechargeOrderStatus)
		adminG.POST("/node-account/recharge-orders/:orderNo/sync", nodeAccountH.RechargeOrderSync)
		adminG.POST("/node-account/buy-credits", nodeAccountH.BuyCredits)
		// 节点代理提现:把差价分账收益从中心钱包提现(经 fed 到中心,中心校验可提现收益 + 超管审批)。
		adminG.GET("/node-account/earnings", nodeAccountH.Earnings)
		adminG.GET("/node-account/withdrawals", nodeAccountH.Withdrawals)
		adminG.POST("/node-account/withdrawals", nodeAccountH.RequestWithdrawal)
		// 节点给客户充值(预付费):扣代理中心额度(经中心预扣池)+ 本地入客户账。替代节点上手工调账加钱。
		adminG.POST("/node-account/grant-customer", nodeAccountH.GrantCustomer)
		// 存量赦免(运维一次性):把节点存量本地客户余额写入预扣池而不补扣代理。升级后、开始新充值前执行一次。
		adminG.POST("/node-account/amnesty-seed", nodeAccountH.AmnestySeed)
		// 节点代理「新客自费赠送」设置(经中心读写代理 org 行):开启后节点建客户从代理预扣池扣赠送、不发平台 5000。
		adminG.GET("/node-account/signup-gift", nodeAccountH.SignupGiftGet)
		adminG.PUT("/node-account/signup-gift", nodeAccountH.SignupGiftSave)
		// 对客户差价:本地编辑 → 经 fed 回写中心 → 即时同步回本地库。
		nodePricingH := &handlers.NodePricingHandler{Fed: a.fedClient, Pricing: a.pricingSvc}
		adminG.GET("/node-pricing", nodePricingH.Get)
		adminG.PUT("/node-pricing", nodePricingH.Save)

		// 节点一键更新(需求2):检查中心最新可分发版本 → 下载校验 → 替换重启(Linux 全自动)。
		if a.nodeUpdateSvc != nil {
			nodeUpdateH := &handlers.NodeUpdateHandler{Svc: a.nodeUpdateSvc}
			adminG.GET("/system/update/check", nodeUpdateH.CheckUpdate)
			adminG.POST("/system/update/apply", nodeUpdateH.StartUpdate)
			adminG.GET("/system/update/status", nodeUpdateH.UpdateStatus)
		}
	}

	// 代理独立部署:节点授权管理 + 发布包打包 + 内容上报查阅(super_admin)—— 中心专属。
	// node 本身是「被部署体」,不是部署方;签 license / 现编现打 / 看各节点上报都只属中心。
	if !isNode {
		nodeAdminH := &handlers.NodeAdminHandler{Svc: a.nodeSvc, Release: a.nodeReleaseSvc, Tenants: a.tenantSvc}
		adminG.GET("/node/licenses", nodeAdminH.ListLicenses)
		adminG.POST("/node/licenses", nodeAdminH.IssueLicense)
		adminG.POST("/station-group/licenses", stationGroupLicenseH.Issue)
		adminG.DELETE("/node/licenses/:id", nodeAdminH.RevokeLicense)       // 吊销(置 revoked)
		adminG.DELETE("/node/licenses/:id/purge", nodeAdminH.DeleteLicense) // 物理删除(仅已吊销)
		adminG.GET("/node/release/status", nodeAdminH.ReleaseStatus)
		adminG.GET("/node/release/toolchain", nodeAdminH.ToolchainStatus)
		adminG.POST("/node/release/toolchain/install", nodeAdminH.InstallToolchain)
		adminG.GET("/node/release", nodeAdminH.ListReleases)
		adminG.POST("/node/release/build", nodeAdminH.BuildRelease)
		adminG.GET("/node/release/:version/download", nodeAdminH.DownloadRelease)
		adminG.PUT("/node/release/:version/distributable", nodeAdminH.SetReleaseDistributable) // 是否分发给节点(需求3)
		adminG.PUT("/node/release/:version/changelog", nodeAdminH.SetReleaseChangelog)         // 构建后编辑更新内容(更新日志)
		adminG.DELETE("/node/release/:version", nodeAdminH.DeleteRelease)                      // 删除发布包(磁盘产物 + 记录)
		adminG.GET("/node/content-reports", nodeAdminH.ListContentReports)
	}

	// 差价计费配置 + 分账对账 + 提现审批(super_admin)—— 中心专属。
	// node 计费回中心扣批发额度 + 分账在中心,本地无成本/分润账本可配。
	if !isNode {
		pricingAdminH := &handlers.PricingAdminHandler{Svc: a.pricingSvc}
		adminG.GET("/pricing/credit", pricingAdminH.ListCredit)
		adminG.PUT("/pricing/credit", pricingAdminH.SaveCredit)
		adminG.GET("/pricing/rules", pricingAdminH.ListRules)
		adminG.PUT("/pricing/rules", pricingAdminH.SaveRule)
		adminG.GET("/revenue", pricingAdminH.ListRevenue)
		adminG.GET("/withdrawals", pricingAdminH.ListWithdrawals)
		adminG.POST("/withdrawals/:id/review", pricingAdminH.ReviewWithdrawal)
	}

	// 测效果(metric)规则维护 + 自动评测模板审核(super_admin)
	metricAdminH := &handlers.MetricAdminHandler{
		Rules:     a.metricRuleSvc,
		Templates: a.metricTemplateSvc,
		Tenants:   a.tenantSvc, // 审核列表附带「归属代理」
	}
	adminG.GET("/metric/rules", metricAdminH.AdminListRules)
	adminG.GET("/metric/rules/:id", metricAdminH.AdminGetRule)
	adminG.GET("/metric/rules/diagnose", metricAdminH.AdminDiagnoseRules)
	if !isNode {
		// 平台规则增删改/重置 —— 中心专属:node 用内置默认规则(只读),不能自加平台规则。
		adminG.POST("/metric/rules", metricAdminH.AdminSaveRule)
		adminG.POST("/metric/rules/reset-defaults", metricAdminH.AdminResetDefaults)
		adminG.PUT("/metric/rules/:id", metricAdminH.AdminSaveRule)
		adminG.PATCH("/metric/rules/:id/enabled", metricAdminH.AdminSetRuleEnabled)
		adminG.DELETE("/metric/rules/:id", metricAdminH.AdminDeleteRule)
	}
	adminG.GET("/metric/automation-templates", metricAdminH.AdminListAutomationTemplates)
	adminG.POST("/metric/automation-templates/:id/review", metricAdminH.AdminReviewAutomationTemplate)
	adminG.POST("/review/metric-automation/batch", metricAdminH.AdminBulkReviewAutomationTemplates)

	// ── /api/v1/portal/* ── org_admin + org_user
	// Auth 后先执行只读成员权限边界，保证受限方法稳定返回 read_only_member；
	// 允许的读取再过 TenantGate 检查企业 status=1 + 服务未过期。
	// 设备撤销是成员自己的安全操作，故单独挂在只读守卫之前；handler 仍按用户/租户强隔离。
	portalDeviceG := r.Group("/api/v1/portal/desktop",
		middleware.Auth(middleware.AuthConfig{
			Svc:        a.authSvc,
			APIKeys:    a.apiKeySvc,
			CookieName: middleware.CookiePortal,
			AllowRoles: []jwt.Role{jwt.RoleOrgAdmin, jwt.RoleOrgUser},
		}),
		middleware.TenantGate(a.tenantSvc, "enterprise"),
		middleware.APIKeyRateLimit(a.rdb, 120, time.Minute),
	)
	portalDeviceG.GET("/devices", desktopH.PortalDevices)
	portalDeviceG.DELETE("/devices/:id", desktopH.PortalRevokeDevice)
	portalG := r.Group("/api/v1/portal",
		middleware.Auth(middleware.AuthConfig{
			Svc:        a.authSvc,
			APIKeys:    a.apiKeySvc,
			CookieName: middleware.CookiePortal,
			AllowRoles: []jwt.Role{jwt.RoleOrgAdmin, jwt.RoleOrgUser},
		}),
		middleware.PortalReadOnlyGuard(),
		middleware.TenantGate(a.tenantSvc, "enterprise"),
		middleware.APIKeyRateLimit(a.rdb, 120, time.Minute),
	)
	// 企业 API Key 管理（仅网页登录态 + org_admin，禁止使用 API Key 自举管理密钥）。
	apiKeyH := &handlers.APIKeyHandler{Svc: a.apiKeySvc}
	apiKeyG := portalG.Group("/api-keys", middleware.ForbidAPIKeyAuth())
	apiKeyG.GET("", apiKeyH.List)
	apiKeyG.POST("", apiKeyH.Create)
	apiKeyG.DELETE("/:id", apiKeyH.Revoke)
	// 高风险对外发布/下单/批量任务接口的幂等防重守卫（仅在携带 Idempotency-Key 头时生效）。
	idempotencyGuard := middleware.IdempotencyGuard(a.rdb, 24*time.Hour)
	portalG.GET("/me", authH.PortalMe)
	b2bPortal := portalG.Group("/b2b-shop", handlers.B2BShopGate(authH.B2BShopEnabled))
	b2bPortal.GET("/overview", b2bHandler.Overview)
	b2bPortal.GET("/dict/areas", b2bHandler.Dictionary(b2bshop.AreaGet))
	b2bPortal.GET("/dict/categories", b2bHandler.Dictionary(b2bshop.CategoryGet))
	b2bPortal.GET("/dict/category-properties", b2bHandler.Dictionary(b2bshop.CategoryProperties))
	b2bPortal.GET("/shop", b2bHandler.Shop)
	b2bPortal.POST("/shop/open", middleware.CertVerifiedGate(a.tenantSvc), b2bHandler.Open)
	b2bPortal.PUT("/shop/company", b2bHandler.Profile(b2bshop.CompanyPatch))
	b2bPortal.GET("/shop/user", b2bHandler.Profile(b2bshop.UserGet))
	b2bPortal.PUT("/shop/user", b2bHandler.Profile(b2bshop.UserPatch))
	b2bPortal.GET("/shop/person", b2bHandler.Profile(b2bshop.PersonGet))
	b2bPortal.PUT("/shop/person", b2bHandler.Profile(b2bshop.PersonPatch))
	b2bPortal.GET("/shop/certs", b2bHandler.Certs)
	b2bPortal.POST("/shop/certs/personal", b2bHandler.SubmitCert(false))
	b2bPortal.PUT("/shop/certs/personal", b2bHandler.SubmitCert(false))
	b2bPortal.POST("/shop/certs/enterprise", b2bHandler.SubmitCert(true))
	b2bPortal.PUT("/shop/certs/enterprise", b2bHandler.SubmitCert(true))
	b2bPortal.GET("/shop/certs/special", b2bHandler.Media(b2bshop.CertGet))
	b2bPortal.POST("/shop/certs/special/:id", b2bHandler.Media(b2bshop.CertPatch))
	b2bPortal.GET("/shop/albums", b2bHandler.Media(b2bshop.AlbumGet))
	b2bPortal.POST("/shop/albums", b2bHandler.Media(b2bshop.AlbumPost))
	b2bPortal.PUT("/shop/albums/:id", b2bHandler.Media(b2bshop.AlbumPatch))
	b2bPortal.GET("/shop/albums/:id/images", b2bHandler.Media(b2bshop.ImageGet))
	b2bPortal.POST("/shop/albums/:id/images", b2bHandler.Media(b2bshop.ImagePost))
	b2bPortal.PUT("/shop/tdk", b2bHandler.Profile(b2bshop.ShopTDK))
	b2bPortal.POST("/shop/look", b2bHandler.Profile(b2bshop.ShopLook))
	b2bPortal.GET("/news", b2bHandler.News)
	b2bPortal.GET("/news/:id", b2bHandler.NewsDetail)
	b2bPortal.POST("/news", middleware.CertVerifiedGate(a.tenantSvc), b2bHandler.Publish)
	b2bPortal.PUT("/news/:id", middleware.CertVerifiedGate(a.tenantSvc), b2bHandler.EditNews)
	b2bPortal.GET("/orders", b2bHandler.Orders("portal"))
	portalG.GET("/org/me", tenantH.PortalSelf)
	portalG.PUT("/org/me", tenantH.PortalUpdate)
	// 「运营学堂」企业客户侧:关注上级(代理/中心)公众号 + 绑定本企业 + 通知偏好。
	// 这是上级下发给企业客户的能力(非"立门面"套餐),与商学院一样始终可用,不挂 StorefrontGate;
	// 企业 AI 官网不再有自有号(owner_type=tenant 已废弃,迁移 0146)。微信回调是独立公开端点。
	// academyGuard:代理/节点关闭「运营学堂」总闸(迁移0153)时,学堂类接口一律 403 兜底
	// (菜单/路由已按 wechat_ops_enabled 隐藏,这里防直连 API)。只拦企业门户显示层,不影响已绑定关注者的推送。
	academyGuard := func(c *gin.Context) {
		cl := middleware.MustClaims(c)
		if !academyGate(cl.TenantID) {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "运营学堂未开启", "code": "academy_disabled"})
			return
		}
		c.Next()
	}
	// wechatMpGuard:上级的「公众号推送渠道」能力位未授权/节点已关闭(迁移0161)时,公众号类接口
	// 403 兜底。此时 OperationsAcademyEnabled 必为 false → wechat_ops_enabled=false,学堂菜单/页面
	// 已整体隐藏,这里防直连 API(与 academyGuard 叠加,双闸任一不满足都进不来)。
	wechatMpGuard := func(c *gin.Context) {
		cl := middleware.MustClaims(c)
		if !wechatMpGate(cl.TenantID) {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "公众号通知未开启", "code": "wechat_mp_disabled"})
			return
		}
		c.Next()
	}
	portalG.GET("/wechat-mp/bind-qrcode", academyGuard, wechatMpGuard, wechatMpH.PortalBindQRCode)  // 关注上级号+绑定本企业 带参二维码
	portalG.GET("/wechat-mp/push-prefs", academyGuard, wechatMpGuard, wechatMpH.PortalGetPushPrefs) // 企业通知偏好(取)
	portalG.PUT("/wechat-mp/push-prefs", academyGuard, wechatMpGuard, wechatMpH.PortalSavePushPref) // 企业通知偏好(开/关,减法)
	portalG.POST("/org/me/cert", tenantH.PortalSubmitCert)
	// 认证图片(营业执照等)安全上传:复用 LogoUploadHandler(内容嗅探+重编码净化+禁SVG+随机名),
	// 落 uploads/cert/ 子目录、返回 URL 写回 cert_payload;【不入图库】(证件非创作素材,不污染 AI 生图图库)。
	certUploadH := &handlers.LogoUploadHandler{UploadsDir: a.uploadsDir, PublicBase: "/uploads", SubDir: "cert"}
	portalG.POST("/cert/upload", certUploadH.Upload)

	// 公告(客户端展示):按归属解析可见公告 + 弹窗状态(不再提示/频率)。
	portalG.GET("/announcements", announceH.PortalInbox)
	portalG.GET("/biz-school", academyGuard, announceH.PortalBizSchool) // R1:商学院栏目(category=biz_school);随学堂总闸 403 兜底
	portalG.POST("/announcements/:id/popped", announceH.MarkPopped)
	portalG.POST("/announcements/:id/dismiss", announceH.Dismiss)
	portalG.GET("/users", userH.PortalList)
	portalG.POST("/users", userH.PortalCreate)
	portalG.PATCH("/users/:id/status", userH.PortalSetStatus)
	portalG.POST("/users/:id/reset-password", userH.PortalResetPassword)
	// 2026-05: provider 池由平台统一维护,portal 端不再暴露入口。
	// 旧 /portal/providers* 路由已下线,如有客户端缓存请清理。
	portalG.GET("/prompts", promptH.PortalList)
	portalG.POST("/prompts", promptH.PortalCreate)
	portalG.POST("/prompts/ai-generate", promptH.AIGenerate)
	// 模板中心:仅读 + 拉取系统模板;放在 :id 之前避免被路由匹配吞掉
	portalG.GET("/prompts/marketplace", promptH.PortalMarketplaceList)
	portalG.GET("/prompts/marketplace-categories", promptH.PortalMarketplaceCategories)
	portalG.GET("/prompts/shared-categories", promptH.PortalSharedCategories)
	portalG.POST("/prompts/copy-from-marketplace", promptH.PortalCopyFromMarketplace)
	portalG.GET("/prompts/:id", promptH.Get)
	portalG.PUT("/prompts/:id", promptH.Update)
	portalG.PATCH("/prompts/:id/enabled", promptH.SetEnabled)
	portalG.DELETE("/prompts/:id", promptH.Delete)
	portalG.POST("/prompts/bulk-delete", promptH.BulkDelete)
	// 提示词模板分类字典(0170,企业作用域)。
	portalG.GET("/prompt-categories", promptH.PortalListCategories)
	portalG.POST("/prompt-categories", promptH.PortalCreateCategory)
	portalG.PUT("/prompt-categories/:id", promptH.PortalRenameCategory)
	portalG.DELETE("/prompt-categories/:id", promptH.PortalDeleteCategory)

	// knowledge 按企业隔离:portal 强 tenant 锁
	portalG.GET("/llm-models", modelH.ListModels)     // 平台可选 LLM 模型(门户公告旁的模型切换器)
	portalG.POST("/llm-model", modelH.PortalSetModel) // 企业自助切换选用的 LLM 模型(0=平台默认)
	portalG.GET("/knowledge", knowledgeH.PortalList)
	portalG.POST("/knowledge", knowledgeH.PortalCreate)
	portalG.POST("/knowledge/seed-defaults", knowledgeH.PortalSeedDefaults) // 一键插入默认知识库模板(含预留变量)
	portalG.POST("/knowledge/upload", knowledgeH.PortalUpload)
	portalG.POST("/knowledge/import-url", knowledgeH.PortalImportURL) // 需求5:网页导入(抓正文+SSRF防护)
	portalG.GET("/knowledge/:id", knowledgeH.PortalGet)
	portalG.PUT("/knowledge/:id", knowledgeH.PortalUpdate)
	portalG.PATCH("/knowledge/:id/visibility", knowledgeH.PortalSetVisibility)
	portalG.DELETE("/knowledge/:id", knowledgeH.PortalDelete)
	portalG.POST("/knowledge/bulk-delete", knowledgeH.PortalBulkDelete)
	portalG.POST("/knowledge/move-category", knowledgeH.PortalMoveCategory)
	portalG.POST("/knowledge/search", knowledgeH.PortalSearch)
	// 企业自助:embedding 切换后历史维度对不上时,自己点一下重建,异步,前端轮询 rebuild/status。
	portalG.POST("/knowledge/rebuild", knowledgeH.PortalRebuildVectors)
	portalG.GET("/knowledge/rebuild/status", knowledgeH.PortalRebuildVectorsStatus)
	// 召回评测脚手架(运营调参用)
	portalG.GET("/knowledge/eval-cases", knowledgeH.PortalListEvalCases)
	portalG.POST("/knowledge/eval-cases", knowledgeH.PortalSaveEvalCase)
	portalG.DELETE("/knowledge/eval-cases/:id", knowledgeH.PortalDeleteEvalCase)
	portalG.POST("/knowledge/eval-run", knowledgeH.PortalRunEval)
	// 知识库「问卷问答」(备语料,迁移0157):客户轻松答 → 待补由运营(代入企业)补齐 →
	// AI 按板块拼装知识草稿(缺的按行业默认兜底并标注)→ 预览确认 → 入库进语料。
	knowledgeQnrH := &handlers.KnowledgeQnrHandler{
		Svc:        a.knowledgeQnrSvc,
		Knowledge:  a.knowledgeSvc,
		Categories: a.knowledgeCategorySvc,
		LLM:        a.llmSvc,
		Tenants:    a.tenantSvc,
		Log:        a.log,
	}
	portalG.GET("/knowledge/questionnaire", knowledgeQnrH.Get)
	portalG.GET("/knowledge/questionnaire/history", knowledgeQnrH.History)
	portalG.GET("/knowledge/questionnaire/:id", knowledgeQnrH.GetOne)
	portalG.POST("/knowledge/questionnaire/renew", knowledgeQnrH.Renew)
	portalG.PUT("/knowledge/questionnaire/:id/answers", knowledgeQnrH.SaveAnswers)
	portalG.POST("/knowledge/questionnaire/:id/optional-questions", knowledgeQnrH.GenerateOptional)
	portalG.POST("/knowledge/questionnaire/:id/submit", knowledgeQnrH.Submit)
	portalG.POST("/knowledge/questionnaire/:id/assemble", knowledgeQnrH.Assemble)
	portalG.PUT("/knowledge/questionnaire/:id/drafts", knowledgeQnrH.SaveDrafts)
	portalG.POST("/knowledge/questionnaire/:id/confirm", knowledgeQnrH.Confirm)

	// 文章 CRUD + 状态机 + SSE 流式生成 + 自动配图
	// autoCover 走 imagejob 任务表:SSE 直接 done,worker 后台跑完回写 article.cover_url。
	articleH := &handlers.ArticleHandler{
		Svc:               a.articleSvc,
		Gen:               a.genSvc,
		Log:               a.log,
		ImageJob:          a.imageJobSvc,
		Media:             a.mediaSvc,
		ArticleCategories: a.articleCategorySvc,
		ShortVideos:       a.articleShortVideoSvc,
		KeywordGroups:     a.keywordGroupSvc,
		Prompts:           a.promptSvc,
		Knowledge:         a.knowledgeSvc,
		LLM:               a.llmSvc,
		Tenants:           a.tenantSvc,
		Pricing:           a.pricingSvc,
		Sensitive:         a.sensitiveSvc, // 敏感话术模板:展开 sensitive_template_ids 注入生成(迁移0154)
		// 单篇「后台生成」复用批量基础设施(队列 + worker + 状态机 + 幂等计费)。
		BatchTasks: a.batchTaskSvc,
		Q:          a.queue,
	}
	portalG.GET("/articles", articleH.List)
	portalG.POST("/articles", articleH.Create)
	articleShareH := &handlers.ArticleShareHandler{Svc: a.articleShareSvc}
	portalG.POST("/articles/shares", articleShareH.Create)
	portalG.GET("/articles/shares", articleShareH.List)
	portalG.POST("/articles/bulk-delete", articleH.BulkDelete)
	portalG.POST("/articles/set-category", articleH.BulkSetCategory)
	portalG.GET("/articles/:id", articleH.Get)
	portalG.PUT("/articles/:id", articleH.Update)
	portalG.POST("/articles/:id/confirm-generation", articleH.ConfirmGeneration)
	portalG.POST("/articles/:id/cover", articleH.SetCover)
	portalG.POST("/articles/:id/summary", articleH.SetSummary)
	portalG.GET("/article-conversion-templates", articleH.ListArticleConversionTemplates)
	portalG.POST("/articles/:id/short-video-script/generate", articleH.GenerateShortVideoScript)
	portalG.GET("/articles/:id/short-video-script", articleH.GetShortVideoScript)
	portalG.PUT("/articles/:id/short-video-script", articleH.UpdateShortVideoScript)
	portalG.DELETE("/articles/:id", articleH.Delete)
	portalG.POST("/articles/:id/submit", articleH.Submit)
	portalG.POST("/articles/:id/approve", articleH.Approve)
	portalG.POST("/articles/:id/reject", articleH.Reject)
	portalG.POST("/articles/:id/revert", articleH.Revert)
	portalG.POST("/articles/:id/auto-inline-images", articleH.AutoInlineImages)
	portalG.GET("/articles/generation-capabilities", articleH.GenerationCapabilities)
	portalG.POST("/articles/generate", articleH.GenerateStream)
	portalG.POST("/articles/generate-async", articleH.GenerateAsync)
	portalG.POST("/articles/ai-generate-title", articleH.GenerateTitle)

	// 文章分类(用户自定义,文章生成时可选;文章集合 filter 可按分类筛)
	acatH := &handlers.ArticleCategoryHandler{Svc: a.articleCategorySvc}
	portalG.GET("/article-categories", acatH.List)
	portalG.POST("/article-categories", acatH.Create)
	portalG.PUT("/article-categories/:id", acatH.Update)
	portalG.DELETE("/article-categories/:id", acatH.Delete)

	// 批量任务
	batchH := &handlers.BatchTaskHandler{
		Selfmedia:   a.selfmediaSvc,
		Svc:         a.batchTaskSvc,
		Q:           a.queue,
		KwGroups:    a.keywordGroupSvc,
		Gen:         a.genSvc,
		Pricing:     a.pricingSvc,
		LLM:         a.llmSvc,
		Tenants:     a.tenantSvc,
		Media:       a.mediaSvc,
		Sensitive:   a.sensitiveSvc, // 敏感话术模板:入队前展开词表快照(迁移0154)
		Publish:     a.batchPublishSvc,
		Articles:    a.articleSvc,
		MediaSquare: a.mediaSquareSvc,
		Log:         a.log,
	}
	portalG.GET("/batch-tasks", batchH.List)
	portalG.POST("/batch-tasks", idempotencyGuard, batchH.Create)
	portalG.POST("/batch-tasks/bulk", idempotencyGuard, batchH.BulkCreate)
	portalG.GET("/batch-tasks/:id", batchH.Get)
	portalG.GET("/batch-tasks/:id/publish-detail", batchH.PublishDetail)
	portalG.POST("/batch-tasks/:id/cancel", batchH.Cancel)

	// 媒体广场(portal):资源浏览 / 创建投放 / 订单管理(资源同步只由平台凌晨 cron + 超管端触发,企业端不再手动同步)
	portalG.GET("/media-square/providers", mediaSquareH.PortalListProviders)
	portalG.GET("/media-square/resources", mediaSquareH.ListResources)
	portalG.GET("/media-square/facets", mediaSquareH.ResourceFacets)
	portalG.GET("/media-square/resources/:id", mediaSquareH.GetResource)
	// 投放下单属"对外发布 + 扣费"高风险写操作:认证未通过的企业禁止下单。
	// 注:CertVerifiedGate 是"按高风险 API 细粒度挂载"的业务门禁(只挡发布/投放动作),
	// 与 StorefrontGate(挂整组、控功能模块是否开通)是两层不同职责,刻意不在 group 级统一挂。
	portalG.POST("/media-square/orders", middleware.CertVerifiedGate(a.tenantSvc), idempotencyGuard, mediaSquareH.Place)
	portalG.GET("/media-square/orders", mediaSquareH.PortalListOrders)
	portalG.POST("/media-square/orders/export", mediaSquareH.PortalExportOrders)
	portalG.POST("/media-square/orders/:id/refund", mediaSquareH.PortalRefund)
	portalG.POST("/media-square/orders/:id/rewrite", mediaSquareH.PortalRewrite)
	portalG.GET("/media-square/orders/:id/rewrite", mediaSquareH.PortalRewriteList)
	portalG.POST("/media-square/orders/:id/refresh", mediaSquareH.PortalRefresh)

	// 钱包(P1):余额 / 算力值概览、流水、购买算力值(充值入口在 P2 支付接入后开放)
	walletH := &handlers.WalletHandler{Wallet: a.walletSvc, Credit: a.creditSvc, Pricing: a.pricingSvc}
	portalG.GET("/wallet", walletH.Summary)
	portalG.GET("/wallet/transactions", walletH.Transactions)
	portalG.POST("/wallet/buy-credits", walletH.BuyCredits)
	// 充值(P2):发起充值 / 查单 / 充值订单列表
	paymentH := &handlers.PaymentHandler{Svc: a.paymentSvc}
	portalG.GET("/wallet/payment-methods", paymentH.Methods)
	portalG.POST("/wallet/recharge", paymentH.Recharge)
	portalG.GET("/wallet/recharge-orders", paymentH.ListOrders)
	portalG.GET("/wallet/recharge-orders/:orderNo", paymentH.OrderStatus)
	portalG.POST("/wallet/recharge-orders/:orderNo/sync", paymentH.SyncOrder) // 「我已完成支付」主动查单兜底

	// 转化目标
	cgH := &handlers.ConversionGoalHandler{Svc: a.convGoalSvc, Knowledge: a.knowledgeSvc, LLM: a.llmSvc, Tenants: a.tenantSvc}
	portalG.GET("/conversion-goals", cgH.List)
	portalG.POST("/conversion-goals", cgH.Create)
	portalG.PUT("/conversion-goals/:id", cgH.Update)
	portalG.DELETE("/conversion-goals/:id", cgH.Delete)
	portalG.POST("/conversion-goals/bulk-delete", cgH.BulkDelete)
	portalG.POST("/conversion-goals/generate", cgH.Generate)

	// 备语料·敏感话术模板(迁移0154):生成文章时多选启用,禁用词 prompt 硬约束 + 出口确定性删除。
	sensH := &handlers.SensitivePhraseHandler{Svc: a.sensitiveSvc}
	portalG.GET("/sensitive-templates", sensH.List)
	portalG.POST("/sensitive-templates", sensH.Create)
	portalG.PUT("/sensitive-templates/:id", sensH.Update)
	portalG.DELETE("/sensitive-templates/:id", sensH.Delete)

	// 备语料·文章规则模板(迁移0155):生成参数一键预设(内置五阶段+企业自定义分类);
	// 单篇/批量/自动任务表单选模板回填。
	ruleH := &handlers.ArticleRuleHandler{Svc: a.articleRuleSvc}
	portalG.GET("/article-rule-templates", ruleH.List)
	portalG.POST("/article-rule-templates", ruleH.Create)
	portalG.PUT("/article-rule-templates/:id", ruleH.Update)
	portalG.DELETE("/article-rule-templates/:id", ruleH.Delete)
	// 自定义分类 CRUD(0163):内置五阶段之外企业自建;字典随上方 List 一并下发。
	portalG.POST("/article-rule-categories", ruleH.CreateCategory)
	portalG.PUT("/article-rule-categories/:id", ruleH.RenameCategory)
	portalG.DELETE("/article-rule-categories/:id", ruleH.DeleteCategory)

	// 通用 AI 辅助接口:基于企业资料+知识库一键产出短文案(业务线索 / 等),供多个入口复用。
	aiHelperH := &handlers.AIHelperHandler{Knowledge: a.knowledgeSvc, LLM: a.llmSvc, Tenants: a.tenantSvc}
	portalG.POST("/ai-helpers/business-hint", aiHelperH.BusinessHint)
	portalG.POST("/ai-helpers/site-copy", aiHelperH.SiteCopy)
	// readiness 仅返回"企业资料 / 知识库准备度"的业务事实(是否填了 logo / 行业 / 描述 /
	// 知识库条数等),不暴露 LLM 模型 / token 等技术细节。前端 AI 入口用它显示徽章 + 引导。
	portalG.GET("/ai-helpers/readiness", aiHelperH.Readiness)
	// site-fill-block / site-fill-list:站点编辑器整 block / 单 list 一键 AI 填充。
	// 与 site-copy(单字段)是兄弟接口,严格按 schema 输出 JSON,图片字段强制空(留给图库)。
	portalG.POST("/ai-helpers/site-fill-block", aiHelperH.SiteFillBlock)
	portalG.POST("/ai-helpers/site-fill-list", aiHelperH.SiteFillList)
	// site-schema:基于企业资料/知识库生成 schema.org 结构化数据(JSON-LD),注入 AI 官网页面 <head>。
	portalG.POST("/ai-helpers/site-schema", aiHelperH.SiteSchema)
	// site-seo:给"页面设置"的 SEO 标题 / 描述做一键 AI 生成(基于企业资料/知识库/本页可见文案)。
	portalG.POST("/ai-helpers/site-seo", aiHelperH.SiteSEO)
	// site-layout:基于企业资料/知识库 + 一句业务描述,AI 生成整页区块布局(BlockNode 数组)。
	portalG.POST("/ai-helpers/site-layout", aiHelperH.SiteLayout)
	// site-layout-hint:为「整页布局」弹窗的描述框一键起草页面目标(按当前页名 + 企业资料 + 知识库)。
	portalG.POST("/ai-helpers/site-layout-hint", aiHelperH.SiteLayoutHint)

	// 首页 KPI 概览:知识库条目 / 文章 / 累计发布
	dashH := &handlers.DashboardHandler{DB: a.db}
	portalG.GET("/dashboard/summary", dashH.Summary)
	portalG.GET("/dashboard/home-overview", dashH.HomeOverview)

	// 抖音来客只读统计：独立凭据表，不进入自媒体发布账号池。
	douyinLifeH := &handlers.DouyinLifeHandler{Svc: &douyinlife.Service{DB: a.db, Cipher: a.cipher, Browser: a.browser}}
	portalG.GET("/douyin-life/binding", douyinLifeH.Binding)
	portalG.POST("/douyin-life/cookie-import", douyinLifeH.CookieImport)
	portalG.POST("/douyin-life/login-sessions", douyinLifeH.CreateLoginSession)
	portalG.GET("/douyin-life/login-sessions/:id", douyinLifeH.GetLoginSession)
	portalG.POST("/douyin-life/login-sessions/:id/confirm", douyinLifeH.ConfirmLoginSession)
	portalG.DELETE("/douyin-life/login-sessions/:id", douyinLifeH.CancelLoginSession)
	portalG.GET("/douyin-life/login-sessions/:id/viewer", douyinLifeH.ViewerWS)
	portalG.GET("/douyin-life/overview", douyinLifeH.Overview)

	// 测效果(metric)portal 端
	metricH := &handlers.MetricHandler{
		Svc:        a.metricSvc,
		Probers:    a.metricProberFac,
		Templates:  a.metricTemplateSvc,
		Settings:   a.settingsSvc, // PDF 导出读 logo / site_name / contact_info
		Branding:   a.brandingSvc, // 代理客户报告显示代理套牌品牌(P5)
		PyResolver: a.browserEngineResolver,
		PySup:      a.pybrowserSup, // engine=python 时 ViewerWS 反代到 geo-pybrowser
		// 失败现场调试包根:pyEngine 落 <root>/metric_debug/<taskID>/<queryID>-debug.zip,超管代入下载。
		DebugBundleRoot: a.cfg.Storage.Root,
	}
	portalG.GET("/metric/platforms", metricH.ListPlatforms)
	portalG.GET("/metric/keyword-pool-size", metricH.KeywordPoolSize) // 选矩阵后返回去重词池大小(诉求5)
	portalG.GET("/metric/dashboard/summary", metricH.DashboardSummary)
	portalG.GET("/metric/dashboard/platform-trend", metricH.PlatformTrend)
	portalG.GET("/metric/dashboard/search-report", metricH.SearchReport)
	portalG.GET("/metric/dashboard/search-report/:id/voucher", metricH.SearchReportVoucher)
	portalG.GET("/metric/guided-snapshots/:id", metricH.GuidedSnapshot)
	portalG.POST("/metric/ai-prefill", metricH.AIPrefill)
	portalG.POST("/metric/tasks", metricH.CreateTask)
	portalG.GET("/metric/tasks", metricH.ListTasks)
	portalG.GET("/metric/tasks/:id", metricH.GetTask)
	portalG.PUT("/metric/tasks/:id", metricH.UpdateTask)
	portalG.DELETE("/metric/tasks/:id", metricH.DeleteTask)
	portalG.PATCH("/metric/tasks/:id/archive", metricH.ArchiveTask)
	portalG.POST("/metric/tasks/:id/generate-questions", metricH.GenerateQuestions)
	portalG.PUT("/metric/tasks/:id/questions", metricH.UpdateQuestions)
	portalG.POST("/metric/tasks/:id/start", metricH.StartTask)
	portalG.POST("/metric/login-sessions", metricH.CreateLoginSession)
	portalG.GET("/metric/login-sessions/:id", metricH.GetLoginSession)
	portalG.DELETE("/metric/login-sessions/:id", metricH.CancelLoginSession)
	// 客户在 debug modal 手动确认登录:worker 跳过自动判定直接收 cookies
	portalG.POST("/metric/login-sessions/:id/confirm", metricH.ConfirmLoginSession)
	// Phase 3:人机验证 — 客户在前端 viewer 通过后点"我已通过验证"按钮
	portalG.POST("/metric/login-sessions/:id/captcha-solved", metricH.NotifyCaptchaSolved)
	// Phase 3:人机验证 — WebSocket 双向桥(画面+输入)
	portalG.GET("/metric/login-sessions/:id/viewer", metricH.ViewerWS)
	portalG.POST("/metric/accounts/:id/browser-sessions", metricH.CreateManualBrowserSession)
	portalG.GET("/metric/browser-sessions/:id", metricH.GetManualBrowserSession)
	portalG.GET("/metric/browser-sessions/:id/viewer", metricH.ManualBrowserViewerWS)
	portalG.POST("/metric/browser-sessions/:id/save", metricH.SaveManualBrowserSession)
	portalG.DELETE("/metric/browser-sessions/:id", metricH.CloseManualBrowserSession)
	// Ask debug 中间快照:任务详情页时间线用
	portalG.GET("/metric/tasks/:id/queries/:queryID/snapshots", metricH.ListQuerySnapshots)
	// per-query LLM 单点分析:portal 详情页展示 + 重跑
	portalG.GET("/metric/tasks/:id/queries/:queryID/insight", metricH.GetQueryInsight)
	portalG.POST("/metric/tasks/:id/queries/:queryID/insight/rebuild", metricH.RebuildQueryInsight)
	// 账号保活手动检测:平台改版/cookies 过期/被风控时用户能在 portal 直接重测
	portalG.GET("/metric/accounts", metricH.ListAccounts)                  // AI 测评账号管理(R4):列表
	portalG.POST("/metric/accounts/by-cookie", metricH.AddAccountByCookie) // 粘贴 Cookie 文本添加账号(第二种添加方式)
	portalG.DELETE("/metric/accounts/:id", metricH.DeleteAccount)          // 删除测评账号
	portalG.PUT("/metric/accounts/:id/name", metricH.SetAccountName)       // 重命名测评账号
	portalG.POST("/metric/accounts/:id/check", metricH.CheckAccountHealth)
	// 当前 tenant 被分配的代理 IP 展示信息(给扫码 modal/创建任务页用)
	portalG.GET("/metric/my-proxy", metricH.MyProxy)
	// 截图:必须走鉴权 + 租户隔离的 handler,不能裸 r.Static(企业间互看截图风险)
	portalG.GET("/metric/tasks/:id/screenshots/:filename", metricH.Screenshot)
	portalG.GET("/metric/tasks/:id/queries/:queryID/debug-bundle", metricH.DownloadDebugBundle) // 失败现场调试包(超管代入)
	portalG.GET("/metric/trend", metricH.Trend)
	// PDF 报告导出:
	//   - 单任务报告 PDF(含 logo + 版权 + 频率限制)
	//   - 看板 AI 总报告 PDF(LLM 生成 markdown → chromium 渲染)
	portalG.GET("/metric/tasks/:id/export-pdf", metricH.ExportTaskPDF)
	portalG.POST("/metric/dashboard/ai-report", metricH.ExportDashboardAIReport)
	// 报告出品方品牌(品牌名 + logo,按租户归属解析):供屏幕上的任务报告 / 看板报告头部展示。
	portalG.GET("/metric/publisher-branding", metricH.PublisherBranding)
	// 自动评测:每个企业唯一一条,用 MyAutomation 单读单写
	portalG.GET("/metric/my-automation", metricH.PortalMyAutomation)
	portalG.POST("/metric/my-automation", metricH.PortalSaveTemplate)
	// 老的"列表/批量"接口暂保留,审核流程仍走 admin
	portalG.GET("/metric/automation-templates", metricH.PortalListTemplates)
	portalG.PATCH("/metric/automation-templates/:id/enabled", metricH.PortalSetTemplateEnabled)
	portalG.DELETE("/metric/automation-templates/:id", metricH.PortalDeleteTemplate)

	// 打码 vendor(验证码识别):配置存【系统设置】(超管在后台「打码」分类运行时可改,5s 生效),
	// 不再进 config.yaml。provider.Current 每次读当前设置返回可用 vendor(未启用/未配 token → nil,
	// 发文遇验证码回落人工兜底)。
	captchaProvider := newCaptchaVendorProvider(a.settingsSvc)

	// 自媒体发文(铺矩阵·自媒体账号管理)portal 端:账号登录/管理 + 选文发布 + 实时观看。
	// 每个 handler 内部按 selfmedia_enabled 门控(关闭时 403,前端菜单也隐藏)。
	selfmediaH := &handlers.SelfMediaHandler{
		Svc:        a.selfmediaSvc,
		Tenants:    a.tenantSvc,
		Articles:   a.articleSvc,
		ImageJob:   a.imageJobSvc, // 配图就绪硬门禁(R13)
		PyResolver: a.browserEngineResolver,
		PySup:      a.pybrowserSup, // engine=python 时 LoginViewerWS 反代到 geo-pybrowser
		// 失败调试包根 = storage 根(Python 落 <root>/selfmedia_debug/…,与 PySupervisor.StorageDir 同源)。
		DebugBundleRoot: a.cfg.Storage.Root,
		// 打码 vendor(读系统设置;nil=未启用/未配 token,遇码回落人工)。供内部端点 CaptchaSolve。
		CaptchaVendor: captchaProvider.Current,
	}
	adminG.GET("/selfmedia/orphan-account-guards", selfmediaH.AdminListOrphanAccountGuards)
	adminG.POST("/selfmedia/orphan-account-guards/:id/clear", selfmediaH.AdminClearOrphanAccountGuard)
	adminG.POST("/selfmedia/records/:id/confirm-received", selfmediaH.AdminConfirmUnknownReceipt)
	adminG.GET("/selfmedia/records/:id/supplement-desktop-receipt", selfmediaH.AdminDesktopReceiptSupplementCandidate)
	adminG.POST("/selfmedia/records/:id/supplement-desktop-receipt", selfmediaH.AdminSupplementDesktopReceipt)
	adminG.POST("/selfmedia/records/:id/revoke-auto-verification", selfmediaH.AdminRevokeAutomaticVerification)
	adminG.GET("/selfmedia/desktop-acceptance", selfmediaH.AdminListDesktopAcceptance)
	adminG.GET("/selfmedia/desktop-acceptance/:code/history", selfmediaH.AdminDesktopAcceptanceHistory)
	adminG.PUT("/selfmedia/desktop-acceptance/:code", selfmediaH.AdminSetDesktopAcceptance)
	adminG.GET("/selfmedia/desktop-auto-approval", selfmediaH.AdminListDesktopAutoApproval)
	adminG.GET("/selfmedia/desktop-auto-approval/:code/history", selfmediaH.AdminDesktopAutoApprovalHistory)
	adminG.PUT("/selfmedia/desktop-auto-approval/:code", selfmediaH.AdminSetDesktopAutoApproval)
	adminG.POST("/selfmedia/desktop-auto-approval/:code/confirm-canary", selfmediaH.AdminConfirmDesktopAutoCanary)
	portalG.GET("/selfmedia/platforms", selfmediaH.ListPlatforms)
	portalG.GET("/selfmedia/accounts", selfmediaH.ListAccounts)
	portalG.POST("/selfmedia/accounts/by-cookie", selfmediaH.AddAccountByCookie) // 粘贴 Cookie 文本添加账号(第二种添加方式)
	portalG.DELETE("/selfmedia/accounts/:id", selfmediaH.DeleteAccount)
	portalG.POST("/selfmedia/accounts/:id/check", selfmediaH.CheckAccountHealth)
	portalG.PUT("/selfmedia/accounts/:id/daily-limit", selfmediaH.SetAccountDailyLimit)           // 每日发布上限(企业自设)
	portalG.PUT("/selfmedia/accounts/:id/name", selfmediaH.SetAccountName)                        // 改账号备注名(企业自设)
	portalG.PUT("/selfmedia/accounts/:id/publish-config", selfmediaH.SetAccountPublishConfig)     // 板块/频道/分类等非敏感发布参数
	portalG.GET("/selfmedia/accounts/:id/config-options", selfmediaH.GetAccountConfigOptions)     // 平台动态分类/地区等选项
	portalG.POST("/selfmedia/accounts/:id/dry-run", selfmediaH.DryRunAccountPublish)              // 真站填表并停在最终提交前
	portalG.GET("/selfmedia/dry-run-inspections/:id/viewer", selfmediaH.DryRunInspectionViewerWS) // 本地只读发布前查看
	portalG.DELETE("/selfmedia/dry-run-inspections/:id", selfmediaH.CloseDryRunInspection)
	portalG.POST("/selfmedia/accounts/:id/acceptance-publish", selfmediaH.AcceptancePublishAccount) // 待开放平台单次真发验收
	portalG.POST("/selfmedia/accounts/:id/browser-sessions", selfmediaH.CreateManualBrowserSession)
	portalG.GET("/selfmedia/browser-sessions/:id", selfmediaH.GetManualBrowserSession)
	portalG.GET("/selfmedia/browser-sessions/:id/viewer", selfmediaH.ManualBrowserViewerWS)
	portalG.POST("/selfmedia/browser-sessions/:id/save", selfmediaH.SaveManualBrowserSession)
	portalG.DELETE("/selfmedia/browser-sessions/:id", selfmediaH.CloseManualBrowserSession)
	portalG.POST("/selfmedia/login-sessions", selfmediaH.CreateLoginSession)
	portalG.GET("/selfmedia/login-sessions/:id", selfmediaH.GetLoginSession)
	portalG.POST("/selfmedia/login-sessions/:id/confirm", selfmediaH.ConfirmLoginSession)
	portalG.DELETE("/selfmedia/login-sessions/:id", selfmediaH.CancelLoginSession)
	portalG.GET("/selfmedia/login-sessions/:id/viewer", selfmediaH.LoginViewerWS) // 实时浏览器(自助登录)
	portalG.POST("/selfmedia/dispatch", idempotencyGuard, selfmediaH.Dispatch)
	portalG.GET("/selfmedia/settings", selfmediaH.GetSettings)    // 读发布设置(文章去重模式)
	portalG.PUT("/selfmedia/settings", selfmediaH.UpdateSettings) // 改发布设置(客户自助)
	portalG.GET("/selfmedia/records", selfmediaH.ListRecords)
	portalG.POST("/selfmedia/records/cancel-pending", selfmediaH.CancelPending)  // 批量停止排队中的发布任务
	portalG.POST("/selfmedia/records/batch-delete", selfmediaH.BatchDelete)      // 多选批量删除/中断
	portalG.POST("/selfmedia/records/delete-failed", selfmediaH.DeleteAllFailed) // 一键删除全部失败记录
	portalG.GET("/selfmedia/records/:id", selfmediaH.GetRecord)
	portalG.GET("/selfmedia/records/:id/debug-bundle", selfmediaH.DownloadDebugBundle) // 失败现场调试包(仅超管代入,zip 下载)
	portalG.POST("/selfmedia/records/:id/retry", selfmediaH.RetryRecord)
	portalG.POST("/selfmedia/records/:id/intervention/pause", selfmediaH.PauseRecordIntervention)
	portalG.POST("/selfmedia/records/:id/intervention/resume", selfmediaH.ResumeRecordIntervention)
	portalG.POST("/selfmedia/records/:id/manual-review", selfmediaH.ManualReviewRecord)
	portalG.POST("/selfmedia/records/:id/manual-retry", selfmediaH.ManualRetryRecord)
	portalG.POST("/selfmedia/records/:id/pre-submit-review", selfmediaH.ReviewDesktopPreSubmit)
	portalG.POST("/selfmedia/records/:id/pre-submit-retry", selfmediaH.RetryDesktopPreSubmit)
	portalG.GET("/selfmedia/records/:id/pre-submit-recovery", selfmediaH.DesktopPreSubmitRecovery)
	portalG.PATCH("/selfmedia/records/:id/execution-channel", selfmediaH.ChangeExecutionChannel)
	portalG.DELETE("/selfmedia/records/:id", selfmediaH.DeleteRecord) // 删除排队中 / 失败记录
	portalG.GET("/selfmedia/records/:id/viewer", selfmediaH.RecordViewerWS)

	// 自定义站点(铺矩阵·自定义站点,迁移0169)portal 端:站点配置 CRUD + 测试连接/测试稿 + 选文发布 + 发布记录。
	// 每个 handler 内部按 custom_site_enabled 门控(关闭时 403,前端菜单也隐藏)。
	customsiteH := &handlers.CustomSiteHandler{Svc: a.customsiteSvc, Tenants: a.tenantSvc}
	portalG.GET("/customsite/sites", customsiteH.List)
	portalG.GET("/customsite/cluster/choices", customsiteH.ClusterChoices)
	portalG.PUT("/customsite/cluster/preferences", customsiteH.ClusterPreferences)
	portalG.POST("/customsite/sites", customsiteH.Save)
	portalG.PUT("/customsite/sites/:id", customsiteH.Save)
	portalG.DELETE("/customsite/sites/:id", customsiteH.Delete)
	portalG.PATCH("/customsite/sites/:id/enabled", customsiteH.SetEnabled)
	portalG.POST("/customsite/sites/:id/test", customsiteH.Test)                 // 测试连接(WP 验证凭据+拉分类 / webhook 签名 ping / CMS 插件 ping+拉栏目)
	portalG.POST("/customsite/sites/:id/test-publish", customsiteH.TestPublish)  // 发测试稿(WP/CMS 强制存草稿)
	portalG.GET("/customsite/sites/:id/plugin", customsiteH.Plugin)              // 下载 CMS 接入插件(pbootcms/eyoucms,注入站点通信密钥)
	portalG.POST("/customsite/dispatch", idempotencyGuard, customsiteH.Dispatch) // 选文发布(免审免费,对账循环异步直发)
	portalG.GET("/customsite/article-links", customsiteH.ArticleLinks)
	portalG.GET("/customsite/records", customsiteH.ListRecords)            // 发布记录(独立于 selfmedia 列表)
	portalG.POST("/customsite/records/:id/retry", customsiteH.RetryRecord) // 失败重发

	// 内部端点:geo-pybrowser → geo-server 发文进度回调(Bearer=supervisor token,回环;不过 portal JWT/TenantGate)。
	r.POST("/internal/selfmedia/publish-progress", selfmediaH.PublishProgress)
	// 内部端点:geo-pybrowser → geo-server 验证码识别(Bearer=supervisor token,回环;同上不过 portal JWT)。
	// Python 执行器中途 POST 验证码图 → 拿回坐标/角度/距离 → 自行点击/拖拽。未启用打码时返 503 回落人工。
	r.POST("/internal/selfmedia/captcha/solve", selfmediaH.CaptchaSolve)
	// 同一服务商配置供测评执行器使用；旧发文路径保持兼容。
	r.POST("/internal/captcha/vendor-solve", selfmediaH.CaptchaSolve)
	// 内部端点:geo-pybrowser → geo-server 验证码「视觉识别」(Bearer=supervisor token,回环)。
	// 撞到「按描述多选」九宫格(字节 semantic_reasoning 等)→ POST 整块九宫格图 + 描述 → 勾了「验证码识别」
	// 的多模态模型判哪些格子匹配 → 返回格子序号;点选/拖拽由 Python 自行执行。未配识别模型返 503 回落人工。
	captchaVisionH := &handlers.CaptchaVisionHandler{PySup: a.pybrowserSup, LLM: a.llmSvc}
	r.POST("/internal/captcha/vision-solve", captchaVisionH.SolveGrid)

	// 一个轻量探测接口,前端进 /sites 前用它判断功能是否开通(挂在 gate 之外,关闭时也能查)
	portalG.GET("/me/storefront-status", func(c *gin.Context) {
		cl := middleware.MustClaims(c)
		cnameTarget := ""
		if a.settingsSvc != nil {
			cnameTarget = strings.TrimSpace(a.settingsSvc.String(systemsettings.CatGeneral, systemsettings.KeyStorefrontCNAMETarget))
		}
		o, err := a.tenantSvc.Get(cl.TenantID)
		if err != nil || o == nil {
			c.JSON(http.StatusOK, gin.H{"enabled": false, "cname_target": cnameTarget})
			return
		}
		c.JSON(http.StatusOK, gin.H{
			"enabled":      o.StorefrontEnabled == 1,
			"cname_target": cnameTarget,
		})
	})

	// 企业 AI 官网(站点 / 页面 / 主题 / 文章集合)portal CRUD
	// 整组挂 StorefrontGate:超管在 admin 关闭企业的 storefront_enabled 时,这一组全部返 403。
	storefrontGroup := portalG.Group("", middleware.StorefrontGate(a.tenantSvc))
	// 注意 Renderer 字段需要 SiteRenderHandler 实例,但它在下面才创建。
	// 这里先建一个引用,等创建完 SiteRenderHandler 后再回填(Go 闭包技巧 / 用指针字段)。
	// 既然 SiteRenderHandler 也是 a 的字段会再创建,这里 inline 实例化:
	siteRenderForPreview := &handlers.SiteRenderHandler{
		Site: a.siteSvc, Tenants: a.tenantSvc, Articles: a.articleSvc, Chat: a.chatSvc,
		Engine: a.siteRenderEngine,
	}
	siteH := &handlers.SiteHandler{
		Svc: a.siteSvc, Tenants: a.tenantSvc, LLM: a.llmSvc,
		Engine: a.siteRenderEngine, Renderer: siteRenderForPreview,
	}
	storefrontGroup.GET("/sites", siteH.List)
	storefrontGroup.POST("/sites", siteH.Create)
	storefrontGroup.POST("/sites/:id/preview-page", siteH.PreviewPage)
	storefrontGroup.POST("/sites/ai-generate", siteH.AIGenerate)
	storefrontGroup.GET("/site-templates", siteH.ListTemplates)
	storefrontGroup.GET("/block-schemas", siteH.ListBlockSchemas)
	// 官网上线属"对外发布":认证未通过的企业禁止 publish(可继续编辑草稿/预览)。
	storefrontGroup.POST("/sites/:id/publish", middleware.CertVerifiedGate(a.tenantSvc), siteH.Publish)
	storefrontGroup.POST("/sites/:id/unpublish", siteH.Unpublish)
	domainH := &handlers.SiteDomainHandler{
		Sites:           a.siteSvc,
		PrimaryHosts:    primaryHosts,
		LiveCNAMETarget: a.liveCNAMETarget, // 一键配置/改靶点零重启即对企业官网域名校验生效
		CertDir:         a.cfg.Site.CustomCertsDir,
	}
	storefrontGroup.POST("/sites/:id/verify-domain", domainH.Verify)
	// 自有域名 HTTPS 证书签发状态 + 预计签发时间(前端轮询展示)。
	storefrontGroup.GET("/sites/:id/tls-status", domainH.TLSStatus)
	storefrontGroup.GET("/sites/:id", siteH.Get)
	storefrontGroup.PUT("/sites/:id", siteH.Update)
	// PATCH settings:支持部分更新风格 / 文章布局等子字段,不覆盖其他 settings 内容
	storefrontGroup.PATCH("/sites/:id/settings", siteH.PatchSettings)
	// 单站点结构下,企业不可删除自己的官网,只能 unpublish 暂停。
	// DELETE 路由仅保留在 service 层供未来超管运维场景调用,portal 不暴露。
	storefrontGroup.GET("/sites/:id/pages", siteH.ListPages)
	storefrontGroup.POST("/sites/:id/pages", siteH.CreatePage)
	storefrontGroup.GET("/sites/:id/pages/:page_id", siteH.GetPage)
	storefrontGroup.PUT("/sites/:id/pages/:page_id", siteH.UpdatePage)
	storefrontGroup.DELETE("/sites/:id/pages/:page_id", siteH.DeletePage)
	storefrontGroup.GET("/sites/:id/collections", siteH.ListCollections)
	storefrontGroup.POST("/sites/:id/collections", siteH.CreateCollection)
	storefrontGroup.PUT("/collections/:cid", siteH.UpdateCollection)
	storefrontGroup.DELETE("/collections/:cid", siteH.DeleteCollection)
	storefrontGroup.GET("/themes", siteH.ListThemes)

	leadH := &handlers.LeadHandler{Svc: a.leadSvc, Site: a.siteSvc}
	storefrontGroup.GET("/leads", leadH.PortalList)
	storefrontGroup.GET("/leads/:id", leadH.PortalGet)
	storefrontGroup.PATCH("/leads/:id", leadH.PortalUpdate)

	portalChatH := &handlers.ChatHandler{
		Chat: a.chatSvc, Sites: a.siteSvc, Tenants: a.tenantSvc,
		Knowledge: a.knowledgeSvc, LLM: a.llmSvc, Leads: a.leadSvc,
	}
	storefrontGroup.GET("/sites/:id/chat-settings", portalChatH.PortalGetSettings)
	storefrontGroup.PUT("/sites/:id/chat-settings", portalChatH.PortalSaveSettings)
	storefrontGroup.POST("/sites/:id/chat-settings/generate-presets", portalChatH.PortalGeneratePresets)
	// AI 客服头像安全上传:复用 LogoUploadHandler(内容嗅探+重编码净化+禁SVG+随机名),落 uploads/chat/ 子目录、
	// 返回 URL 由前端写回 chat_settings.agent_avatar_url;【不入图库】——客服头像是品牌资产,且会展示在白标公开
	// widget 上,安全要求与 logo 同级,不污染 AI 生图图库。路由带 :id 仅为与同组 chat-settings 路由对齐,
	// handler 按 claims 的 tenant 隔离落盘,不读 :id(单 site 结构,租户级隔离已足够)。
	chatAvatarUploadH := &handlers.LogoUploadHandler{UploadsDir: a.uploadsDir, PublicBase: "/uploads", SubDir: "chat"}
	storefrontGroup.POST("/sites/:id/chat-settings/avatar", chatAvatarUploadH.Upload)
	storefrontGroup.GET("/chat-sessions", portalChatH.PortalListSessions)
	storefrontGroup.GET("/chat-sessions/:sid/messages", portalChatH.PortalSessionMessages)

	// 关键词矩阵:词组(可拓词) + 覆盖目标(发布累计)
	kgH := &handlers.KeywordGroupHandler{Svc: a.keywordGroupSvc, Knowledge: a.knowledgeSvc, LLM: a.llmSvc, Tenants: a.tenantSvc}
	portalG.GET("/keyword-groups", kgH.List)
	portalG.POST("/keyword-groups", kgH.Create)
	portalG.GET("/keyword-groups/:id", kgH.Get)
	portalG.PUT("/keyword-groups/:id", kgH.Update)
	portalG.DELETE("/keyword-groups/:id", kgH.Delete)
	portalG.POST("/keyword-groups/bulk-delete", kgH.BulkDelete)
	portalG.POST("/keyword-groups/:id/expand", kgH.Expand)
	portalG.POST("/keyword-groups/:id/refresh-expand", kgH.RefreshExpand)
	portalG.GET("/keyword-groups/:id/expand-status", kgH.ExpandStatus)
	portalG.POST("/keyword-groups/ai-generate", kgH.Generate)

	ktH := &handlers.KeywordTargetHandler{Svc: a.keywordTargetSvc, Knowledge: a.knowledgeSvc, LLM: a.llmSvc, Tenants: a.tenantSvc}
	portalG.GET("/keyword-targets", ktH.List)
	portalG.POST("/keyword-targets", ktH.Create)
	portalG.POST("/keyword-targets/batch", ktH.BatchCreate)
	portalG.PUT("/keyword-targets/:id", ktH.Update)
	portalG.DELETE("/keyword-targets/:id", ktH.Delete)
	portalG.POST("/keyword-targets/bulk-delete", ktH.BulkDelete)
	portalG.POST("/keyword-targets/generate", ktH.Generate)

	// 自动任务模板 portal
	portalG.GET("/automation-templates", autoH.PortalList)
	portalG.GET("/automation-templates/:id/artifacts", autoH.PortalArtifacts)
	portalG.GET("/automation-templates/:id/runs", autoH.PortalRuns)    // 运行历史(失败可见,迁移0178)
	portalG.POST("/automation-templates/:id/run", autoH.PortalTrigger) // 手动触发(org_admin;与cron同一Claim→Run链)
	portalG.POST("/automation-templates", autoH.PortalSave)
	portalG.PUT("/automation-templates/:id", autoH.PortalSave)
	portalG.PATCH("/automation-templates/:id/enabled", autoH.PortalSetEnabled)
	portalG.DELETE("/automation-templates/:id", autoH.PortalDelete)
	portalG.POST("/automation-templates/bulk-delete", autoH.PortalBulkDelete)
	portalG.POST("/automation-templates/bulk-enabled", autoH.PortalBulkSetEnabled)
	portalG.POST("/automation-templates/bulk-run", autoH.PortalBulkTrigger)

	// 图库(仅图片)
	mediaH := &handlers.MediaHandler{
		Svc:        a.mediaSvc,
		Categories: a.imageCategorySvc,
		UploadsDir: a.uploadsDir,
		PublicBase: "/uploads",
		LLM:        a.llmSvc,       // 多模态图片标注
		SiteBase:   a.cfg.Site.URL, // 把图片相对 URL 绝对化交多模态模型读取
		Pricing:    a.pricingSvc,   // 图片标注计费(按 image 动作)
		Tenants:    a.tenantSvc,    // 读「上传后自动标注」开关
		Embedding:  a.embeddingSvc, // 标注后算语义向量(R8 智能选图)
	}
	portalG.GET("/gallery", mediaH.List)
	portalG.POST("/gallery/upload", mediaH.Upload)
	portalG.POST("/gallery/register-url", mediaH.RegisterURL)
	portalG.PATCH("/gallery/:id/name", mediaH.Rename)
	portalG.POST("/gallery/:id/annotate", mediaH.Annotate)                // 多模态自动标注(可重复=重标注)
	portalG.PUT("/gallery/:id/annotation", mediaH.SetAnnotation)          // 人工保存/二次修改标注
	portalG.PUT("/gallery/auto-annotate", mediaH.SetAutoAnnotate)         // 上传后自动标注开关(企业自助)
	portalG.POST("/gallery/rebuild-embeddings", mediaH.RebuildEmbeddings) // 重建智能选图向量(可按分类,未标注图计费)
	portalG.DELETE("/gallery/:id", mediaH.Delete)
	portalG.POST("/gallery/bulk-delete", mediaH.BulkDelete)
	portalG.POST("/gallery/move-category", mediaH.MoveCategory)

	// 图库分类 CRUD(默认分类虚拟桶 category_id=0 不入表)。
	imgCatH := &handlers.ImageCategoryHandler{Svc: a.imageCategorySvc, Media: a.mediaSvc}
	portalG.GET("/image-categories", imgCatH.List)
	portalG.POST("/image-categories", imgCatH.Create)
	portalG.PUT("/image-categories/:id", imgCatH.Update)
	portalG.DELETE("/image-categories/:id", imgCatH.Delete)

	// 知识库分类 CRUD(默认分类虚拟桶 category_id=0 不入表;同图库分类模式)。
	knowledgeCatH := &handlers.KnowledgeCategoryHandler{Svc: a.knowledgeCategorySvc}
	portalG.GET("/knowledge-categories", knowledgeCatH.List)
	portalG.POST("/knowledge-categories", knowledgeCatH.Create)
	portalG.PUT("/knowledge-categories/:id", knowledgeCatH.Update)
	portalG.DELETE("/knowledge-categories/:id", knowledgeCatH.Delete)

	// AI 生图任务(异步):前端 POST 提交立即返回 job_id,GET 轮询状态。
	// 老的同步 /gallery/ai-image 已删除,30s axios timeout vs 10min 生图的
	// 不一致问题彻底消除。
	imageJobH := &handlers.ImageJobHandler{Svc: a.imageJobSvc, Tenants: a.tenantSvc}
	portalG.POST("/gallery/ai-image-jobs", imageJobH.Submit)
	portalG.GET("/gallery/ai-image-jobs", imageJobH.List)
	portalG.GET("/gallery/ai-image-jobs/:id", imageJobH.Get)
	portalG.POST("/gallery/ai-image-jobs/:id/cancel", imageJobH.Cancel)
	portalG.GET("/articles/image-status", imageJobH.ArticleImageStatus) // 批量配图就绪状态(R13 发布门禁)

	// 静态文件:把 storage/uploads 暴露为 /uploads(只读)。
	// 加 X-Content-Type-Options: nosniff,杜绝浏览器把上传文件按内容猜测为可执行类型
	// (如 SVG/HTML)而内联渲染导致存储型 XSS。
	if a.uploadsDir != "" {
		up := r.Group("/uploads", func(c *gin.Context) {
			c.Header("X-Content-Type-Options", "nosniff")
		})
		up.Static("/", a.uploadsDir)
	}

	// 临时文章分享页公开访问；token 是唯一访问凭证。
	r.GET("/article-share/:token", articleShareH.Preview)

	// 企业 AI 官网 SSR 渲染(对外公开,完全公开访问)
	siteRenderH := &handlers.SiteRenderHandler{
		Site:       a.siteSvc,
		Tenants:    a.tenantSvc,
		Articles:   a.articleSvc,
		Chat:       a.chatSvc,
		Engine:     a.siteRenderEngine,
		UploadsDir: a.uploadsDir,
		Settings:   a.settingsSvc, // 页脚平台默认备案
		Branding:   a.brandingSvc, // 页脚代理自有域名备案解析
	}
	// 站点资产 /s/{slug}/_assets/* 不能单独注册,gin 不允许同一 :slug 节点下挂 *sub_path 与命名子树,
	// 会启动报 panic。所以 Render handler 内部按 sub_path 前缀匹配 "/_assets/" 自行分发到 serveAsset。
	// 自定义域名场景下中间件清空 routeBase 后,/_assets/... 由其它路由组承担(后续 cname 适配时加)。
	r.GET("/s/:slug", siteRenderH.Render)           // 站点根 = /
	r.GET("/s/:slug/*sub_path", siteRenderH.Render) // 子路径,含 /_assets/* / /articles/* / sitemap 等

	// AI 客服 widget.js 静态资源
	r.GET("/widget.js", func(c *gin.Context) {
		c.Header("Content-Type", "application/javascript; charset=utf-8")
		c.Header("Cache-Control", "public, max-age=300")
		_, _ = c.Writer.Write(siterender.WidgetJS())
	})

	// 公安备案官方警徽图标(自托管,顶层路由对平台主域与企业自有域名 SSR 页脚均生效)。
	r.GET("/ghs.png", func(c *gin.Context) {
		c.Header("Content-Type", "image/png")
		c.Header("Cache-Control", "public, max-age=86400")
		_, _ = c.Writer.Write(siterender.GhsPNG())
	})

	// Leaflet 地图静态资源(自托管,「联系方式 + 地图」区块的 OSM 地图用;顶层路由对平台主域与企业自有域名 SSR 均生效)。
	r.GET("/leaflet.js", func(c *gin.Context) {
		c.Header("Content-Type", "application/javascript; charset=utf-8")
		c.Header("Cache-Control", "public, max-age=86400")
		_, _ = c.Writer.Write(siterender.LeafletJS())
	})
	r.GET("/leaflet.css", func(c *gin.Context) {
		c.Header("Content-Type", "text/css; charset=utf-8")
		c.Header("Cache-Control", "public, max-age=86400")
		_, _ = c.Writer.Write(siterender.LeafletCSS())
	})
	r.GET("/cmap.js", func(c *gin.Context) {
		c.Header("Content-Type", "application/javascript; charset=utf-8")
		c.Header("Cache-Control", "public, max-age=300")
		_, _ = c.Writer.Write(siterender.CmapJS())
	})

	// ── /api/v1/agent/* ── 代理(agent_admin / agent_user),走 agent SPA。
	agentMW := []gin.HandlerFunc{
		middleware.Auth(middleware.AuthConfig{
			Svc:        a.authSvc,
			CookieName: middleware.CookieAgent,
			AllowRoles: []jwt.Role{jwt.RoleAgentAdmin, jwt.RoleAgentUser},
		}),
		middleware.TenantGate(a.tenantSvc, "agent"),
		middleware.AgentAudit(a.auditSvc), // 审计:成功的写请求异步落库
	}
	if isNode {
		// 独立部署节点不部署 agent-web,也没有「中心代理控制台」语义:节点运营者用 node 版 admin-web 管理本地客户,
		// 节点上根本不存在 agent_admin/agent_user 登录。故 /api/v1/agent/* 在节点上一律 404,收紧攻击面、
		// 杜绝误调中心代理接口。前置为第一个中间件,先于鉴权直接拦截(与「中心专属路由在节点不注册→404」表现一致)。
		agentMW = append([]gin.HandlerFunc{func(c *gin.Context) {
			c.AbortWithStatusJSON(http.StatusNotFound, gin.H{"error": "not found"})
		}}, agentMW...)
	}
	agentG := r.Group("/api/v1/agent", agentMW...)
	agentG.GET("/me", authH.AgentMe)
	b2bAgent := agentG.Group("/b2b-shop")
	b2bAgent.GET("/config", b2bHandler.AgentConfig)
	b2bAgent.PUT("/config", b2bHandler.AgentConfig)
	b2bAgent.GET("/orders", b2bHandler.Orders("agent"))
	// 微信公众号(运营学堂)代理号:配置 + 菜单 + 自动回复 + 推送规则 + 关注者(旗下企业客户扫码绑定)。
	// 整组挂「商学院·公众号推送渠道」能力位守卫(迁移0161,超管逐代理授权,默认不开放):未授权一律 403,
	// 与代理端隐藏「推送渠道」配置标签同口径,防直连 API 绕过前端隐藏(同 geo_checkup 的接口门禁姿态)。
	agentMpG := agentG.Group("/wechat-mp", func(c *gin.Context) {
		cl := middleware.MustClaims(c)
		if !a.tenantSvc.WechatMpAgentEnabled(cl.TenantID) {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
				"error": "商学院公众号推送渠道未对本代理开通,请联系平台开通", "code": "wechat_mp_disabled",
			})
			return
		}
		c.Next()
	})
	agentMpG.GET("", wechatMpH.AgentGet)
	agentMpG.PUT("", wechatMpH.AgentSave)
	agentMpG.GET("/followers", wechatMpH.AgentFollowers)
	agentMpG.GET("/menu", wechatMpH.AgentGetMenu)
	agentMpG.PUT("/menu", wechatMpH.AgentSaveMenu)
	agentMpG.POST("/menu/publish", wechatMpH.AgentPublishMenu)
	agentMpG.POST("/menu/pull", wechatMpH.AgentPullMenu)
	agentMpG.DELETE("/menu", wechatMpH.AgentDeleteMenu)
	agentMpG.GET("/auto-replies", wechatMpH.AgentListAutoReplies)
	agentMpG.PUT("/auto-replies", wechatMpH.AgentSaveAutoReply)
	agentMpG.DELETE("/auto-replies/:id", wechatMpH.AgentDeleteAutoReply)
	agentMpG.GET("/push-rules", wechatMpH.AgentListPushRules)
	agentMpG.PUT("/push-rules", wechatMpH.AgentSavePushRule)
	agentMpG.GET("/templates", wechatMpH.AgentListTemplates)

	// 公告:代理管理(给自己客户发,own_customers)+ 代理端展示(超管发给代理的公告)。
	agentG.GET("/announcements", announceH.AgentList)
	agentG.POST("/announcements", announceH.AgentCreate)
	agentG.PUT("/announcements/:id", announceH.AgentUpdate)
	agentG.DELETE("/announcements/:id", announceH.AgentDelete)
	// 批量操作(删除/上下架/置顶)
	agentG.POST("/announcements/batch-delete", announceH.AgentBulkDelete)
	agentG.POST("/announcements/batch-status", announceH.AgentBulkStatus)
	agentG.POST("/announcements/batch-pinned", announceH.AgentBulkPinned)
	agentG.GET("/announcement-inbox", announceH.AgentInbox)
	agentG.POST("/announcement-inbox/:id/popped", announceH.MarkPopped)
	agentG.POST("/announcement-inbox/:id/dismiss", announceH.Dismiss)

	// 中心代理「提示词模板中心」(0160,对齐节点代理):自建模板 CRUD + AI 生成 + 平台模板只读浏览。
	// 自建模板存 tenant_id=0 + owner_agent_id=代理id,仅该代理名下企业的模板中心可见/可拉取。
	agentG.GET("/prompts", promptH.AgentList)
	agentG.GET("/prompts/marketplace", promptH.AgentMarketplaceList)
	agentG.GET("/prompts/marketplace-categories", promptH.AgentMarketplaceCategories)
	agentG.POST("/prompts", promptH.AgentCreate)
	agentG.POST("/prompts/ai-generate", promptH.AgentAIGenerate)
	agentG.POST("/prompts/:id/pull", promptH.AgentPull) // 拉取平台模板为本代理锁定副本(对齐节点「从中心拉取」)
	agentG.PUT("/prompts/:id", promptH.AgentUpdate)
	agentG.PATCH("/prompts/:id/enabled", promptH.AgentSetEnabled)
	agentG.DELETE("/prompts/:id", promptH.AgentDelete)
	// 提示词模板分类字典(0170,中心代理作用域)。
	agentG.GET("/prompt-categories", promptH.AgentListCategories)
	agentG.POST("/prompt-categories", promptH.AgentCreateCategory)
	agentG.PUT("/prompt-categories/:id", promptH.AgentRenameCategory)
	agentG.DELETE("/prompt-categories/:id", promptH.AgentDeleteCategory)

	agentH := &handlers.AgentHandler{
		PromptCenter: a.promptSvc.IsCenter(),
		Tenants:      a.tenantSvc, Users: a.userSvc,
		Wallet: a.walletSvc, Credit: a.creditSvc, Pricing: a.pricingSvc,
		Knowledge:   a.knowledgeSvc, // 为旗下企业重建知识库向量
		Branding:    a.brandingSvc,  // 看板分享链接:本代理白标域名优先
		SiteBaseURL: a.cfg.Site.URL, // 看板分享链接默认 host
		Fab:         dashFab,        // 看板真假参半授权门禁:本代理未授权则其客户只能纯真(设比例拒+前端隐藏)
		Metric:      a.metricSvc,    // 看板真假对照后台透明视图(诉求2)
	}
	agentG.GET("/customers", agentH.ListCustomers)
	agentG.POST("/customers", agentH.CreateCustomer)
	agentG.GET("/customers/:id", agentH.GetCustomer)
	agentG.POST("/customers/:id/cert/review", agentH.ReviewCustomerCert)
	agentG.PATCH("/customers/:id/storefront", agentH.SetCustomerStorefront)
	agentG.PATCH("/customers/:id/metric", agentH.SetCustomerMetric)
	agentG.PATCH("/customers/:id/image-gen", agentH.SetCustomerImageGen)                         // AI 生图:代理对旗下客户开/关(默认关闭)
	agentG.GET("/llm-models", modelH.ListModels)                                                 // 平台可选 LLM 模型(代理为客户设置)
	agentG.PATCH("/customers/:id/llm-model", agentH.SetCustomerLLMProvider)                      // 代理为旗下客户设置选用的 LLM 模型
	agentG.PATCH("/customers/:id/selfmedia", agentH.SetCustomerSelfmedia)                        // 自媒体发文:代理(须有能力)对旗下客户开/关
	agentG.PATCH("/customers/:id/custom-site", agentH.SetCustomerCustomSite)                     // 自定义站点:代理(须有能力)对旗下客户开/关(迁移0169)
	agentG.PATCH("/customers/:id/recharge", agentH.SetCustomerRecharge)                          // 充值下单开关:代理逐客户开/关(R5)
	agentG.PATCH("/customers/:id/credit-exchange", agentH.SetCustomerCreditExchange)             // 余额兑换算力开关:代理逐客户开/关(R5)
	agentG.GET("/customers/:id/dashboard", agentH.GetCustomerDashboard)                          // 企业AI数据看板:开关/比例/分享链接
	agentG.PATCH("/customers/:id/dashboard", agentH.SetCustomerDashboard)                        // 开关(开启生成分享链接)
	agentG.PATCH("/customers/:id/dashboard-ratio", agentH.SetCustomerDashboardRatio)             // 真假数据百分比
	agentG.GET("/customers/:id/dashboard-transparency", agentH.GetCustomerDashboardTransparency) // 真假对照后台透明视图(诉求2)
	agentG.PATCH("/customers/:id/article-review", agentH.SetCustomerArticleReview)
	agentG.PATCH("/customers/:id/automation-review", agentH.SetCustomerAutomationReview)
	// 代理对本名下企业的全生命周期管理:编辑资料 / 启停 / 重置管理员密码
	agentG.PUT("/customers/:id", agentH.UpdateCustomer)
	agentG.PATCH("/customers/:id/status", agentH.SetCustomerStatus)
	agentG.POST("/customers/:id/extend", agentH.ExtendCustomer) // 代理调整旗下企业服务期(天/月/季/年 ±)
	agentG.POST("/customers/:id/reset-password", agentH.ResetCustomerAdminPassword)
	// 代理「代入企业」:以企业 portal 身份进入协助排查(归属护栏 + 复用超管同机制,记审计)
	agentG.POST("/customers/:id/impersonate", impH.DoCustomer)
	// 代理为旗下企业重建知识库向量(运维;归属护栏限定本代理名下企业)
	agentG.POST("/customers/:id/knowledge/rebuild", agentH.RebuildCustomerKnowledge)
	agentG.GET("/customers/:id/knowledge/rebuild/status", agentH.CustomerKnowledgeRebuildStatus)
	// GEO 体检报告(0158,售前化改造迁移0162):给还不是客户的公司做严格版口碑测评(负面探针),
	// 公司/行业手填、用发起方自有 AI 账号执行、不计费;跑完给三期定级+打法。
	// 双入口:中心代理走 agent 端(须超管授予 geo_checkup_enabled,操作租户=代理自己);
	// 节点代理/中心超管走 admin 端(操作租户=内部售前工作台组织,懒创建)。
	geoCheckupH := &handlers.GeoCheckupHandler{
		Tenants:  a.tenantSvc,
		Metric:   a.metricSvc,
		Checkups: a.geoCheckupSvc,
		LLM:      a.llmSvc,      // 0172:曝光轨出题 + 体检综合报告分析
		Settings: a.settingsSvc, // 体检专属 PDF 白标(口径同 MetricHandler.pdfBranding)
		Branding: a.brandingSvc,
		Log:      a.log,
	}
	agentG.POST("/geo-checkup", geoCheckupH.AgentRun)
	agentG.GET("/geo-checkup", geoCheckupH.AgentList)
	agentG.GET("/geo-checkup/:id", geoCheckupH.AgentGet)
	agentG.POST("/geo-checkup/:id/report/regenerate", geoCheckupH.AgentRegenerateReport)
	agentG.GET("/geo-checkup/:id/export-pdf", geoCheckupH.AgentExportPDF)
	adminG.POST("/geo-checkup", geoCheckupH.AdminRun)
	adminG.GET("/geo-checkup", geoCheckupH.AdminList)
	adminG.GET("/geo-checkup/:id", geoCheckupH.AdminGet)
	adminG.POST("/geo-checkup/:id/report/regenerate", geoCheckupH.AdminRegenerateReport)
	adminG.GET("/geo-checkup/:id/export-pdf", geoCheckupH.AdminExportPDF)

	// 站群账号配置(迁移0165)+功能闸(迁移0166):关闭即完全隐藏(前端菜单 + 后端 403 双保险)。
	stationGroupH := &handlers.StationGroupHandler{SG: a.stationGroupSvc, Tenants: a.tenantSvc}
	// 代理端门禁:中心形态查代理能力位,未授权 → 403(默认关,fail-closed)。
	sgAgentGate := func(c *gin.Context) {
		cl := middleware.MustClaims(c)
		if !a.tenantSvc.StationGroupAgentEnabled(cl.TenantID) {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "未开通站群功能", "code": "station_group_disabled"})
			return
		}
		c.Next()
	}
	// 管理端门禁:节点形态受本节点总闸控制;中心超管恒放行。
	sgAdminGate := func(c *gin.Context) {
		if isNode && a.settingsSvc != nil && a.settingsSvc.Bool(systemsettings.CatGeneral, systemsettings.KeyNodeStationGroupOff) {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "站群功能已关闭"})
			return
		}
		c.Next()
	}
	adminG.GET("/station-group/accounts", sgAdminGate, stationGroupH.AdminList)
	adminG.POST("/station-group/accounts", sgAdminGate, stationGroupH.AdminSave)
	adminG.DELETE("/station-group/accounts/:id", sgAdminGate, stationGroupH.AdminDelete)
	adminG.POST("/station-group/accounts/:id/ping", sgAdminGate, stationGroupH.AdminPing)
	adminG.GET("/station-group/regions", sgAdminGate, stationGroupH.AdminRegions)
	agentG.GET("/station-group/accounts", sgAgentGate, stationGroupH.AgentList)
	agentG.POST("/station-group/accounts", sgAgentGate, stationGroupH.AgentSave)
	agentG.DELETE("/station-group/accounts/:id", sgAgentGate, stationGroupH.AgentDelete)
	agentG.POST("/station-group/accounts/:id/ping", sgAgentGate, stationGroupH.AgentPing)
	agentG.GET("/station-group/regions", sgAgentGate, stationGroupH.AgentRegions)
	// P4 企业分配 + 开通子站(配额):代理只能操作旗下企业,超管不限。
	adminG.POST("/station-group/tenants/assign", sgAdminGate, stationGroupH.AdminAssign)
	adminG.POST("/station-group/tenants/provision", sgAdminGate, stationGroupH.AdminProvision)
	adminG.GET("/station-group/tenants/:tid/subsites", sgAdminGate, stationGroupH.AdminTenantSubsites)
	agentG.POST("/station-group/tenants/assign", sgAgentGate, stationGroupH.AgentAssign)
	agentG.POST("/station-group/tenants/provision", sgAgentGate, stationGroupH.AgentProvision)
	agentG.GET("/station-group/tenants/:tid/subsites", sgAgentGate, stationGroupH.AgentTenantSubsites)
	// P5+P6 企业端发布:选子站(策略)→逐子站伪原创(handler 显式预检/扣段/退款,对齐 worker.go)→ingest 推子站。
	// 企业仅见分配到的子站,handler 内校验归属;无分配则列空/403。
	// 站群级联闸:节点形态查本节点总闸;中心形态查企业上级代理能力位(超管直属企业放行)。
	// 代理能力被收回/节点总闸关后,其名下已开通企业的发布/列子站一并停(与 WechatMp 级联同不变量)。
	stationGroupTenantGate := a.stationGroupTenantEnabled
	stationGroupPubH := &handlers.StationGroupPublishHandler{SG: a.stationGroupSvc, Tenants: a.tenantSvc, Gate: stationGroupTenantGate}
	portalG.GET("/station-group/subsites", stationGroupPubH.PortalSubsites)
	portalG.POST("/station-group/publish", idempotencyGuard, stationGroupPubH.Publish)
	portalG.POST("/station-group/tasks", idempotencyGuard, stationGroupPubH.CreateTask)
	portalG.GET("/station-group/tasks", stationGroupPubH.ListTasks)
	portalG.GET("/station-group/tasks/:id", stationGroupPubH.GetTask)
	portalG.POST("/station-group/tasks/:id/cancel", stationGroupPubH.CancelTask)
	portalG.POST("/station-group/tasks/:id/retry", stationGroupPubH.RetryTask)
	portalG.POST("/station-group/tasks/:id/items/:itemID/retry", stationGroupPubH.RetryItem)
	portalG.GET("/station-group/stats", stationGroupPubH.Stats)
	adminG.GET("/station-group/tenants/:tid/tasks", sgAdminGate, stationGroupPubH.AdminTenantTasks)
	adminG.GET("/station-group/tenants/:tid/stats", sgAdminGate, stationGroupPubH.AdminTenantStats)
	agentG.GET("/station-group/tenants/:tid/tasks", sgAgentGate, stationGroupPubH.AgentTenantTasks)
	agentG.GET("/station-group/tenants/:tid/stats", sgAgentGate, stationGroupPubH.AgentTenantStats)
	// 回填 PortalMe 的「站群发布」菜单显隐判定:级联闸通过 ∧ 企业已被分配站群账号(迁移0167)。
	// authH 早于此处装配,但 StationGroupEnabled 在请求期(PortalMe)才调用,启动装配完成后即就位。
	authH.StationGroupEnabled = func(tid int64) bool {
		return stationGroupTenantGate(tid) && a.stationGroupSvc.HasTenantAssign(tid)
	}
	// metric-ops:发起方【自有】AI 测评账号管理 + 交互式登录 + 体检报告 PDF 导出。
	// 直接复用 portal 的同一批 metric handler(它们全按 cl.TenantID 归属数据):
	//   - agent 端 claims.TenantID 本就是代理组织 id,天然隔离,只加能力位门禁;
	//   - admin 端 super_admin 的 TenantID 恒 0,经 AdminOperatorClaims 把 claims 克隆为
	//     内部售前工作台组织后再进 handler(tenant_id=0 在 platform_accounts 是公共池保留语义,不可挪用)。
	registerMetricOps := func(g *gin.RouterGroup) {
		g.GET("/platforms", metricH.ListPlatforms)
		g.GET("/accounts", metricH.ListAccounts)
		g.POST("/accounts/by-cookie", metricH.AddAccountByCookie)
		g.DELETE("/accounts/:id", metricH.DeleteAccount)
		g.PUT("/accounts/:id/name", metricH.SetAccountName)
		g.POST("/accounts/:id/check", metricH.CheckAccountHealth)
		g.POST("/login-sessions", metricH.CreateLoginSession)
		g.GET("/login-sessions/:id", metricH.GetLoginSession)
		g.DELETE("/login-sessions/:id", metricH.CancelLoginSession)
		g.POST("/login-sessions/:id/confirm", metricH.ConfirmLoginSession)
		g.POST("/login-sessions/:id/captcha-solved", metricH.NotifyCaptchaSolved)
		g.GET("/login-sessions/:id/viewer", metricH.ViewerWS)
		g.GET("/my-proxy", metricH.MyProxy)
		// 体检完整报告 PDF(替代旧「代入企业导 PDF」):任务在发起方名下,直接按租户导出,白标由
		// ResolvePublisher 按归属解析(代理→代理品牌;工作台/直客→平台品牌)。
		g.GET("/tasks/:id/export-pdf", metricH.ExportTaskPDF)
		// 任务截图(0172 体检详情逐问对照用):Service.ScreenshotPath 内部按 tenantID+taskID
		// 双重校验,claims 已被本组中间件归到操作租户,天然只能看自己任务的截图。
		g.GET("/tasks/:id/screenshots/:filename", metricH.Screenshot)
	}
	registerMetricOps(agentG.Group("/metric-ops", geoCheckupH.AgentMetricOpsGate()))
	adminMetricOps := adminG.Group("/metric-ops", geoCheckupH.AdminOperatorClaims())
	registerMetricOps(adminMetricOps)
	adminMetricOps.GET("/accounts/proxy-routes", metricH.AdminListAccountProxyRoutes)
	adminMetricOps.PUT("/accounts/:id/proxy", metricH.AdminSetAccountProxy)
	adminMetricOps.POST("/accounts/rebalance-proxies", metricH.AdminRebalanceAccountProxies)
	adminMetricOps.POST("/accounts/:id/browser-sessions", metricH.CreateOperatorPriorityBrowserSession)
	adminMetricOps.GET("/queue-blockers", metricH.AdminQueueBlockers)
	adminMetricOps.GET("/browser-sessions/:id", metricH.GetManualBrowserSession)
	adminMetricOps.GET("/browser-sessions/:id/viewer", metricH.ManualBrowserViewerWS)
	adminMetricOps.POST("/browser-sessions/:id/save", metricH.SaveManualBrowserSession)
	adminMetricOps.DELETE("/browser-sessions/:id", metricH.CloseManualBrowserSession)
	// 代理管理企业的登录账号(子账号):列出 / 新增 / 重置密码 / 启停 / 改角色
	agentG.GET("/customers/:id/users", agentH.ListCustomerUsers)
	agentG.POST("/customers/:id/users", agentH.CreateCustomerUser)
	agentG.POST("/customers/:id/users/:uid/reset-password", agentH.ResetCustomerUserPassword)
	agentG.PATCH("/customers/:id/users/:uid/status", agentH.SetCustomerUserStatus)
	agentG.PATCH("/customers/:id/users/:uid/role", agentH.SetCustomerUserRole)
	// 代理给旗下客户手动充值(从代理钱包划转)
	agentG.GET("/customers/:id/wallet", agentH.CustomerWallet)
	agentG.GET("/customers/:id/usage", agentH.CustomerUsageDetail)
	agentG.POST("/customers/:id/topup", agentH.TopupCustomer)
	// 代理团队成员(代理自己租户下的登录账号;仅 agent_admin 可写)
	agentG.GET("/team", agentH.ListTeam)
	agentG.POST("/team", agentH.CreateTeamMember)
	agentG.POST("/team/:uid/reset-password", agentH.ResetTeamPassword)
	agentG.PATCH("/team/:uid/status", agentH.SetTeamStatus)
	// 代理自己的钱包:查看 + 自助充值(批发进货)+ 买算力值
	// 代理端(中心专属)走中心本地兑换(Pricing 在中心 IsNodeMode=false,BuyCredits 不走 node 预扣池路由);
	// Tenants+Pricing 供流水「目标企业」读时解析(给谁充值/赚谁的差价)。
	agentWalletH := &handlers.WalletHandler{Wallet: a.walletSvc, Credit: a.creditSvc, Pricing: a.pricingSvc, Tenants: a.tenantSvc}
	agentG.GET("/wallet", agentWalletH.Summary)
	agentG.GET("/wallet/agent-summary", agentWalletH.AgentFinanceSummary) // C端累计充值 + 我的累计分成收益(R4)
	agentG.GET("/wallet/transactions", agentWalletH.Transactions)
	agentG.POST("/wallet/buy-credits", agentWalletH.BuyCredits)
	agentG.GET("/wallet/payment-methods", paymentH.Methods)
	agentG.POST("/wallet/recharge", paymentH.Recharge)
	agentG.GET("/wallet/recharge-orders", paymentH.ListOrders)
	agentG.GET("/wallet/recharge-orders/:orderNo", paymentH.OrderStatus)
	agentG.POST("/wallet/recharge-orders/:orderNo/sync", paymentH.SyncOrder) // 「我已完成支付」主动查单兜底
	// 代理自助:新客自费赠送设置(开关 + 金额,从代理算力扣;关闭则回落平台全局赠送)
	agentG.GET("/settings/signup-gift", agentH.GetSignupGiftSetting)
	agentG.PUT("/settings/signup-gift", agentH.SaveSignupGiftSetting)
	// 代理自助:名下客户自助充值入口总闸(统一管控全部客户;关闭后只能代理手动充值)
	agentG.GET("/settings/customer-recharge", agentH.GetCustomerRechargeSetting)
	agentG.PUT("/settings/customer-recharge", agentH.SaveCustomerRechargeSetting)
	// 代理自助:名下客户余额兑换算力入口总闸(统一管控全部客户;关闭后隐藏门户兑换 UI)
	agentG.GET("/settings/customer-credit-exchange", agentH.GetCustomerCreditExchangeSetting)
	agentG.PUT("/settings/customer-credit-exchange", agentH.SaveCustomerCreditExchangeSetting)
	// 代理自助:名下客户「运营学堂」显隐总闸(迁移0153;关闭后名下客户门户完全隐藏运营学堂)
	agentG.GET("/settings/customer-academy", agentH.GetCustomerAcademySetting)
	agentG.PUT("/settings/customer-academy", agentH.SaveCustomerAcademySetting)
	agentG.GET("/settings/platform-prompts", agentH.GetPlatformPromptsSetting)
	agentG.PUT("/settings/platform-prompts", agentH.SavePlatformPromptsSetting)
	// 代理:差价配置(对其客户)+ 分账收益 + 提现
	pricingAgentH := &handlers.PricingAgentHandler{Svc: a.pricingSvc}
	agentG.GET("/pricing/credit", pricingAgentH.ListCredit)
	agentG.PUT("/pricing/credit", pricingAgentH.SaveCredit)
	agentG.GET("/pricing/rules", pricingAgentH.ListRules)
	agentG.PUT("/pricing/rules", pricingAgentH.SaveRule)
	agentG.GET("/revenue", pricingAgentH.ListRevenue)
	agentG.GET("/earnings", pricingAgentH.Earnings)
	agentG.GET("/withdrawals", pricingAgentH.ListWithdrawals)
	agentG.POST("/withdrawals", pricingAgentH.RequestWithdrawal)
	// 代理:套牌品牌 + 二级域名/自有域名(P5)。复用 sites 的 DNS 校验白名单。
	brandingH := &handlers.BrandingHandler{
		Svc:             a.brandingSvc,
		PrimaryHosts:    primaryHosts,
		CNAMETarget:     brandingCNAMETarget,
		LiveCNAMETarget: a.liveCNAMETarget, // 一键配置/改靶点零重启即对白标域名校验与提示生效
	}
	agentG.GET("/branding", brandingH.Get)
	agentG.PUT("/branding", brandingH.Save)
	agentG.PUT("/branding/portal-nav", brandingH.SavePortalNav) // 旧客户端兼容：返回 410，引导改由平台统一配置
	agentG.PUT("/branding/subdomain", brandingH.SetSubdomain)
	agentG.PUT("/branding/custom-domain", brandingH.SetCustomDomain)
	agentG.POST("/branding/custom-domain/verify", brandingH.VerifyCustomDomain)
	// 自有域名 HTTPS 证书签发状态 + 预计签发时间(前端轮询展示)。
	agentG.GET("/branding/tls-status", brandingH.TLSStatus)
	// 手动上传自有域名证书(与自动签二选一,上传优先;落盘到 custom_certs/<域名>/,nginx 下次握手即用)
	agentG.POST("/branding/custom-domain/cert", brandingH.UploadCustomCert)
	// 移除手动证书,改回平台自动签
	agentG.DELETE("/branding/custom-domain/cert", brandingH.DeleteCustomCert)
	agentG.POST("/branding/logo", logoH.Upload) // 代理上传白标 logo(安全上传,返回 URL 由前端写回 branding)
	// 代理自助独立部署:下载最新发布包(需超管开启 node_deploy_enabled,门禁在 handler 内)。
	agentNodeH := &handlers.AgentNodeHandler{Release: a.nodeReleaseSvc, Tenants: a.tenantSvc}
	agentG.GET("/node/release/latest", agentNodeH.LatestRelease)
	agentG.GET("/node/release/:version/download", agentNodeH.DownloadRelease)

	// 代理审核:审其名下企业的「自动任务模板」「媒体广场投放订单」(按 parent_agent_id 越权过滤);
	// 企业认证审核走 /agent/customers/:id/cert/review。超管仍可代审(admin 端点,列表带归属代理)。
	agentReviewH := &handlers.AgentReviewHandler{
		Tenants:    a.tenantSvc,
		Automation: a.automationSvc,
		Meiti:      a.mediaSquareSvc,
		Articles:   a.articleSvc,
		Scheduler:  a.schedulerSvc,
	}
	agentG.GET("/review/pending-counts", agentReviewH.PendingCounts)
	agentG.GET("/review/automation-templates", agentReviewH.ListAutomation)
	agentG.POST("/review/automation-templates/:id/review", agentReviewH.ReviewAutomation)
	agentG.POST("/review/automation/batch", agentReviewH.BulkReviewAutomation)
	agentG.GET("/review/media-square/orders", agentReviewH.ListMediaOrders)
	agentG.POST("/review/media-square/orders/:id/review", agentReviewH.ReviewMediaOrder)
	agentG.POST("/review/media-square/batch", agentReviewH.BatchReviewMediaOrders)

	// 代理:旗下客户「全部文章」只读查看(列表 + 正文预览)。按 parent_agent_id 收口,代理只读。
	agentArticleH := &handlers.AgentArticleHandler{
		Articles: a.articleSvc,
		Tenants:  a.tenantSvc,
		Preview:  a.mediaSquareSvc, // 复用媒体广场只读渲染(无副作用)
	}
	agentG.GET("/articles", agentArticleH.List)
	agentG.GET("/articles/:id/preview", agentArticleH.PreviewContent)

	// 代理:媒体资源价目(只读)——按代理维度显示「进货价(成本)/ 客户价」,支持筛选(area/category/platform)。
	agentG.GET("/media-square/resources", mediaSquareH.AgentListResources)
	agentG.GET("/media-square/facets", mediaSquareH.AgentResourceFacets)

	// 代理:客户用量/消费统计 + 本代理操作审计日志
	agentG.GET("/usage", agentH.Usage)
	agentG.GET("/audit", auditH.AgentList)

	// ── /api/v1/node/* ── 联邦节点(X-Node-License 鉴权;P6.2 发布包拉取,P6.3 计量)。
	nodeG := r.Group("/api/v1/node", middleware.NodeLicense(a.nodeSvc))
	nodeFedH := &handlers.NodeFedHandler{
		Svc: a.nodeSvc, Release: a.nodeReleaseSvc, Tenants: a.tenantSvc,
		Credit: a.creditSvc, Wallet: a.walletSvc, Pricing: a.pricingSvc, Payment: a.paymentSvc,
		Rdb:       a.rdb,               // 代入代理端:节点回中心兑换 ticket 的校验
		LLM:       a.llmSvc,            // 中心代理:为节点执行 LLM(平台池)
		Providers: a.providerSvc,       // 中心:把平台 LLM 模型池(id/name/model,不含 key)下发给节点供企业选用
		ImageGen:  a.imageGenSvc,       // 中心代理:为节点执行图片生成
		Media:     a.mediaSquareSvc,    // 中心代理:为节点拉媒体资源/下单/查状态
		Embedder:  a.embedderInstaller, // 中心代理:把已下好的 Embedding 模型流式下发给节点
		Prompt:    a.promptSvc,         // 模板中心:导出系统模板供节点拉取到本地
		Cipher:    a.cipher,            // 中心 master_key:仅用于兼容存量加密模板的生成解密;新模板以 content_locked 做视图保护
	}
	nodeG.GET("/release/latest", nodeFedH.ReleaseLatest)
	nodeG.GET("/release/:version/download", nodeFedH.ReleaseDownload)
	// 中心给节点分发预置静态产物(pybrowser 浏览器子进程包);受同组 NodeLicense(X-Node-License)保护。
	// 节点分发端点目录 = <exeDir>/dist,须与 deploy.ps1 落点(<exeDir>/dist/pybrowser/)及中心自身 supervisor
	// 读取处(pybrowser.defaultDistArchive)一致,三者同源,否则节点 GET 必 404(历史 bug:曾误用 storage/dist,
	// 而 deploy 从不往 storage/dist 放产物,节点永远拉不到 pybrowser)。目录/文件缺失时由 handler 自身 os.Stat→404。
	distDir := pybrowser.DefaultDistDir()
	nodeDistH := &handlers.NodeDistHandler{DistDir: distDir}
	nodeG.GET("/dist/pybrowser/:asset", nodeDistH.PyBrowser)
	// 计量(中心代供):节点回中心扣代理算力/余额 + 分账 + 充值跳转
	nodeG.GET("/account", nodeFedH.Account)
	nodeG.GET("/announcements", announceH.NodeFeed)                // 节点拉取中心「node_agents」公告(联邦下发)
	nodeG.GET("/wallet-transactions", nodeFedH.WalletTransactions) // 节点代理钱包流水(余额/算力,按 NodeAgentTenantID 隔离)
	nodeG.POST("/credit/consume", nodeFedH.ConsumeCredit)
	nodeG.POST("/credit/convert", nodeFedH.ConvertCredits)       // 节点客户余额兑算力:池内按中心比例再平衡
	nodeG.POST("/credit/convert-refund", nodeFedH.ConvertRefund) // 撤销池内兑换(本地入账失败回滚)
	nodeG.POST("/media/publish", nodeFedH.PublishMedia)
	nodeG.POST("/buy-credits", nodeFedH.BuyCredits)
	// 节点代理提现(中心代供):可提现收益 + 提现记录 + 发起提现(中心锁钱包校验收益、落 pending 待超管审批)。
	nodeG.GET("/earnings", nodeFedH.Earnings)
	nodeG.GET("/withdrawals", nodeFedH.ListWithdrawals)
	nodeG.POST("/withdrawals", nodeFedH.RequestWithdrawal)
	nodeG.GET("/payment-methods", nodeFedH.PaymentMethods) // 节点收银台拉中心已启用支付方式
	nodeG.POST("/recharge", nodeFedH.Recharge)
	nodeG.POST("/recharge/order-status", nodeFedH.RechargeOrderStatus) // 节点查充值订单状态(轮询/「我已完成支付」查单兜底)
	nodeG.POST("/refund", nodeFedH.Refund)
	// 节点给客户充值(预付费):扣代理中心额度 + 入预扣池 / 撤销 / 一次性赦免存量。
	nodeG.POST("/customer/alloc", nodeFedH.AllocateToCustomer)
	nodeG.POST("/customer/grant-refund", nodeFedH.GrantRefund)
	nodeG.POST("/customer/reclaim", nodeFedH.ReclaimDeletedCustomer) // 删除节点客户:把其本地剩余余额/算力退回代理(扣池+退代理中心额度)
	nodeG.POST("/customer/amnesty", nodeFedH.AmnestySeed)
	// 节点代理「新客自费赠送」设置读写(设置存代理中心 org 行;节点本地无该行,经此读写)。
	nodeG.GET("/signup-gift", nodeFedH.SignupGiftGet)
	nodeG.PUT("/signup-gift", nodeFedH.SignupGiftSave)
	nodeG.POST("/report", nodeFedH.Report)
	nodeG.GET("/pricing-rules", nodeFedH.PricingRules)     // 节点拉代理定价规则(算客户加价)
	nodeG.GET("/prompt-templates", nodeFedH.SystemPrompts) // 节点拉中心模板中心系统模板(含正文)到本地
	if !isNode {
		nodeG.GET("/article-rewrite-prompt", nodeFedH.ArticleRewritePrompt)         // 节点自动同步平台文章二次优化提示词
		nodeG.GET("/article-conversion-prompts", nodeFedH.ArticleConversionPrompts) // 节点自动同步平台转换文案提示词
	}
	// 节点「对客户差价」本地编辑回写中心 + 即时取回最新规则(中心为权威)。
	nodeG.GET("/customer-pricing", nodeFedH.GetCustomerPricing)
	nodeG.PUT("/customer-pricing", nodeFedH.SaveCustomerPricing)
	// 节点从中心拉取 Embedding 模型(流式 tar.gz;节点无外网/不配镜像时用)。
	nodeG.GET("/embedder/model", nodeFedH.EmbedderModel)
	// 中心代理 AI + 媒体:用中心 key/账户为节点执行,故按「所属代理」限流防白嫖(每代理每分钟上限)。
	aiG := nodeG.Group("", middleware.NodeRateLimit(a.rdb, 240, time.Minute))
	aiG.POST("/llm/complete", nodeFedH.LLMComplete)
	aiG.POST("/llm/stream", nodeFedH.LLMStream)
	aiG.POST("/llm/models", nodeFedH.LLMModels) // 中心下发平台 LLM 模型池(供节点企业选用)
	aiG.POST("/image/generate", nodeFedH.ImageGenerate)
	// 中心代理 媒体广场:资源/底价实时拉取 + 下单/状态履约(节点不对接供应商)。
	aiG.POST("/media/providers", nodeFedH.MediaProviders)
	aiG.POST("/media/resources", nodeFedH.MediaResources)
	aiG.POST("/media/resource", nodeFedH.MediaResource)
	aiG.POST("/media/resources-many", nodeFedH.MediaResourcesMany)
	aiG.POST("/media/facets", nodeFedH.MediaFacets)
	aiG.POST("/media/dispatch", nodeFedH.MediaDispatch)
	aiG.POST("/media/order-status", nodeFedH.MediaOrderStatus)
	aiG.POST("/media/refund", nodeFedH.MediaRefund)
	aiG.POST("/media/rewrite", nodeFedH.MediaRewrite)
	// 节点订单回调回流:节点拉取中心攒下的供应商回调事件并应用到本地订单(命名空间订单回调只打中心)。
	nodeG.POST("/media/callbacks/pull", nodeFedH.MediaCallbacksPull)
	nodeG.POST("/media/callbacks/ack", nodeFedH.MediaCallbacksAck)
	// 代入代理端:节点用一次性 ticket 回中心兑换(中心侧校验代理归属)。
	nodeG.POST("/impersonate/redeem", nodeFedH.RedeemImpersonate)

	// 独立部署数据迁移(中心侧):节点经 X-Node-License 拉取本代理名下企业数据。
	// 归属约束在 service 层(parent_agent_id == license 绑定代理),防越权拉别家数据。
	migrationCentralH := &handlers.MigrationCentralHandler{
		Svc: migration.NewCentralService(
			a.tenantSvc,
			migration.NewExportService(a.db, a.cipher, a.uploadsDir, a.metricShotRoot, a.log),
			a.log,
		),
	}
	nodeG.GET("/migration/tenants", migrationCentralH.Tenants)
	nodeG.POST("/migration/export", migrationCentralH.Export)
	nodeG.POST("/migration/mark-migrated", migrationCentralH.MarkMigrated)

	// 节点侧「代入入口」:仅 node 独立部署挂载。浏览器携中心 ticket 跳到此 → 兑换 → 本地签节点超管会话。
	if a.fedClient != nil {
		nodeImpH := &handlers.NodeImpersonateHandler{
			Fed: a.fedClient, Users: a.userSvc, Signer: a.signer,
			SiteHTTPS: strings.HasPrefix(strings.ToLower(a.cfg.Site.URL), "https://"),
			Log:       a.log,
		}
		pub.GET("/node-impersonate", nodeImpH.Enter)
	}

	// 内置远程 Streamable HTTP MCP 服务端(/mcp/v1):
	// 复用企业端 API Key / Portal JWT 鉴权 + TenantGate + 限流,工具执行通过进程内 Gin 分发
	// 直达 /api/v1/portal/*,零业务逻辑重复且 100% 复用所有现有租户与功能门禁。
	mcpH := mcp.NewHandler(r, version.Current().Version)
	mcpG := r.Group("/mcp",
		middleware.Auth(middleware.AuthConfig{
			Svc:        a.authSvc,
			APIKeys:    a.apiKeySvc,
			CookieName: middleware.CookiePortal,
			AllowRoles: []jwt.Role{jwt.RoleOrgAdmin, jwt.RoleOrgUser},
		}),
		middleware.TenantGate(a.tenantSvc, "enterprise"),
		middleware.APIKeyRateLimit(a.rdb, 120, time.Minute),
	)
	mcpG.POST("/v1", mcpH.HandlePost)
	mcpG.GET("/v1", mcpH.HandleGet)
	mcpG.DELETE("/v1", mcpH.HandleDelete)

	// SPA 静态资源(节点不挂载 /agent 代理控制台 SPA)
	mountSPAs(r, isNode)
}

func modeOf(s string) string {
	if s == "debug" {
		return gin.DebugMode
	}
	return gin.ReleaseMode
}

// portOf 取监听地址的 ":port" 部分,供 engine=python 发文进度回调拼回环 base。
// cfg.Server.Addr 形如 ":8200" / "0.0.0.0:8200" / "127.0.0.1:8200";解析不出端口时回落默认 :8200。
func portOf(addr string) string {
	if i := strings.LastIndex(addr, ":"); i >= 0 {
		return addr[i:]
	}
	return config.DefaultCentralAddr
}
