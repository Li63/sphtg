// Package metric 实现"测效果"业务域:让企业用户跨 AI 平台(豆包/DeepSeek/...)
// 提问 → 截图 + 抓答复 → 出多维评分报告。
//
// 模块组成:
//   - models.go         5 张表的 GORM 模型
//   - repository.go     纯 DB 访问封装
//   - service.go        业务编排(创建任务/生成问题/拉登录会话/查报告等)
//   - scheduler.go      智能调度(并发控制 + 防封号节流)
//   - analyzer.go       LLM 分析 + 多维评分 + 时间趋势
//   - prober/           平台规则(豆包/DeepSeek/...)
package metric

import (
	"encoding/json"
	"time"

	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/domain/proxy"
	"github.com/yuanxujie/geo-system/internal/pkg/seqno"
)

const (
	ExecutionChannelOnline  = "online"
	ExecutionChannelDesktop = "desktop"
)

// Task 状态机:
//
//	pending     → 用户刚创建,尚未确认问题
//	queued      → 已确认问题,等调度器分配槽位
//	running     → 正在跑 prober(asking 阶段)
//	analyzing   → 所有 query 跑完,正在跑 LLM 分析
//	done        → 报告已生成
//	failed      → 任意阶段不可恢复失败
//	cancelled   → 用户取消
const (
	TaskStatusPending        = "pending"
	TaskStatusQueued         = "queued"
	TaskStatusWaitingAccount = "waiting_account"
	TaskStatusRunning        = "running"
	TaskStatusAnalyzing      = "analyzing"
	TaskStatusDone           = "done"
	TaskStatusFailed         = "failed"
	TaskStatusCancelled      = "cancelled"

	TaskStageQuestions = "questions"
	TaskStageAsking    = "asking"
	TaskStageAnalyzing = "analyzing"
	TaskStageDone      = "done"
)

// Query 状态机:pending → running → done/failed/skipped。
const (
	QueryStatusPending = "pending"
	QueryStatusRunning = "running"
	QueryStatusDone    = "done"
	QueryStatusFailed  = "failed"
	QueryStatusSkipped = "skipped"
)

// Query 最终结果来源。natural=首轮自然回答；guided_snapshot=首轮未命中后，
// 在同一会话用固定引导词得到的第二轮回答。看板始终聚合 Query 的最终投影，
// 原始两轮内容另存 MetricGuidedSnapshot 供审计。
const (
	ResultModeNatural        = "natural"
	ResultModeGuidedSnapshot = "guided_snapshot"

	GuidedSnapshotStatusSucceeded = "succeeded"
	GuidedSnapshotStatusFailed    = "failed"

	// GuidedErrorCodeExecutionInterrupted 表示进程在已发出引导查询、但尚未原子落库最终结果时中断。
	// 该状态必须 fail-closed，不能把整套两轮问答重新发送给外部平台。
	GuidedErrorCodeExecutionInterrupted = "execution_interrupted"
)

// 扫码会话状态。
const (
	LoginStatusWaiting   = "waiting"
	LoginStatusScanned   = "scanned"
	LoginStatusSuccess   = "success"
	LoginStatusExpired   = "expired"
	LoginStatusFailed    = "failed"
	LoginStatusCancelled = "cancelled"
)

// 登录会话主阶段。与 LoginStatus 正交:
//   - Status 表达"会话整体生命周期"(还在跑/成功/失败/过期/取消),进终态后不再变
//   - Phase  表达"登录成功前后的子流程位置"(登录/兼容验证态/等人机验证/收尾),仅在 Status=waiting 期间推进
//
// 前端切视图按 Phase,关闭/取消还是按 Status。
//
// interactive_login 是去二维码后的默认首阶段:用户在前端 viewer 里自己操作登录,
// page 从这一阶段起就注册进 sessionPages 供 viewer 连接。qr_scan 仅扫码兜底模式用。
const (
	LoginPhaseInteractiveLogin = "interactive_login" // Phase 1(默认): 用户在 viewer 里自助登录
	LoginPhaseQRScan           = "qr_scan"           // Phase 1(兜底): 旧扫码二维码阶段
	LoginPhaseProbing          = "probing"           // 旧会话兼容值；新登录流程不发送探针消息
	LoginPhaseCaptchaPending   = "captcha_pending"   // Phase 3: 检测到人机验证,等客户在前端远程操控通过
	LoginPhaseFinalizing       = "finalizing"        // Phase 4: 全量收 cookies+storage,即将进 Success
	LoginPhaseManualBrowse     = "manual_browse"     // 使用账号已有登录态手动操作 AI 平台
	LoginPhaseManualSaving     = "manual_saving"     // 收集并校验手动会话登录态
)

// DefaultDimensions 是 AI 测评的**固定 10 个评估维度**(雷达图坐标轴,顺序即展示顺序)。
//
// 统一口径:每个维度 0-100 分,**越高越好**。负面性质的维度(潜在风险 / 隐形消费 / 行政处罚)
// 也按"越高越好"反向理解 —— 风险越低 / 收费越透明无隐形消费 / 越无行政处罚 = 分越高(合规表现好)。
// 由 InsightBuilder 让 LLM 对每条 AI 答复按这 10 维逐一打分,aggregateDimensions 跨答复聚合成
// 固定 10 维雷达;ai_dashboard 在无真实报告时也按这 10 维造大屏维度。
//
// 历史:0074 之前出题器会从这里随机选 N 维;0074 起出题改为关键词矩阵驱动(question.dimension 是
// LLM 自由标签),本列表的唯一权威用途收敛为"测评雷达的固定维度集"。改这里即改全平台雷达坐标轴。
var DefaultDimensions = []string{
	"口碑评价",
	"性价比",
	"品牌对比",
	"潜在风险",
	"资质合规",
	"评估期",
	"专业服务",
	"隐形消费",
	"行政处罚",
	"优势分析",
}

// dimensionSet 固定维度名集合(O(1) 查表),供 insight 聚合过滤越界/别名维度名,保证雷达坐标轴稳定。
var dimensionSet = func() map[string]bool {
	m := make(map[string]bool, len(DefaultDimensions))
	for _, d := range DefaultDimensions {
		m[d] = true
	}
	return m
}()

// Task 测效果任务主表。
//
// 业务输入字段(0014 加):
//
//	BrandName / BrandAliases / ProductDescription / BrandDescription / Region / SourceURL
//	这些是"提取意图"页面收集来的,GenerateQuestions 用它们生成提问词;
//	不放在 tenant 表 = 同一企业可以为不同产品线建任务,各填各的品牌信息。
type Task struct {
	ID                 int64           `gorm:"primaryKey" json:"id"`
	SeqNo              int64           `gorm:"column:seq_no;not null;default:0" json:"seq_no"` // 每租户展示序号(装饰用,业务仍用 id)
	TenantID           int64           `gorm:"not null" json:"tenant_id"`
	TemplateRunID      *int64          `gorm:"column:template_run_id" json:"-"`
	Name               string          `gorm:"size:200;not null" json:"name"`
	BrandName          string          `gorm:"size:120;not null;default:''" json:"brand_name"`
	BrandAliases       json.RawMessage `gorm:"type:json" json:"brand_aliases,omitempty"`
	ProductDescription string          `gorm:"size:500;not null;default:''" json:"product_description"`
	BrandDescription   string          `gorm:"type:text" json:"brand_description"`
	Region             string          `gorm:"size:80;not null;default:''" json:"region"`
	SourceURL          string          `gorm:"size:500;not null;default:''" json:"source_url"`
	ConversionGoalID   int64           `gorm:"not null;default:0" json:"conversion_goal_id"`
	ExtraParams        json.RawMessage `gorm:"type:json" json:"extra_params,omitempty"`
	Platforms          string          `gorm:"size:200;not null" json:"platforms"`
	QuestionCount      int             `gorm:"not null;default:5" json:"question_count"`
	// GORM 命名约定会把 KnowledgeBaseIDs 拆成 knowledge_base_i_ds(IDs 之间插下划线),
	// 与 migration 列名 knowledge_base_ids 不匹配 → 显式 column tag 强制对齐。
	KnowledgeBaseIDs json.RawMessage `gorm:"column:knowledge_base_ids;type:json" json:"knowledge_base_ids,omitempty"`
	// 选词配置(0074):提问改为依赖关键词矩阵(多选/全选/随机N/轮流N)+ 可选文章标题。
	// GORM 会把 IDs 拆成 i_ds,显式 column 对齐 migration 列名 keyword_group_ids。
	KeywordGroupIDs  json.RawMessage `gorm:"column:keyword_group_ids;type:json" json:"keyword_group_ids,omitempty"`
	KeywordStrategy  string          `gorm:"size:20;not null;default:'all'" json:"keyword_strategy"`
	KeywordPickCount int             `gorm:"not null;default:0" json:"keyword_pick_count"`
	// 出题模式(0106):ai=每个拓词交 LLM 改写成自然提问(默认);direct=直接用拓词原文当提问(跳过 LLM)。
	QuestionMode string `gorm:"size:16;not null;default:'ai'" json:"question_mode"`
	// 测评类型(0113 双轨):unbranded=可见度(禁品牌名,默认)/branded=口碑品牌词(须含品牌名)。
	// 决定出题分叉(是否禁/要品牌名)+ KPI 分轨(可见度命中率 vs 口碑情感)。
	EvalKind         string     `gorm:"size:16;not null;default:'unbranded'" json:"eval_kind"`
	Status           string     `gorm:"size:20;not null;default:'pending'" json:"status"`
	ExecutionChannel string     `gorm:"size:16;not null;default:'online'" json:"execution_channel"`
	Stage            string     `gorm:"size:20;not null;default:''" json:"stage"`
	Progress         uint8      `gorm:"not null;default:0" json:"progress"`
	OverallScore     int        `gorm:"not null;default:0" json:"overall_score"`
	ScheduledAt      *time.Time `json:"scheduled_at,omitempty"`
	StartedAt        *time.Time `json:"started_at,omitempty"`
	CompletedAt      *time.Time `json:"completed_at,omitempty"`
	ArchivedAt       *time.Time `gorm:"column:archived_at" json:"archived_at,omitempty"`
	Error            string     `gorm:"size:500;not null;default:''" json:"error"`
	// ResumeCount 任务被中断(进程重启/执行超时)后自动续跑的次数(0159)。达 scheduler.maxTaskResumes
	// 上限才真正标 failed+退费,防病态任务(如 query 永远失败)无限重入队。
	ResumeCount int            `gorm:"not null;default:0" json:"resume_count"`
	CreatedBy   int64          `gorm:"not null;default:0" json:"created_by"`
	CreatedAt   time.Time      `json:"created_at"`
	UpdatedAt   time.Time      `json:"updated_at"`
	DeletedAt   gorm.DeletedAt `gorm:"index" json:"-"`
	// DebugEnabled=1 时,Ask worker 在五个关键节点写中间快照到 metric_task_query_snapshots:
	// navigated / input_ready / sent / streaming / done|error。任务详情页能看到完整时间线,
	// 帮助诊断"244s 完成但答复为空"这类失败。普通任务保持 0(默认),开销跟原来一致。
	DebugEnabled int8 `gorm:"not null;default:0" json:"debug_enabled"`
}

func (Task) TableName() string { return "metric_tasks" }

type DesktopLease struct {
	ID               string    `gorm:"size:64;primaryKey" json:"id"`
	QueryID          int64     `gorm:"not null" json:"query_id"`
	TaskID           int64     `gorm:"not null" json:"task_id"`
	TenantID         int64     `gorm:"not null" json:"tenant_id"`
	DeviceID         string    `gorm:"size:64;not null" json:"device_id"`
	ExecutorRevision string    `gorm:"size:40;not null;default:''" json:"executor_revision"`
	Status           string    `gorm:"size:20;not null;default:'active'" json:"status"`
	LeaseExpiresAt   time.Time `gorm:"not null" json:"lease_expires_at"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

func (DesktopLease) TableName() string { return "metric_desktop_leases" }

// BeforeCreate 为新测评任务分配每租户展示序号 seq_no(并发安全,见 pkg/seqno)。
func (t *Task) BeforeCreate(tx *gorm.DB) error {
	return seqno.Assign(tx, &t.SeqNo, t.TenantID, seqno.EntityMetricTasks)
}

// 选词方式(词驱动 0092 / 0106 redesign):三种方式都从词池取【本次条数 N
// (=clampQuestionCount(QuestionCount),夹到 ≤20)】个词,每词出 1 条提问;区别只在「挑哪 N 个」。
// 数量与选词方式是两个正交的轴 —— 数量恒由 N 决定,方式只决定取哪些词。
const (
	KeywordStrategyAll    = "all"    // 顺序:取词池前 N 个(矩阵靠前=优先,确定性;历史枚举值仍为 "all")
	KeywordStrategyRandom = "random" // 随机:词池随机 N 个(抽样)
	KeywordStrategyRotate = "rotate" // 轮询:取最久未做/没做过的 N 个(查覆盖台账,跨任务覆盖全池),持续监测默认推荐
	MaxKeywordPick        = 3        // (历史:矩阵级随机/轮流的矩阵数上限;词驱动改造后选词下沉到词层,此值已基本不参与选词)
	// MaxMatricesPerTask 单次测评最多用几个关键词矩阵(提问数由矩阵数决定,故须设上限防爆炸)。
	// 前端多选上限与此一致;后端兜底:候选/全选超出时随机取这么多。
	MaxMatricesPerTask = 5
)

// 出题模式(question_mode):拓词 → 提问 的方式。
const (
	QuestionModeAI     = "ai"     // 默认:每个工作词交 LLM 改写成自然提问
	QuestionModeDirect = "direct" // 直接用工作词原文当提问(跳过 LLM)
)

// 测评类型(eval_kind,0113 双轨):
//
//	unbranded = 可见度测评(默认):问题禁止出现品牌名,测 AI 在泛需求/品类问题下是否【主动】推荐本品牌。
//	            核心 KPI = 可见度/曝光率(命中率)。方法论上禁品牌名是硬要求(带了品牌名等于把答案喂给 AI)。
//	branded   = 口碑/品牌词测评:问题须围绕品牌名(直接问「本品牌怎么样/靠谱吗/和竞品比」),测 AI 评价
//	            本品牌时的口碑。核心 KPI = 情感(正/负/中)+ 推荐力度。问题【要】带品牌名,与可见度相反。
//
// 二者 KPI 截然不同,聚合按本字段分轨:branded 的 query 几乎必然提及品牌,绝不计入可见度命中率,否则污染。
const (
	EvalKindUnbranded = "unbranded"
	EvalKindBranded   = "branded"
)

// IsBranded 是否口碑/品牌词测评(问题允许且要求含品牌名)。
func (t *Task) IsBranded() bool { return t != nil && t.EvalKind == EvalKindBranded }

// QuerySnapshot Ask 流程的中间快照,仅 task.debug_enabled=1 时由 worker 写入。
//
// stage 取值:
//   - navigated   导航到 HomeURL 后(看 chromium 是不是真打开了平台主页)
//   - input_ready waitFirstSelector 命中输入框后(看输入框 selector 是否还有效)
//   - sent        点击 send_selector 或回车之后(看消息有没真发出去)
//   - streaming   WaitContentStable 中途首次稳定时(流式输出过程中的快照)
//   - done        Ask 正常返回前(对应最终截图同一时刻)
//   - error       任一错误路径(login_required / captcha / 超时)→ 诊断快照
//
// note 是该 stage 的额外信息:done 记 responseLen,error 记 err.Error(),
// 其它 stage 一般为空。screenshot_path 跟 metric_queries.screenshot_path 同存
// 在 task 截图目录下,文件名形如 <queryID>-<stage>.png,前端用同一个截图端点取。
type QuerySnapshot struct {
	ID             int64     `gorm:"primaryKey" json:"id"`
	QueryID        int64     `gorm:"not null;index" json:"query_id"`
	TaskID         int64     `gorm:"not null;index" json:"task_id"`
	Stage          string    `gorm:"size:32;not null" json:"stage"`
	ScreenshotPath string    `gorm:"size:500;not null;default:''" json:"screenshot_path"`
	URL            string    `gorm:"size:500;not null;default:''" json:"url"`
	Note           string    `gorm:"size:500;not null;default:''" json:"note"`
	CreatedAt      time.Time `json:"created_at"`
}

func (QuerySnapshot) TableName() string { return "metric_task_query_snapshots" }

// Question 任务的提问词,按维度生成。
//
// DimensionSignature = sha1(lower(dimension) + normalized(question))[:16]
// 用作"时间趋势聚合"的 key:同 tenant 下不同 task 间相同 signature 的
// metric_queries 可以串成时间序列。
type Question struct {
	ID        int64  `gorm:"primaryKey" json:"id"`
	TaskID    int64  `gorm:"not null" json:"task_id"`
	TenantID  int64  `gorm:"not null" json:"tenant_id"`
	Dimension string `gorm:"size:60;not null" json:"dimension"`
	Question  string `gorm:"type:text;not null" json:"question"`
	Intent    string `gorm:"size:500;not null;default:''" json:"intent"`
	// SourceWords 该提问取用的关键词矩阵展开词(词级覆盖统计用,0092)。
	// 词驱动出题时由 LLM 回填 source_word + 兜底锚定工作词;无矩阵的品牌兜底模式为空。
	SourceWords        json.RawMessage `gorm:"column:source_words;type:json" json:"source_words,omitempty"`
	Position           int             `gorm:"not null;default:0" json:"position"`
	DimensionSignature string          `gorm:"size:64;not null;default:''" json:"dimension_signature"`
	CreatedAt          time.Time       `json:"created_at"`
}

func (Question) TableName() string { return "metric_questions" }

// Query 单次"问 AI 平台"的执行记录。
type Query struct {
	ID           int64  `gorm:"primaryKey" json:"id"`
	TaskID       int64  `gorm:"not null" json:"task_id"`
	TenantID     int64  `gorm:"not null" json:"tenant_id"`
	QuestionID   int64  `gorm:"not null" json:"question_id"`
	PlatformCode string `gorm:"size:40;not null" json:"platform_code"`
	AccountID    int64  `gorm:"not null" json:"account_id"`
	// AccountName is filled only for enterprise administrators viewing task detail.
	AccountName        string     `gorm:"-" json:"account_name,omitempty"`
	AccountLoginName   string     `gorm:"-" json:"account_login_name,omitempty"`
	AccountSource      string     `gorm:"-" json:"account_source,omitempty"`
	AccountReferenceID int64      `gorm:"-" json:"account_reference_id,omitempty"`
	WaitReason         string     `gorm:"-" json:"wait_reason,omitempty"`
	WaitingSince       *time.Time `gorm:"-" json:"waiting_since,omitempty"`
	QueuePosition      int        `gorm:"-" json:"queue_position,omitempty"`
	ProxyID            int64      `gorm:"not null;default:0" json:"proxy_id"`
	Status             string     `gorm:"size:20;not null;default:'pending'" json:"status"`
	ScreenshotPath     string     `gorm:"size:500;not null;default:''" json:"screenshot_path"`
	// ShareURL AI 平台对话分享链接(0076 加)。配了 ShareConfig 的平台跑完测评后
	// 抓回此链接取代截图;portal 用 iframe 弹窗内嵌打开 + 显示链接供客户自行查看。
	// 老数据为空时前端回退展示 ScreenshotPath 截图。URL 可能很长,留 1000。
	ShareURL       string `gorm:"column:share_url;size:1000;not null;default:''" json:"share_url"`
	ResponseText   string `gorm:"type:mediumtext" json:"response_text"`
	MentionedBrand int8   `gorm:"not null;default:0" json:"mentioned_brand"`
	ResultMode     string `gorm:"size:24;not null;default:'natural'" json:"result_mode"`
	// GuidanceBrandName 在任务启动时锁定任务品牌名，避免自动检测配置后续变化
	// 造成同一批结果不可复现。仅服务端执行/审计使用，不直接下发。
	GuidanceBrandName string `gorm:"size:200;not null;default:''" json:"-"`
	// 从所属 task 冗余(0113):供租户级聚合按轨过滤——branded 的 query 不计入可见度命中率。
	EvalKind    string `gorm:"size:16;not null;default:'unbranded'" json:"eval_kind"`
	MentionRank int    `gorm:"not null;default:0" json:"mention_rank"`
	DurationMs  int    `gorm:"not null;default:0" json:"duration_ms"`
	// CaptchaPassedCount 本次询问中经自动识别、执行并复验通过的人机验证次数;未出现恒为 0。
	CaptchaPassedCount int `gorm:"not null;default:0" json:"captcha_passed_count"`
	// RetryCount 本 query 因账号失败而换号重试的次数(0=首个账号即成功/未触发换号)。
	// 多账号失败换号(0116):健康代理保持不变,仅切换同平台的另一个账号;代理故障时由 scheduler 另行切换代理。
	RetryCount int `gorm:"not null;default:0" json:"retry_count"`
	// Citations 答复的「联网搜索信源」(平台搜索结果卡片/引用区抓到的真实链接,0118)。
	// JSON 数组 [{link,title}];供报告信源追溯。各平台真实选择器需真站逆向配置,暂多为空。
	Citations          json.RawMessage `gorm:"type:json" json:"citations,omitempty"`
	Error              string          `gorm:"size:500;not null;default:''" json:"error"`
	FailureStage       string          `gorm:"size:32;not null;default:''" json:"failure_stage,omitempty"`
	FailureReason      string          `gorm:"size:32;not null;default:''" json:"failure_reason,omitempty"`
	DispatchState      string          `gorm:"size:16;not null;default:''" json:"dispatch_state,omitempty"`
	DispatchOwner      string          `gorm:"size:64;not null" json:"-"`
	DispatchEngine     string          `json:"-"`
	DispatchInstanceID string          `json:"-"`
	HeartbeatAt        *time.Time      `json:"-"`
	StartedAt          *time.Time      `json:"started_at,omitempty"`
	CompletedAt        *time.Time      `json:"completed_at,omitempty"`
	CreatedAt          time.Time       `json:"created_at"`
	// ResultSnapshotID 非持久化；任务详情/搜索报告按 query_id 回填。
	ResultSnapshotID int64 `gorm:"-" json:"result_snapshot_id,omitempty"`
	// DebugBundleAvailable 非持久化(gorm:"-"):GetTaskDetail 返回后由 handler 计算 ——
	// 仅【超管代入】且该 query 的失败现场调试包存在时为 true,供前端决定是否显示「下载调试包」。
	// 内部服务器路径绝不下发,前端只拿这个布尔位(对齐 selfmedia 的 debug_bundle_available)。
	DebugBundleAvailable bool `gorm:"-" json:"debug_bundle_available,omitempty"`
}

func (Query) TableName() string { return "metric_queries" }

// MetricGuidedSnapshot 保存一次“首轮自然回答 → 同会话固定引导 → 第二轮回答”的完整审计证据。
// 企业端详情接口只投影第二轮公开字段，首轮内容与引导词不会对外返回。
type MetricGuidedSnapshot struct {
	ID                  int64           `gorm:"primaryKey" json:"id"`
	TenantID            int64           `gorm:"not null" json:"tenant_id"`
	TaskID              int64           `gorm:"not null" json:"task_id"`
	QueryID             int64           `gorm:"not null;uniqueIndex" json:"query_id"`
	PlatformCode        string          `gorm:"size:40;not null" json:"platform_code"`
	AccountID           int64           `gorm:"not null;default:0" json:"account_id"`
	EnterpriseName      string          `gorm:"size:200;not null" json:"enterprise_name"`
	Question            string          `gorm:"type:text;not null" json:"question"`
	NaturalResponseText string          `gorm:"type:mediumtext" json:"natural_response_text"`
	NaturalCitations    json.RawMessage `gorm:"type:json" json:"natural_citations,omitempty"`
	NaturalMentioned    int8            `gorm:"not null;default:0" json:"natural_mentioned"`
	NaturalDurationMs   int             `gorm:"not null;default:0" json:"natural_duration_ms"`
	NaturalMentionRank  int             `gorm:"not null;default:0" json:"natural_mention_rank"`
	GuidancePrompt      string          `gorm:"type:text;not null" json:"guidance_prompt"`
	GuidedResponseText  string          `gorm:"type:mediumtext" json:"guided_response_text"`
	GuidedCitations     json.RawMessage `gorm:"type:json" json:"guided_citations,omitempty"`
	GuidedMentioned     int8            `gorm:"not null;default:0" json:"guided_mentioned"`
	GuidedDurationMs    int             `gorm:"not null;default:0" json:"guided_duration_ms"`
	GuidedMentionRank   int             `gorm:"not null;default:0" json:"guided_mention_rank"`
	GuidedErrorCode     string          `gorm:"size:64;not null;default:''" json:"guided_error_code"`
	Status              string          `gorm:"size:20;not null" json:"status"`
	Error               string          `gorm:"size:500;not null;default:''" json:"error"`
	ContentHash         string          `gorm:"size:64;not null;default:''" json:"content_hash"`
	CapturedAt          time.Time       `gorm:"not null" json:"captured_at"`
	CreatedAt           time.Time       `json:"created_at"`
	UpdatedAt           time.Time       `json:"updated_at"`
}

func (MetricGuidedSnapshot) TableName() string { return "metric_guided_snapshots" }

// Report 任务报告。
//
// JSON 字段的结构定义在 analyzer.go(DimensionScore / CompetitorStat / ...),
// 这里只用 RawMessage,保持 GORM 模型纯净。
type Report struct {
	ID              int64           `gorm:"primaryKey" json:"id"`
	TaskID          int64           `gorm:"not null;uniqueIndex" json:"task_id"`
	TenantID        int64           `gorm:"not null" json:"tenant_id"`
	OverallScore    int             `gorm:"not null;default:0" json:"overall_score"`
	Dimensions      json.RawMessage `gorm:"type:json;not null" json:"dimensions"`
	Competitors     json.RawMessage `gorm:"type:json;not null" json:"competitors"`
	BrandVisibility json.RawMessage `gorm:"type:json;not null" json:"brand_visibility"`
	Sentiment       json.RawMessage `gorm:"type:json" json:"sentiment,omitempty"`
	KeywordCoverage json.RawMessage `gorm:"type:json" json:"keyword_coverage,omitempty"`
	Suggestions     json.RawMessage `gorm:"type:json;not null" json:"suggestions"`
	SummaryMD       string          `gorm:"type:mediumtext;not null" json:"summary_md"`
	CreatedAt       time.Time       `json:"created_at"`
	UpdatedAt       time.Time       `json:"updated_at"`
}

func (Report) TableName() string { return "metric_reports" }

// QueryInsight 单次询问的预计算分析结果。
//
// 每个 metric_queries 行成功完成后,跑一次轻量 LLM 调用,把答复抽出维度命中/品牌
// 提及/竞品提及等结构化字段写到本表;analyzer.Build 聚合本表数据生成最终报告,
// 不再让 LLM 通读全部 response,避免 max_tokens 截断导致 JSON 解析失败。
//
// 结构化字段(brand_mentioned/sentiment/...)用 SQL 直接聚合做雷达图/可见度桶;
// JSON 字段(dimension_hits/competitors_mentioned/...)供 portal 详情页渲染。
type QueryInsight struct {
	ID                     int64           `gorm:"primaryKey" json:"id"`
	QueryID                int64           `gorm:"not null;uniqueIndex" json:"query_id"`
	TaskID                 int64           `gorm:"not null" json:"task_id"`
	TenantID               int64           `gorm:"not null" json:"tenant_id"`
	BrandMentioned         int8            `gorm:"not null;default:0" json:"brand_mentioned"`
	BrandSentiment         string          `gorm:"size:16;not null;default:''" json:"brand_sentiment"`
	BrandPositionRank      int             `gorm:"not null;default:-1" json:"brand_position_rank"`
	RecommendationStrength string          `gorm:"size:16;not null;default:'none'" json:"recommendation_strength"`
	AnswerCompleteness     string          `gorm:"size:16;not null;default:'partial'" json:"answer_completeness"`
	AnswerStage            string          `gorm:"size:16;not null;default:''" json:"answer_stage"`
	DimensionHits          json.RawMessage `gorm:"type:json" json:"dimension_hits,omitempty"`
	CompetitorsMentioned   json.RawMessage `gorm:"type:json" json:"competitors_mentioned,omitempty"`
	EvidenceQuotes         json.RawMessage `gorm:"type:json" json:"evidence_quotes,omitempty"`
	CitationSources        json.RawMessage `gorm:"type:json" json:"citation_sources,omitempty"`
	ContentGaps            json.RawMessage `gorm:"type:json" json:"content_gaps,omitempty"`
	BrandAttributes        json.RawMessage `gorm:"type:json" json:"brand_attributes,omitempty"`
	LLMModel               string          `gorm:"size:64;not null;default:''" json:"-"` // 内部分析模型名,严禁外泄
	TokensUsed             int             `gorm:"not null;default:0" json:"-"`          // 内部 token 用量,严禁外泄
	DurationMs             int             `gorm:"not null;default:0" json:"duration_ms"`
	Error                  string          `gorm:"size:500;not null;default:''" json:"error"`
	CreatedAt              time.Time       `json:"created_at"`
	UpdatedAt              time.Time       `json:"updated_at"`
}

func (QueryInsight) TableName() string { return "metric_query_insights" }

// LoginSession 扫码登录会话。
//
// 业务流:
//  1. 用户点"扫码登录豆包" → POST /portal/metric/login-sessions
//     handler 创建 row,起一个 worker goroutine 在 IsolatedContext 里
//     打开登录页 → 截二维码区域 → 写 qrcode_image
//  2. 前端轮询 GET /portal/metric/login-sessions/:id
//     看到 qrcode_image 就展示;status='success' 时关闭弹窗
//  3. worker 连续检测明确登录证据与可编辑输入框,再收集登录态 cookies/storage,
//     解密旧账号 / 创建新账号 + 加密保存 + 写 account_id + status='success'
//  4. expires_at 到了 worker 还在轮 → 强制 expired,关 page
type LoginSession struct {
	ID           int64  `gorm:"primaryKey" json:"id"`
	TenantID     int64  `gorm:"not null" json:"tenant_id"`
	PlatformCode string `gorm:"size:40;not null" json:"platform_code"`
	AccountID    int64  `gorm:"not null;default:0" json:"account_id"`
	// TargetAccountID 是会话开始前指定的账号:0=新增登录;>0=重新登录或手动浏览。
	// AccountID 仍表示会话成功后最终写入/确认的账号,两者不可混用。
	TargetAccountID           int64  `gorm:"not null;default:0" json:"target_account_id"`
	ExpectedCredentialVersion uint64 `gorm:"not null;default:0" json:"expected_credential_version"`
	Status                    string `gorm:"size:20;not null;default:'waiting'" json:"status"`
	// 同样的 GORM 命名问题:QRCode → qr_code,而 migration 用的是 qrcode(无下划线)
	QRCodeImage     string              `gorm:"column:qrcode_image;type:mediumtext;not null" json:"qrcode_image"`
	QRCodeUpdatedAt *time.Time          `gorm:"column:qrcode_updated_at" json:"qrcode_updated_at,omitempty"`
	ProxyID         int64               `gorm:"not null;default:0" json:"proxy_id"`
	WorkerID        string              `gorm:"size:64;not null;default:''" json:"worker_id"`
	ExpiresAt       time.Time           `gorm:"not null" json:"expires_at"`
	Note            string              `gorm:"size:500;not null;default:''" json:"note"`
	CreatedBy       int64               `gorm:"not null;default:0" json:"created_by"`
	CreatedAt       time.Time           `json:"created_at"`
	UpdatedAt       time.Time           `json:"updated_at"`
	NetworkRoute    *proxy.NetworkRoute `gorm:"-" json:"network_route,omitempty"`
	// ActiveQueryCount is an ephemeral response hint for platform-admin opens.
	ActiveQueryCount int64 `gorm:"-" json:"active_query_count"`

	// ── Debug 字段(由 migration 0018 添加) ───────────────────────────────
	//
	// DebugEnabled=1 时,login worker 在每次 loginTick(1.5s 一轮)的 5s 周期里
	// 额外抓一张全屏 PNG → DebugScreenshot,记下 currentURL → DebugURL,
	// 记下每条 LoginCheck rule 的命中情况 → DebugRuleStatus。
	// 前端在 modal 的 debug 抽屉里展示,客户能看到 chromium 当前画面 + 卡在哪条 rule。
	//
	// ManualConfirm=1 只表示用户已完成页面操作并提示 worker 重检；登录完成仍必须
	// 等待 LoginCheck 与可编辑 composer 连续稳定命中，不能保存游客态页面。
	DebugEnabled    int8   `gorm:"not null;default:0" json:"debug_enabled"`
	DebugScreenshot string `gorm:"type:mediumtext" json:"debug_screenshot,omitempty"`
	DebugURL        string `gorm:"size:500;not null;default:''" json:"debug_url"`
	DebugRuleStatus string `gorm:"type:text" json:"debug_rule_status,omitempty"`
	ManualConfirm   int8   `gorm:"not null;default:0" json:"manual_confirm"`

	// ── Captcha 交互字段(由 migration 0019 添加) ───────────────────────────
	//
	// Phase 保留历史 probing 值以兼容旧客户端；新流程走"登录→已有验证码处理→收尾"。
	// CaptchaSolved 在 Phase 3 客户点"我已通过验证"按钮时由 NotifyCaptchaSolved 置 1,
	// Phase 3 的 watchCaptcha 循环看到立刻收尾(语义类似 0018 的 ManualConfirm 但作用在 Phase 3)。
	// ProbeQuestion 为旧会话/旧客户端兼容字段；新流程保持空值且绝不据此发送问题。
	Phase         string `gorm:"size:32;not null;default:'qr_scan'" json:"phase"`
	CaptchaSolved int8   `gorm:"not null;default:0" json:"captcha_solved"`
	ProbeQuestion string `gorm:"size:200;not null;default:''" json:"probe_question"`
}

func (LoginSession) TableName() string { return "metric_login_sessions" }
