// Package platform 定义所有发布平台适配器的统一接口与错误码。
//
// 实现规范见 docs/platform-publisher-spec.md。
package platform

import (
	"context"
	"errors"
	"net"
	"net/url"
	"strings"
	"time"
)

// 错误码:所有适配器必须用 errors.Is 把内部错误归类成下列之一。
//
// Service 层据此分流:
//
//	ErrLoginRequired   → 自动重登(若有 cookies 池)
//	ErrCaptcha         → 通知运维介入
//	ErrRateLimit       → 退避重试
//	ErrContentRejected → 不重试,直接失败
//	ErrAccountBanned   → 标账号 banned
//	ErrPlatformDown    → 退避重试
//	ErrUnsupported     → 用户配置错(不该选这平台)
//	ErrUnknown         → 兜底
var (
	ErrLoginRequired   = errors.New("login_required")
	ErrCaptcha         = errors.New("captcha")
	ErrRateLimit       = errors.New("rate_limit")
	ErrContentRejected = errors.New("content_rejected")
	ErrAccountBanned   = errors.New("account_banned")
	ErrPlatformDown    = errors.New("platform_down")
	ErrUnsupported     = errors.New("unsupported")
	ErrUnknown         = errors.New("unknown")
)

// Account 账号信息(传给 Publisher 用)。
type Account struct {
	ID                  int64
	TenantID            int64
	PlatformCode        string
	AccountName         string
	LoginName           string
	PlatformSubjectHash string            // Bound account identity for this attempt.
	Cookies             CookieBundle      // 由 service 解密后传入
	ExtraConfig         map[string]string // 平台特有非敏感配置(域名/二级账号/...)
	// SensitiveConfig 是发布执行期短暂持有的解密参数；不得写日志/调试包。
	SensitiveConfig map[string]string
}

// CookieBundle 浏览器登录态:cookies + origin-scoped storage。
//
// 字段语义:
//   - Cookies:HTTP cookie。豆包/微信这类传统平台 auth 都走这里。
//   - LocalStorage:origin-scoped 持久化存储。DeepSeek / Kimi / 文心一言 等 SPA
//     把 JWT / refresh_token 放这里 — 光复制 cookies 不够,Ask 注入后 SPA 看到
//     仍判未登录、跳 /sign_in。Login 收集时全量抓,Ask Navigate(HomeURL) 后注入 + reload。
//   - SessionStorage:tab 生命周期内的临时数据。极少平台依赖,但收一份成本低。
//   - Extra:平台特定 token(如 csrf),JSON 里另开一栏跟 storage 区分。
type CookieBundle struct {
	SchemaVersion  int               `json:"schema_version,omitempty"`
	Domain         string            `json:"domain"`
	PrimaryOrigin  string            `json:"primary_origin,omitempty"`
	Cookies        []Cookie          `json:"cookies"`
	Extra          map[string]string `json:"extra,omitempty"`
	ExpiresAt      time.Time         `json:"expires_at,omitempty"`
	LocalStorage   map[string]string `json:"local_storage,omitempty"`
	SessionStorage map[string]string `json:"session_storage,omitempty"`
	Origins        []StorageOrigin   `json:"origins,omitempty"`
	CapturedAt     time.Time         `json:"captured_at,omitempty"`
	BrowserVersion string            `json:"browser_version,omitempty"`
	RuleVersion    string            `json:"rule_version,omitempty"`
}

// StorageOrigin 是 CookieBundle v2 的按源存储快照。
//
// v1 的 LocalStorage/SessionStorage 字段继续保留，作为主 origin 的滚动兼容视图；
// 新代码应优先调用 StorageForOrigin，避免把一个域的 token 注入另一个域。
type StorageOrigin struct {
	Origin         string            `json:"origin"`
	LocalStorage   map[string]string `json:"local_storage,omitempty"`
	SessionStorage map[string]string `json:"session_storage,omitempty"`
}

// Cookie 单条 cookie。
type Cookie struct {
	Name         string  `json:"name"`
	Value        string  `json:"value"`
	Domain       string  `json:"domain"`
	Path         string  `json:"path"`
	Secure       bool    `json:"secure"`
	HttpOnly     bool    `json:"http_only"`
	SameSite     string  `json:"same_site,omitempty"`
	Expires      float64 `json:"expires,omitempty"`
	PartitionKey string  `json:"partition_key,omitempty"`
}

// StorageForOrigin 返回 origin 对应的 v2 storage。v2 root mirror 只能
// 注入 PrimaryOrigin；不同 origin 必须返回空，避免把认证端 token 注入聊天端。
// 纯 v1 bundle(没有 PrimaryOrigin) 保持原有 root 回落兼容。origin 为空且
// 只有一个 v2 origin 时仍返回该明确按源快照，方便旧执行器渐进升级。
func (b CookieBundle) StorageForOrigin(origin string) (map[string]string, map[string]string) {
	normalized := canonicalStorageOrigin(origin)
	for _, item := range b.Origins {
		if canonicalStorageOrigin(item.Origin) == normalized && normalized != "" {
			return item.LocalStorage, item.SessionStorage
		}
	}
	if normalized == "" && len(b.Origins) == 1 {
		return b.Origins[0].LocalStorage, b.Origins[0].SessionStorage
	}
	if primary := canonicalStorageOrigin(b.PrimaryOrigin); primary != "" && primary != normalized {
		return nil, nil
	}
	return b.LocalStorage, b.SessionStorage
}

func canonicalStorageOrigin(raw string) string {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return strings.TrimRight(raw, "/")
	}
	scheme := strings.ToLower(u.Scheme)
	hostname := strings.ToLower(u.Hostname())
	port := u.Port()
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		port = ""
	}
	host := hostname
	if port != "" {
		host = net.JoinHostPort(hostname, port)
	} else if strings.Contains(hostname, ":") {
		host = "[" + hostname + "]"
	}
	return scheme + "://" + host
}

// Article 发布器需要的文章字段(从 domain/article 转译)。
type Article struct {
	ID       int64
	Title    string
	Content  string // 平台需要的最终格式(markdown / html / 富文本)
	Summary  string
	CoverURL string
	Keywords []string

	// CoverLocalPath 封面图的**本地磁盘绝对路径**(发布前由 service 把 CoverURL
	// 反解/下载落盘得到)。浏览器 <input type=file> 只吃本地文件,不能喂 URL;
	// 强制要封面的平台(如百家号)靠这个 SetFiles。空=无本地封面。
	CoverLocalPath string

	// InlineImages 正文图片的 "原始URL → 本地磁盘绝对路径" 映射。
	// 发布前由 service 把 Content 里的 http(s)/uploads 图统一落盘后填入,
	// publisher 据此把每张图喂给平台图床、再把正文里的原 URL 换成平台公网 URL。
	InlineImages map[string]string
}

// LoginOpts 登录时可选参数(扫码超时、是否使用已有 cookies 等)。
type LoginOpts struct {
	UseExistingCookies bool          // 沿用 account.Cookies 而非重新登录
	ScanTimeout        time.Duration // 扫码登录超时
}

// PublishOpts 发布时可选参数。
type PublishOpts struct {
	AllowManualIntervention bool
	ScheduleAt              time.Time // 定时发布;零值=立即
	Category                string    // 平台分类 ID/名
	PageRulesVersion        string    // Pinned at claim; empty keeps legacy online flow.
	AttemptID               string    // Online claim round; carried only to the internal progress callback.

	// DryRun 试跑:走完填标题/上传封面/上传插图等所有步骤(真上传图到平台图床),
	// 但**不点最终「发布」**。用于真账号 smoke 校准 selector 是否还鲜活而不真发文章。
	DryRun bool

	// OnStep 进度回调(可选)。Publisher 在关键节点调一次,
	// 供 publish.Service 写 publish_records.extra.current_step / step_history。
	// snapshotRel 为相对 shotRoot 的截图路径(形如 "<recordID>/<unixNano>.png"),为空表示该节点不截图。
	OnStep func(step, snapshotRel string)

	// BeforeFinalSubmit 在发布器派发第一个不可逆最终提交事件以及平台要求的
	// 独立 continuation 前同步调用。只有返回 nil 才允许点击；submitState 必须是
	// final_submit_started/continuation/continuation_end，用于持久化每阶段单次闩锁。
	BeforeFinalSubmit func(step, submitState string) error

	// SnapshotDir 截图绝对目录(形如 <shotRoot>/<recordID>);
	// 为空时 Publisher 跳过关键节点截图。
	SnapshotDir string

	// DeclareAIGenerated 发文时是否勾选平台的「内容由 AI 生成」声明(抖音/小红书/公众号等支持)。
	// 默认 false;通常表示不勾选,但搜狐的创作声明为必选,false 会明确映射为「无需声明」。
	DeclareAIGenerated bool
}

// PublishResult 发布成功的结果。
type PublishResult struct {
	URL                  string                       // 平台原文链接(公开直链;审核中平台为审核通过后生效的永久公开链)
	PreviewURL           string                       // 可选:审核中的登录态预览链(账号登录的浏览器里可立即查看;未登录/换浏览器打不开)。仅审核中平台填
	PlatformPostID       string                       // 平台内部 ID
	SubmissionReceipt    string                       // 本次最终提交的明确收稿回执；链接/ID 可稍后生成
	NavigationTargetKind string                       // 页面跳转确认时的目标类别；不得包含原始页面内容
	NavigationPageSource string                       // same_tab/new_tab；仅审计用
	PublishedAt          time.Time                    // 平台返回的实际发布时间
	FormatValidation     *PublishFormatValidation     // 结构摘要；不得包含正文或 HTML
	PreSubmitDiagnostic  *PublishPreSubmitDiagnostic  // 内部阶段摘要；不得包含正文或 URL
	PostSubmitDiagnostic *PublishPostSubmitDiagnostic // 最终提交后内部摘要；仅固定枚举
}

type PublishPostSubmitDiagnostic struct {
	RequestState        string
	BusinessState       string
	Route               string
	ListSurface         string
	SubmitPhase         string
	ConfirmationState   string
	ReceiptPostID       string
	SohuResult          string
	BaijiaRoute         string
	BaijiaRequestState  string
	BaijiaBusinessState string
	BaijiaArticleLink   string
	BaijiaStatusMarker  string
}

type PublishBodyAttemptDiagnostic struct {
	Strategy          string
	TerminalStage     string
	ErrorType         string
	ExpectedStructure map[string]int
	ActualStructure   map[string]int
	SaveReceipt       *bool
	DraftReloaded     *bool
}

type PublishToutiaoDeclarationProbe struct {
	VisibleMatches string
	Owners         string
	Attached       string
	Visible        string
	Enabled        string
	Occlusion      string
	CheckedBefore  string
	CheckedAfter   string
}

type PublishPreSubmitDiagnostic struct {
	Stage                     string
	FailureSubstage           string
	FinalRequestStatus        string
	FinalReceiptStatus        string
	Attempts                  []PublishBodyAttemptDiagnostic
	NavigatedAfterSave        *bool
	EditorReacquired          *bool
	EditorNavigationResult    string
	WordSyncState             string
	FrameCountBucket          string
	ImageToolbarResult        string
	ImageToolbarReason        string
	ImageToolbarEditorBucket  string
	ImageToolbarButtonBucket  string
	ImageToolbarVisibleBucket string
	DeclarationProbe          *PublishToutiaoDeclarationProbe
	SohuNavigation            *PublishSohuNavigationDiagnostic
	BaijiaEditorShape         *PublishBaijiaEditorShape
	BaijiaServerProbe         *PublishBaijiaServerProbe
}

type PublishBaijiaServerProbe struct {
	WritePayloadMatch   string
	WriteHTTP2xx        string
	ReloadReadBodyMatch string
	Contract            string
}

type PublishBaijiaEditorShape struct {
	RouteQuery        string
	EduiCount         string
	IframeCount       string
	BodyCount         string
	BodyWritable      string
	TopOtherEditables string
	ParentUE          string
	ParentV2          string
	ChildUE           string
	ChildV2           string
	BoundInstances    string
	PageErrors        string
}

type PublishSohuNavigationDiagnostic struct {
	DirectRoute               string
	DirectStatus              string
	ManagementRoute           string
	ManagementStatus          string
	MatrixState               string
	AccountBinding            string
	EntryCandidates           string
	AfterClickRoute           string
	NewEditorTabs             string
	TitleCandidates           string
	BodyEditors               string
	DirectRootState           string
	DirectFrameCount          string
	DirectTitleCandidates     string
	DirectEntryCandidates     string
	ManagementRootState       string
	ManagementFrameCount      string
	ManagementTitleCandidates string
	ManagementEntryCandidates string
}

type PublishFormatValidation struct {
	Strategy          string
	Capability        string
	ExpectedStructure map[string]int
	ActualStructure   map[string]int
	TextCoverage      float64
	FormatPreserved   bool
	DraftReloaded     bool
	Reason            string
}

// HealthReport 保活检测结果。
//
// JSON tag 必须小写 — 前端 (portal-web/admin-web) 读的是 data?.status / data?.note,
// 没 tag 时 Go 默认序列化为大写,前端永远拿到 undefined,呈现为"状态未知"且无 note 详情。
type HealthReport struct {
	OK        bool   `json:"ok"`
	Status    string `json:"status"` // healthy / expired / banned / rate_limited / unknown
	Note      string `json:"note"`
	QuotaLeft int    `json:"quota_left"` // -1=未知
	// AccountName 健康检测时顺带抓到的平台真实账号昵称(best-effort,空=没抓到)。
	// 「粘贴 Cookie 添加账号」用它作账号备注名的回落(用户没自定义备注时)。
	AccountName      string `json:"account_name"`
	AuthorProbeState string `json:"author_probe_state,omitempty"`
}

// PostStats 阅读/点赞等(后续 publish/stats 域用)。
type PostStats struct {
	Views    int64
	Likes    int64
	Comments int64
	Shares   int64
	UpdateAt time.Time
}

// Publisher 平台适配器统一接口。
//
// 所有方法的错误必须满足 errors.Is(err, ErrXxx) 之一(或包装它)。
type Publisher interface {
	Code() string
	Name() string

	Login(ctx context.Context, account *Account, opts LoginOpts) (CookieBundle, error)
	CheckHealth(ctx context.Context, account *Account) (HealthReport, error)
	Publish(ctx context.Context, account *Account, article *Article, opts PublishOpts) (PublishResult, error)
	FetchStats(ctx context.Context, account *Account, platformPostID string) (PostStats, error)
}
