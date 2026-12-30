// portal-web 端的 metric(测效果)API 客户端。
//
// 与 server 端 internal/app/handlers/metric.go 路由一一对应:
//   POST   /api/v1/portal/metric/tasks                          创建任务
//   GET    /api/v1/portal/metric/tasks                          列表
//   GET    /api/v1/portal/metric/tasks/:id                      详情(含 questions/queries/report)
//   DELETE /api/v1/portal/metric/tasks/:id                      删除未执行草稿
//   PATCH  /api/v1/portal/metric/tasks/:id/archive              归档/恢复已执行任务
//   POST   /api/v1/portal/metric/tasks/:id/generate-questions   AI 生成提问词
//   PUT    /api/v1/portal/metric/tasks/:id/questions            编辑后整批替换
//   POST   /api/v1/portal/metric/tasks/:id/start                确认问题后启动
//   POST   /api/v1/portal/metric/login-sessions                 创建扫码登录会话
//   GET    /api/v1/portal/metric/login-sessions/:id             轮询扫码状态(拿二维码)
//   GET    /api/v1/portal/metric/platforms                      支持的平台列表
//   GET    /api/v1/portal/metric/trend?signature=&limit=        跨任务时间趋势
//   ── 自动评测任务模板 ──
//   GET    /api/v1/portal/metric/automation-templates
//   POST   /api/v1/portal/metric/automation-templates
//   PUT    /api/v1/portal/metric/automation-templates/:id
//   PATCH  /api/v1/portal/metric/automation-templates/:id/enabled
//   DELETE /api/v1/portal/metric/automation-templates/:id
//
// 设计原则:**严格不暴露 LLM/token 等技术词**(见 MEMORY.md feedback)。
// 字段命名走业务语义:"提问词"而不是 prompt,"答复"而不是 response。
import http from './client'

// ── 状态机常量 ─────────────────────────────────────────────────

export type TaskStatus =
  | 'pending'
  | 'queued'
  | 'waiting_account'
  | 'running'
  | 'analyzing'
  | 'done'
  | 'failed'
  | 'cancelled'

export type TaskStage = 'questions' | 'asking' | 'analyzing' | 'done'

export type QueryStatus = 'pending' | 'running' | 'done' | 'failed' | 'skipped'

// natural=平台首次自然回答;guided_snapshot=首次未命中后在同一会话内引导生成的最终回答。
// 历史数据可能不返回该字段,前端统一按 natural 处理。
export type MetricResultMode = 'natural' | 'guided_snapshot'

export type LoginSessionStatus =
  | 'waiting'
  | 'scanned'
  | 'success'
  | 'expired'
  | 'failed'
  | 'cancelled'

export type ReviewStatus = 'pending' | 'approved' | 'rejected'

// ── 模型 ──────────────────────────────────────────────────────

export interface MetricTask {
  id: number
  tenant_id: number
  name: string
  brand_name: string
  brand_aliases?: string[]
  product_description: string
  brand_description: string
  region: string
  source_url: string
  conversion_goal_id: number
  extra_params?: Record<string, string>
  platforms: string
  question_count: number
  knowledge_base_ids?: number[]
  keyword_group_ids?: number[]
  keyword_strategy?: string
  keyword_pick_count?: number
  question_mode?: string
  eval_kind?: 'unbranded' | 'branded' // 测评类型(0113):unbranded=可见度/branded=口碑品牌词
  execution_channel?: 'online' | 'desktop'
  status: TaskStatus
  stage: TaskStage
  progress: number
  overall_score: number
  scheduled_at?: string
  started_at?: string
  completed_at?: string
  error: string
  // 归档是任务列表可见性状态,不改变任务执行状态,也不影响结果聚合。
  archived_at?: string
  created_by: number
  created_at: string
  updated_at: string
  // debug_enabled=1 时,Ask worker 在五个关键节点写中间快照;任务详情页有 debug 时间线
  debug_enabled?: number
}

// QuerySnapshot Ask debug 时间线一条 — 跟后端 metric_task_query_snapshots 表对应
export interface QuerySnapshot {
  id: number
  query_id: number
  task_id: number
  stage: string // navigated/input_ready/sent/streaming/done/error
  screenshot_path: string
  url: string
  note: string
  created_at: string
}

// QueryInsight per-query LLM 单点分析结果。
//
// 每个成功的 query 跑一次轻量 LLM,把答复抽出维度命中/品牌提及/竞品/引用源/
// 内容缺口等结构化字段;analyzer.Build 聚合这些 insight 生成最终报告。
// 这个接口供 portal 任务详情页"按 query 钻取"使用。
export interface InsightDimensionHit {
  dimension: string
  score: number
  evidence: string
}

export interface InsightCompetitorMention {
  name: string
  sentiment: string // positive/neutral/negative
  position_rank: number
  first_offset: number
  advantages: string[]
}

export interface QueryInsight {
  id: number
  query_id: number
  task_id: number
  tenant_id: number
  brand_mentioned: number
  brand_sentiment: '' | 'positive' | 'neutral' | 'negative'
  brand_position_rank: number
  recommendation_strength: 'strong' | 'weak' | 'none' | 'negative'
  answer_completeness: 'full' | 'partial' | 'off_topic'
  answer_stage: '' | 'evaluation' | 'questioning' | 'decision'
  dimension_hits?: InsightDimensionHit[]
  competitors_mentioned?: InsightCompetitorMention[]
  evidence_quotes?: string[]
  citation_sources?: string[]
  content_gaps?: string[]
  brand_attributes?: string[]
  duration_ms: number
  error: string
  created_at: string
  updated_at: string
}

export interface MetricQuestion {
  id: number
  task_id: number
  tenant_id: number
  dimension: string
  question: string
  intent: string
  position: number
  dimension_signature: string
  created_at: string
}

export interface MetricQuery {
  id: number
  task_id: number
  tenant_id: number
  question_id: number
  platform_code: string
  account_id: number
  // 仅企业管理员的任务详情会返回账号当前备注名；普通成员响应不含此字段。
  account_name?: string
  account_login_name?: string
  account_source?: 'platform' | 'enterprise'
  account_reference_id?: number
  failure_stage?: string
  failure_reason?: string
  dispatch_state?: 'not_started' | 'started' | 'unknown'
  retry_count?: number
  // 未派发询问的等待信息；账号身份仍遵守任务详情权限。
  wait_reason?: 'account_busy' | 'account_cooldown' | 'manual_session' | 'proxy_cooldown' | 'capacity'
  waiting_since?: string
  queue_position?: number
  proxy_id: number
  status: QueryStatus
  screenshot_path: string
  // share_url AI 平台对话分享链接(测评改版:取代截图)。有值则前端展示链接 + iframe 弹窗内嵌打开;
  // 老数据为空时回退展示 screenshot_path 截图。
  share_url: string
  response_text: string
  mentioned_brand: number
  mention_rank: number
  result_mode?: MetricResultMode
  result_snapshot_id?: number
  duration_ms: number
  // 仅后端确认自动识别、拖动、提交并复验通过后增长;未出现验证码恒为 0。
  captcha_passed_count: number
  error: string
  started_at?: string
  completed_at?: string
  created_at: string
  // citations 联网搜索真实信源 [{title,link}](浏览器引擎从平台搜索结果卡片抓取);
  // 老数据 / 未配 citation 规则的平台为空。前端在询问记录里渲染为可点「参考来源」。
  citations?: AICitationLink[]
  // debug_bundle_available 该 query 有失败现场调试包可下载(仅超管代入时后端才置 true)。
  // 前端据此在失败记录上显示「下载调试包」;内部路径不下发,只有这个布尔位。
  debug_bundle_available?: boolean
}

// ── GEO 专业评估模型的输出结构 ───────────────────────────────

export interface DimensionScore {
  dimension: string
  score: number // 0-100,统一"越高越好"
  evidence: string
  weight?: number
  // 本维度由多少条答复打分聚合而来;0=本轮未覆盖该维度(雷达把分数显示为"—",非误读为 0 分)。
  // 历史报告无此字段(undefined),按"有数据"展示原分数。
  count?: number
}

export interface VisibilityBucket {
  platform: string
  total_queries: number
  brand_hits: number
  avg_rank: number
  rate: number
}

export interface BrandSentiment {
  total: number
  positive: number
  neutral: number
  negative: number
  by_platform?: Record<
    string,
    { positive: number; neutral: number; negative: number }
  >
}

export interface CompetitorView {
  name: string
  mention_count: number
  positive: number
  negative: number
  share: number
  avg_position: number
}

export interface StageStat {
  stage: 'evaluation' | 'questioning' | 'decision'
  brand_hits: number
  brand_positive: number
  brand_negative: number
  total_queries: number
}

export interface PlatformStageReport {
  platform: string
  stages: StageStat[]
}

export interface CitationStat {
  source: string
  count: number
  share: number
}

// ── 信源洞察(真实联网搜索链接按域名聚合 + 行动提示) ─────────────────
// 与 server internal/domain/metric/citation_intel.go 的 DTO 一一对应。
// 区别于 CitationStat(LLM 从正文抽的来源名):这里是浏览器抓的【真实可点链接】。
export interface AICitationLink {
  title: string
  link: string
}
export interface AICitationDomain {
  domain: string // 聚合键(注册域名或特殊子站 host)
  site_name: string // 可读站点名(知乎/百度百科/微信公众号…)
  count: number
  share: number // 0-1
  is_owned: boolean // 命中企业自有域(官网/自定义域名)
  platforms: string[] // 哪些 AI 平台引了它(显示名)
  samples: AICitationLink[] // 前 3 条真实样本链接
}
export interface AICitationHint {
  text: string
  action: '' | 'selfmedia' | 'media_square' | 'site' | 'knowledge'
}
export interface AICitationIntel {
  domains: AICitationDomain[]
  total: number
  owned_share: number // 自有内容被引占比 0-1
  third_share: number // 第三方占比 0-1
  summary: string
  hints: AICitationHint[]
  updated_at: string
}

export interface RecommendationDist {
  strong: number
  weak: number
  none: number
  negative: number
  total: number
}

export interface AttributeStat {
  word: string
  weight: number
}

export interface RankBucket {
  label: string
  count: number
}

export interface RankDist {
  buckets: RankBucket[]
  beyond5: number
  mentioned: number
  top1_rate: number
}

// ScoreBreakdown 综合分明细(可解释性):后端按可见度硬上限模型算出,随报告落库(老报告无此字段)。
// 可见度命中率是综合分的上限,质量系数在上限内调节;可见度 0 ⇒ 综合分 0。
export interface ScoreBreakdown {
  track: 'visibility' | 'reputation'
  score: number
  band: string
  sample_size: number
  sufficient: boolean
  visibility: number // 可见度命中率 0-1(可见度轨;硬上限)
  brand_hits: number
  total_queries: number
  position_quality: number
  sentiment_quality: number
  dimension_quality: number // 兼容旧报告;新公式固定为 0,不参与综合分
  quality_multiplier: number // 0.85 + 0.10×位置质量 + 0.05×情感质量
  positive?: number
  neutral?: number
  negative?: number
  note: string // 人类可读说明(为什么是这个分)
}

export interface BrandVisibilityWrap {
  visibility: VisibilityBucket[]
  brand_sentiment: BrandSentiment
  stage_per_platform: PlatformStageReport[]
  // 口径统一(2026-06-06):四维随任务报告落库(老报告无此字段,前端按可选处理)
  citation_sources?: CitationStat[]
  recommendation_strength?: RecommendationDist
  brand_attributes?: AttributeStat[]
  rank_distribution?: RankDist
  // 综合分明细(可解释性,见 score.go);老报告无 → 前端按可选处理。
  score_breakdown?: ScoreBreakdown
}

export interface Suggestion {
  title: string
  detail: string
  priority: 'high' | 'medium' | 'low'
}

export interface MetricReport {
  id: number
  task_id: number
  tenant_id: number
  overall_score: number
  dimensions: DimensionScore[]
  competitors: CompetitorView[]
  brand_visibility: BrandVisibilityWrap
  sentiment: BrandSentiment
  keyword_coverage?: unknown[]
  suggestions: Suggestion[]
  summary_md: string
  created_at: string
  updated_at: string
}

export interface TaskDetail {
  task: MetricTask
  questions: MetricQuestion[]
  queries: MetricQuery[]
  report?: MetricReport
  // citation_intel 任务级真实信源洞察(本任务全部 query 真实链接按域名聚合 + 行动提示);
  // 无真实信源时后端省略该字段 → 前端面板隐藏。
  citation_intel?: AICitationIntel
}

// ── 登录会话 ────────────────────────────────────────────────

// LoginSessionPhase 登录会话主阶段。
//
// 与 LoginSessionStatus 正交:status 表整体生命周期(还在跑/成功/失败/过期/取消),
// phase 表"登录前后的子流程位置"。前端按 phase 切视图,关闭/取消按 status。
//
// phase 路径(去二维码后):
//   interactive_login → 显示 <MetricInteractiveBrowser>,用户自己在画面里登录(默认首阶段)
//   probing           → 仍显示 viewer + spinner "正在验证登录态…"(豆包此阶段触发人机验证)
//   captcha_pending   → 显示 viewer,提示完成滑块/点选人机验证
//   finalizing        → 即将进 success,显示"保存中…"
//   manual_browse     → 已登录账号手动操作平台
//   manual_saving     → 收集并校验手动操作后的登录态
//   qr_scan           → 旧扫码二维码(兜底模式,默认不再走)
export type LoginSessionPhase =
  | 'interactive_login'
  | 'qr_scan'
  | 'probing'
  | 'captcha_pending'
  | 'finalizing'
  | 'manual_browse'
  | 'manual_saving'

export interface LoginSession {
  id: number
  tenant_id: number
  platform_code: string
  account_id: number
  target_account_id?: number
  status: LoginSessionStatus
  qrcode_image: string // base64
  qrcode_updated_at?: string
  proxy_id: number
  network_route: NetworkRoute
  expires_at: string
  note: string
  created_at: string
  updated_at: string
  // ── Debug 字段(debug_enabled=1 时由 login worker 每 5s 刷新) ───────────
  // 客户在 LoginScanModal 勾选"调试模式"后,这些字段会被 worker 推送实时数据;
  // 不开 debug 全部留空,UI 不展示对应面板。
  debug_enabled?: number          // 0/1
  debug_screenshot?: string       // base64 PNG(全屏)
  debug_url?: string              // 当前 chromium 页面 URL
  debug_rule_status?: string      // JSON 数组字符串:每条 rule 命中描述
  manual_confirm?: number         // 客户已点过"我已登录"按钮
  // ── Phase 2/3:人机验证字段(由 migration 0019 添加) ──────────────────────
  // 不开 viewer 也能看到 phase,前端按它切视图。captcha_solved 由"我已通过验证"
  // 按钮置 1,worker 看到立刻收尾保存账号。probe_question 仅诊断用。
  phase?: LoginSessionPhase
  captcha_solved?: number
  probe_question?: string
}

// ── 自动评测模板 ────────────────────────────────────────────

export interface MetricAutomationTemplate {
  id: number
  tenant_id: number
  name: string
  description: string
  brand_name: string
  brand_aliases?: string[]
  product_description: string
  brand_description: string
  region: string
  source_url: string
  conversion_goal_id: number
  extra_params?: Record<string, string>
  platforms: string
  question_count: number
  knowledge_base_ids?: number[]
  keyword_group_ids?: number[]
  keyword_strategy?: string
  keyword_pick_count?: number
  keyword_rotate_cursor?: number
  question_mode?: string
  eval_kind?: 'unbranded' | 'branded'
  schedule_cron: string
  last_run_at?: string
  next_run_at?: string
  review_status: ReviewStatus
  review_note: string
  reviewed_by: number
  reviewed_at?: string
  enabled: number
  created_at: string
  updated_at: string
}

// ── 平台元信息 ──────────────────────────────────────────────

export interface PlatformInfo {
  code: string
  name: string
  /** 该 tenant 是否已绑定该平台账号(扫码登录过) */
  bound?: boolean
  /** 账号健康状态:healthy / expired / banned / unknown */
  health?: string
  /** bound=false 或 health!=healthy 时,前端 tooltip 显示该理由 */
  bindable_reason?: string
  /** bound=true 时返回的账号 ID,前端拿它调"检测"按钮的 API */
  account_id?: number
  /** 平台托管模式的聚合可用性；过渡期兼容后端的三种命名。 */
  available?: boolean
  has_available_account?: boolean
  available_account_count?: number
}

export interface MetricAccountSourceResponse {
  account_source?: 'tenant' | 'platform'
  metric_account_source?: 'tenant' | 'platform'
  managed_by_platform?: boolean
  platform_managed?: boolean
}

export interface PlatformListResponse extends MetricAccountSourceResponse {
  items: PlatformInfo[]
  execution_channel?: 'online' | 'desktop'
  desktop_only_reason?: string
}

export interface MetricAccountListResponse extends MetricAccountSourceResponse {
  items: MetricAccount[]
  platforms: Record<string, string>
}

/** 平台账号保活检测结果(POST /metric/accounts/:id/check 的返回) */
export interface AccountHealthReport {
  /** 健康判定通过 = true,过期/封禁/未知 = false */
  ok?: boolean
  /** healthy / expired / banned / unknown */
  status?: string
  /** 给前端展示的文字说明 */
  note?: string
}

/** AI 测评账号(账号管理列表用;不含 cookies) */
export interface MetricAccount {
  id: number
  platform_code: string
  account_name: string
  login_name: string
  status: string // unknown / healthy / expired / banned
  last_check_at?: string | null
  last_check_note: string
  created_at: string
}

/** 当前 tenant 被分配的代理 IP 展示信息(脱敏,无 user/pass) */
export interface ProxyDisplay {
  id: number
  ip: string
  location?: string
  status: string
}

export interface NetworkRoute {
  mode: 'proxy' | 'direct'
  proxy: ProxyDisplay | null
}

// ── 时间趋势 ──────────────────────────────────────────────

export interface TrendPoint {
  task_id: number
  task_name: string
  dimension: string
  overall_score: number
  brand_mentioned: number
  total_queries: number
  created_at: string
}

// ── API ──────────────────────────────────────────────────────

export interface CreateTaskInput {
  name: string
  brand_name: string
  brand_aliases?: string[]
  // 产品说明/品牌描述/客户地域/转化目标 已从测评表单移除(提问改由 关键词矩阵+知识库+标题 驱动);
  // 后端仍保留这些字段并优雅接受空值,故前端设为可选。
  product_description?: string
  brand_description?: string
  region?: string
  source_url?: string
  conversion_goal_id?: number
  extra_params?: Record<string, string>
  platforms: string[]
  // 本次提问数(词驱动,0092):有矩阵时 = 随机/轮询取多少个词(每词 1 题);
  // all 策略下后端忽略此值(整池封顶 20);无矩阵兜底时作品牌模式提问数。
  question_count?: number
  knowledge_base_ids?: number[]
  // 选词配置(词驱动 0092):候选关键词矩阵(空=全选本企业全部)+ 策略
  //   all=整池都做(封顶20) / random=池中随机 N 词 / rotate=轮询取最久未做的 N 词(跨任务覆盖全池)。
  keyword_group_ids?: number[]
  keyword_strategy?: 'all' | 'random' | 'rotate'
  keyword_pick_count?: number
  // 出题模式(0106):ai=LLM 改写拓词成提问(默认);direct=拓词原文直接当提问。
  question_mode?: 'ai' | 'direct'
  // 测评类型(0113):unbranded=可见度(禁品牌名,默认)/branded=口碑品牌词(须含品牌名)。
  eval_kind?: 'unbranded' | 'branded'
  // 创建任务时勾选"调试模式"会传 true,后端 Ask worker 在五个关键节点写中间快照,
  // 任务详情页展示时间线;失败任务能定位卡在哪一步。普通客户不勾。
  debug?: boolean
}

export interface ListTaskParams {
  status?: TaskStatus
  kw?: string
  archived?: boolean
  page?: number
  size?: number
}

// 看板聚合数据。
// rate = brand_hits / relevant_queries(2026-05 起改用"推荐场景"口径)。
// total_queries 保留作为"询问总量",前端在 caption/tooltip 体现"覆盖度"。
export interface DashboardPlatformBucket {
  platform_code: string
  total_queries: number
  relevant_queries: number
  brand_hits: number
  rate: number
}
export interface DashboardSentiment {
  positive: number
  neutral: number
  negative: number
}
export interface DashboardMonth {
  year_month: string
  total: number
  done: number
  failed: number
}
export type DashboardKPIScopeMode = 'last_7_days' | 'latest_query' | 'empty'
export interface DashboardKPIScope {
  mode: DashboardKPIScopeMode
  start_date: string
  end_date: string
  latest_query_date: string
  sample_queries: number
  relevant_queries: number
  brand_hits: number
}
export interface DashboardSummary {
  total_tasks: number
  done_tasks: number
  running_tasks: number
  latest_score: number // 最近一次任务的分(已不在看板展示,保留向后兼容)
  latest_task_name: string
  overall_score_avg: number // 全部 done 任务"按 query 数加权"平均综合分
  scored_tasks: number // 参与加权的任务数
  platform_count: number
  brand_exposure_rate: number // brand_hits / relevant_queries (0-1)
  relevant_queries: number // 推荐场景询问总量(KPI 分母,caption 体现样本量)
  total_queries: number // 原始询问总量
  keywords_covered: number // 累计覆盖关键词数(词级覆盖台账;前端仅做显示倍率)
  optimized_keywords_total: number // 关键词矩阵展开后总词量(矩阵内去重,矩阵间不去重)
  kpi_visibility_score: number // 最近7个自然日;无数据时回退最近一次成功询问
  kpi_brand_exposure_rate: number // 与 kpi_visibility_score 使用相同询问范围
  kpi_platform_mentions: DashboardPlatformBucket[] // “各 AI 平台曝光”的近7天/最近一次平台桶
  kpi_scope: DashboardKPIScope
  platform_mentions: DashboardPlatformBucket[]
  sentiment: DashboardSentiment
  monthly_trend: DashboardMonth[]
}

// 效果总览「搜索报告」使用每条 query 的最终结果。自然结果保留平台证据;
// 引导结果只通过 snapshot_id 进入系统快照,服务端不会向快照详情泄露引导过程。
export interface MetricSearchReportItem {
  query_id: number
  snapshot_id?: number
  keyword: string
  question: string
  platform_code: string
  platform_name: string
  result_mode: MetricResultMode
  mentioned: boolean
  rank: number
  sentiment: '' | 'positive' | 'neutral' | 'negative'
  recommend: '' | 'strong' | 'weak' | 'none' | 'negative'
  citation_count: number
  completed_at: string | null
  share_url: string
  screenshot_path: string
  operation?: string
}

export interface MetricSearchReportParams {
  page?: number
  page_size?: number
  platform_code?: string
  keyword?: string
  mentioned?: 0 | 1
  result_mode?: MetricResultMode
}

export interface MetricSearchReportPage {
  items: MetricSearchReportItem[]
  total: number
  page: number
  page_size: number
}

export interface MetricGuidedSnapshot {
  question: string
  platform_code: string
  platform_name: string
  response_text: string
  citations: AICitationLink[]
  captured_at: string
}

export interface MetricSearchReportVoucher {
  question: string
  platform_code: string
  platform_name: string
  response_html: string
  citations: AICitationLink[]
}

// 平台 × 时间趋势(看板"AI 平台效果趋势"卡片)。
// metric/bucket 取值与后端 handler 白名单一致;非法值后端会落到默认。
export type PlatformTrendMetric = 'exposure_rate' | 'brand_hits' | 'total_queries' | 'positive_ratio'
export type PlatformTrendBucket = 'month' | 'week' | 'day'
export interface PlatformTrendSeries {
  platform_code: string
  total_queries: number
  points: number[] // 与 buckets 等长,缺失桶用 0 填
}
export interface PlatformTrend {
  metric: PlatformTrendMetric
  bucket: PlatformTrendBucket
  buckets: string[] // ["2025-06", ...] / ["2026-W18", ...] / ["2026-07-27", ...]
  series: PlatformTrendSeries[] // 已按 total_queries 降序
}

// AI 一键自动生成的草稿结构。
export interface AIPrefillDraft {
  name: string
  brand_name: string
  brand_aliases?: string[]
  product_description: string
  brand_description: string
  region: string
  extra_params?: Record<string, string>
  suggested_platforms?: string[]
  question_count?: number
}

// 保存自动评测配置的入参 — 对应后端 TemplateSaveReq:
// platforms 是 []string,跟数据库存储的逗号串(MetricAutomationTemplate.platforms)区分开。
export interface MetricAutomationSaveInput {
  id?: number
  name: string
  description?: string
  brand_name: string
  brand_aliases?: string[]
  product_description?: string
  brand_description?: string
  region?: string
  source_url?: string
  conversion_goal_id?: number
  extra_params?: Record<string, string>
  platforms: string[]
  // 提问条数已由后端按所用矩阵自动推导,前端不再传(保留可选以兼容)。
  question_count?: number
  knowledge_base_ids?: number[]
  // 选词配置:候选矩阵(空=全选)+ 策略(all/random/rotate 轮流)+ N。文章标题"有就自动"无需开关。
  keyword_group_ids?: number[]
  keyword_strategy?: 'all' | 'random' | 'rotate'
  keyword_pick_count?: number
  question_mode?: 'ai' | 'direct'
  eval_kind?: 'unbranded' | 'branded'
  schedule_cron: string
}

// 报告出品方品牌(屏幕报告头部用)。按租户归属解析:归属代理→代理品牌;超管直客→平台品牌;
// 均无→中性词(后端兜底,绝不回落平台真名)。与 PDF 导出 / 公开分享报告同源同口径。
export interface PublisherBrand {
  brand_name: string
  logo_url: string
}

export const metricApi = {
  listPlatforms() {
    return http.get<PlatformListResponse>('/api/v1/portal/metric/platforms')
  },

  /** 报告出品方品牌(品牌名 + logo,按租户归属):屏幕上的任务/看板报告头部展示用。 */
  publisherBranding() {
    return http.get<PublisherBrand>('/api/v1/portal/metric/publisher-branding')
  },

  /** AI 一键自动生成"提取意图"草稿,前端拿到后直接 fill 表单。 */
  aiPrefill(hint?: string) {
    return http.post<AIPrefillDraft>('/api/v1/portal/metric/ai-prefill', { hint: hint || '' })
  },

  /** 选好关键词矩阵后,返回去重词池大小(涉及多少词;诉求5)。group_ids 空=本企业全部矩阵。 */
  keywordPoolSize(groupIds: number[]) {
    return http.get<{ total: number; capped: boolean }>('/api/v1/portal/metric/keyword-pool-size', {
      params: { group_ids: (groupIds || []).join(',') },
    })
  },

  /** 效果看板一次性拿所有聚合数据。 */
  dashboardSummary() {
    return http.get<DashboardSummary>('/api/v1/portal/metric/dashboard/summary')
  },

  /** 看板"AI 平台效果趋势"卡片:多平台时间线曲线数据。切指标/粒度时只重拉这一块。 */
  platformTrend(params: { metric: PlatformTrendMetric; bucket: PlatformTrendBucket }) {
    return http.get<PlatformTrend>('/api/v1/portal/metric/dashboard/platform-trend', { params })
  },

  /** 最终询问结果列表:自然结果提供原平台证据,引导结果仅提供系统快照。 */
  searchReport(params: MetricSearchReportParams) {
    return http.get<MetricSearchReportPage>('/api/v1/portal/metric/dashboard/search-report', { params })
  },

  searchReportVoucher(queryId: number) {
    return http.get<MetricSearchReportVoucher>(
      `/api/v1/portal/metric/dashboard/search-report/${queryId}/voucher`,
      { headers: { 'X-Silent': 'true' } },
    )
  },

  /** 引导结果的企业端安全快照;响应不含第一轮回答、引导词、平台链接或截图。 */
  guidedSnapshot(id: number) {
    return http.get<MetricGuidedSnapshot>(`/api/v1/portal/metric/guided-snapshots/${id}`)
  },

  /** 当前 tenant 的自动评测配置(每企业唯一)。返回 { config: null } 表示未配置。 */
  myAutomation() {
    return http.get<{ config: MetricAutomationTemplate | null }>(
      '/api/v1/portal/metric/my-automation',
    )
  },
  /** 保存当前 tenant 的自动评测配置。后端按 tenant_id upsert。 */
  saveMyAutomation(payload: MetricAutomationSaveInput) {
    return http.post<MetricAutomationTemplate>('/api/v1/portal/metric/my-automation', payload)
  },

  // ── tasks ────────────────────────────────────────
  listTasks(params?: ListTaskParams) {
    return http.get<{ items: MetricTask[]; total: number }>('/api/v1/portal/metric/tasks', { params })
  },
  createTask(payload: CreateTaskInput) {
    return http.post<MetricTask>('/api/v1/portal/metric/tasks', payload)
  },
  // 仅编辑中(pending)任务可改配置;续编/返回修改资料后重新提取走这里,复用同一任务避免堆积草稿
  updateTask(id: number, payload: CreateTaskInput) {
    return http.put<MetricTask>(`/api/v1/portal/metric/tasks/${id}`, payload)
  },
  getTask(id: number) {
    return http.get<TaskDetail>(`/api/v1/portal/metric/tasks/${id}`)
  },
  // 下载某条失败 query 的「现场调试包」zip(仅超管代入可调,后端二次鉴权)。返回 arraybuffer。
  downloadDebugBundle(taskId: number, queryId: number) {
    return http.get<ArrayBuffer>(
      `/api/v1/portal/metric/tasks/${taskId}/queries/${queryId}/debug-bundle`,
      { responseType: 'arraybuffer' },
    )
  },
  deleteTask(id: number) {
    return http.delete(`/api/v1/portal/metric/tasks/${id}`)
  },
  setTaskArchived(id: number, archived: boolean) {
    return http.patch(`/api/v1/portal/metric/tasks/${id}/archive`, { archived })
  },
  generateQuestions(id: number) {
    return http.post<{ items: MetricQuestion[] }>(
      `/api/v1/portal/metric/tasks/${id}/generate-questions`,
    )
  },
  updateQuestions(id: number, questions: Partial<MetricQuestion>[]) {
    return http.put(`/api/v1/portal/metric/tasks/${id}/questions`, { questions })
  },
  startTask(id: number) {
    return http.post(`/api/v1/portal/metric/tasks/${id}/start`)
  },
  // 查一个 query 的 Ask debug 中间快照(任务详情页时间线用)。
  // 非 debug 任务返回 items=[],前端 v-if 控制不渲染。
  listQuerySnapshots(taskId: number, queryId: number) {
    return http.get<{ items: QuerySnapshot[] }>(
      `/api/v1/portal/metric/tasks/${taskId}/queries/${queryId}/snapshots`,
    )
  },
  // per-query LLM 单点分析:不存在(还没跑完 / 后端未启用)时返回 404,
  // 前端按"分析中"占位渲染,不弹错误提示。
  getQueryInsight(taskId: number, queryId: number) {
    return http.get<QueryInsight>(
      `/api/v1/portal/metric/tasks/${taskId}/queries/${queryId}/insight`,
      { headers: { 'X-Silent': 'true' } },
    )
  },
  // 重跑 insight:LLM 此前失败 / 想换模型重新分析时用。后端跑 ~1-2s。
  rebuildQueryInsight(taskId: number, queryId: number) {
    return http.post<QueryInsight>(
      `/api/v1/portal/metric/tasks/${taskId}/queries/${queryId}/insight/rebuild`,
    )
  },

  // ── login sessions ──────────────────────────────
  // debug=true 时,后端 worker 会额外推送实时全屏截图 + URL + rule 命中情况,
  // 前端在 modal 里展示 debug 抽屉,方便客户在自动判定失败时手动确认登录。
  // accountId>0 = 重新登录:登录成功后只刷新该账号的登录态,不新建;
  // 0/缺省 = 新增:新建一个该平台账号(同平台可登录多个账号,供测评随机选号/失败换号)。
  createLoginSession(platformCode: string, debug = false, accountId = 0) {
    return http.post<LoginSession>(
      '/api/v1/portal/metric/login-sessions',
      {
        platform_code: platformCode,
        debug,
        account_id: accountId,
      },
      // 创建失败由登录弹窗持续展示；避免短暂全局 toast 与内联提示重复。
      // 显式超时防止浏览器服务异常时按钮无限 loading；调用方会区分超时/断网并给出处理建议。
      { headers: { 'X-Silent': 'true' }, timeout: 30000 },
    )
  },
  getLoginSession(id: number) {
    // 轮询用,失败静默
    return http.get<LoginSession>(`/api/v1/portal/metric/login-sessions/${id}`, {
      headers: { 'X-Silent': 'true' },
      timeout: 10000,
    })
  },
  // cancelLoginSession 关闭扫码 modal 时调用,通知后端立即停止 headless 浏览器,
  // 不再等用户扫码。失败静默 — 即便后端没收到,会话也会到 expires_at 自然结束。
  cancelLoginSession(id: number) {
    return http.delete(`/api/v1/portal/metric/login-sessions/${id}`, {
      headers: { 'X-Silent': 'true' },
    })
  },
  // confirmLoginSession 客户在 debug modal 看到 chromium 已经登录上但系统判不出来时,
  // 点"我已登录"按钮调这个 API;worker 1s 内会看到 manual_confirm=1,跳过自动
  // 判定直接收 cookies。撒谎的代价是后续 query 因 cookies 不全失败 — 正常报错路径。
  confirmLoginSession(id: number) {
    return http.post(`/api/v1/portal/metric/login-sessions/${id}/confirm`)
  },
  // notifyCaptchaSolved 客户在 captcha_pending 阶段完成人机验证后点"我已通过"按钮调用。
  // 跟 confirmLoginSession 平行:那个作用在 Phase 1(扫码),这个作用在 Phase 3(人机验证)。
  // worker 内 watchCaptcha 循环 800ms 内会看到 captcha_solved=1,立刻进 Phase 4 收尾。
  notifyCaptchaSolved(id: number) {
    return http.post(`/api/v1/portal/metric/login-sessions/${id}/captcha-solved`)
  },

  // ── 已登录账号手动打开平台 ────────────────────────
  createBrowserSession(accountId: number) {
    return http.post<LoginSession>(`/api/v1/portal/metric/accounts/${accountId}/browser-sessions`)
  },
  getBrowserSession(id: number) {
    return http.get<LoginSession>(`/api/v1/portal/metric/browser-sessions/${id}`, {
      headers: { 'X-Silent': 'true' },
    })
  },
  saveBrowserSession(id: number) {
    return http.post<LoginSession>(`/api/v1/portal/metric/browser-sessions/${id}/save`, undefined, {
      timeout: 70000,
    })
  },
  closeBrowserSession(id: number) {
    return http.delete<{ ok: boolean }>(`/api/v1/portal/metric/browser-sessions/${id}`, {
      headers: { 'X-Silent': 'true' },
      timeout: 40000,
    })
  },

  // ── 账号管理(R4:仿自媒体账号管理)──────────────────────
  // 列出企业的 AI 测评账号 + 平台 code→name 映射(同表自媒体账号已被后端过滤排除)。
  listAccounts() {
    return http.get<MetricAccountListResponse>(
      '/api/v1/portal/metric/accounts',
    )
  },
  deleteAccount(accountId: number) {
    return http.delete<{ ok: boolean }>(`/api/v1/portal/metric/accounts/${accountId}`)
  },
  // 粘贴 Cookie 文本添加测评账号(交互式登录之外的第二种方式)。后端智能识别多种格式,
  // 落库后后台异步用浏览器验证 cookie 有效性并抓真实昵称回落作备注。
  // 永远新建一行(同平台可反复添加多账号);刷新已有账号登录态走 createLoginSession(accountId)。
  addAccountByCookie(platformCode: string, cookieText: string, accountName = '') {
    return http.post<{ ok: boolean; account_id: number }>('/api/v1/portal/metric/accounts/by-cookie', {
      platform_code: platformCode,
      cookie_text: cookieText,
      account_name: accountName,
    })
  },
  renameAccount(accountId: number, accountName: string) {
    return http.put<{ ok: boolean; account_name: string }>(
      `/api/v1/portal/metric/accounts/${accountId}/name`,
      { account_name: accountName },
    )
  },

  // ── 账号保活检测 ──────────────────────────────────────
  // 主动跑一次平台账号的健康检测,会启 chromium 加载 cookies 跑 ~30s。
  // 前端调用方应有 loading 状态,失败提示用户重新扫码。
  checkAccountHealth(accountId: number) {
    return http.post<AccountHealthReport>(
      `/api/v1/portal/metric/accounts/${accountId}/check`,
    )
  },

  // 当前 tenant 被分配的代理 IP。扫码 modal / 创建任务页都展示给企业用户看,
  // 让他知道"系统给我分的出口 IP",建立信任 + 方便对账。
  // 失败/暂无代理 → proxy: null,前端展示"暂未分配"。
  myProxy() {
    return http.get<{
      proxy: ProxyDisplay | null
      route_mode: 'proxy' | 'direct' | 'unavailable'
    }>('/api/v1/portal/metric/my-proxy')
  },

  // ── trend ──────────────────────────────────────
  trend(signature: string, limit = 20) {
    return http.get<{ items: TrendPoint[] }>('/api/v1/portal/metric/trend', {
      params: { signature, limit },
    })
  },

  // ── 报告导出(PDF) ─────────────────────────────
  // 单任务报告 PDF 导出。后端用 chromium 渲染模板 HTML(带系统 logo 和版权)为 PDF。
  // 后端按 tenant 维度做频率限制(60s 内 3 次),命中限流时返回 429 + retry_after。
  // 返回 arraybuffer,前端组装 blob 触发浏览器下载。
  exportTaskPDF(taskId: number) {
    return http.get<ArrayBuffer>(`/api/v1/portal/metric/tasks/${taskId}/export-pdf`, {
      responseType: 'arraybuffer',
      timeout: 60000, // chromium 渲染较慢,给足时间
      headers: { 'X-Silent': 'true' }, // 错误由调用方处理,不弹默认 toast
    })
  },
  // 效果看板 AI 总报告 PDF。后端先调 LLM 生成中文报告 markdown,再用 chromium 渲染 PDF。
  // 频率限制更严:60s 内 1 次 + 1h 内 5 次,避免被刷调 LLM 烧 token。
  exportDashboardPDF(payload: {
    scope?: 'recent' | 'all'
    focus?: string[]
    note?: string
  }) {
    return http.post<ArrayBuffer>('/api/v1/portal/metric/dashboard/ai-report', payload, {
      responseType: 'arraybuffer',
      timeout: 120000, // LLM + chromium 总体可能 60-90s
      headers: { 'X-Silent': 'true' },
    })
  },

  // ── automation templates ───────────────────────
  listTemplates() {
    return http.get<{ items: MetricAutomationTemplate[] }>(
      '/api/v1/portal/metric/automation-templates',
    )
  },
  saveTemplate(payload: Partial<MetricAutomationTemplate>) {
    if (payload.id) {
      return http.put<MetricAutomationTemplate>(
        `/api/v1/portal/metric/automation-templates/${payload.id}`,
        payload,
      )
    }
    return http.post<MetricAutomationTemplate>(
      '/api/v1/portal/metric/automation-templates',
      payload,
    )
  },
  setTemplateEnabled(id: number, enabled: boolean) {
    return http.patch(`/api/v1/portal/metric/automation-templates/${id}/enabled`, { enabled })
  },
  deleteTemplate(id: number) {
    return http.delete(`/api/v1/portal/metric/automation-templates/${id}`)
  },
}

/** 已登录 AI 账号手动操作会话的实时交互画面。 */
export function buildMetricBrowserViewerWsUrl(sessionId: number): string {
  const loc = window.location
  const proto = loc.protocol === 'https:' ? 'wss:' : 'ws:'
  return `${proto}//${loc.host}/api/v1/portal/metric/browser-sessions/${sessionId}/viewer`
}

// ── UI 显示辅助 ──────────────────────────────────────────────

export const taskStatusLabel: Record<TaskStatus, string> = {
  pending: '编辑中',
  queued: '排队中',
  waiting_account: '排队等待',
  running: '检测中',
  analyzing: '分析中',
  done: '已完成',
  failed: '失败',
  cancelled: '已取消',
}

export const taskStatusColor: Record<TaskStatus, string> = {
  pending: 'default',
  queued: 'blue',
  waiting_account: 'orange',
  running: 'processing',
  analyzing: 'gold',
  done: 'green',
  failed: 'red',
  cancelled: 'default',
}

export const stageLabel: Record<string, string> = {
  evaluation: '评估期',
  questioning: '质疑期',
  decision: '决策期',
}

export const reviewLabel: Record<ReviewStatus, string> = {
  pending: '待审核',
  approved: '已通过',
  rejected: '已驳回',
}

export const reviewColor: Record<ReviewStatus, string> = {
  pending: 'gold',
  approved: 'green',
  rejected: 'red',
}

/** 把 platforms 字符串拆成数组。 */
export function splitPlatforms(s: string | undefined | null): string[] {
  if (!s) return []
  return s
    .split(',')
    .map((p) => p.trim())
    .filter(Boolean)
}
