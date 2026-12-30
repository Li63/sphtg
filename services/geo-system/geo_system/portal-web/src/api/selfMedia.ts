// selfMedia.ts 自媒体发文对接 API 客户端。
//
// 「自媒体发文」= 把已审批的文章,用企业自己登录的自媒体账号(百家号/今日头条/知乎…)
// 通过服务端无头浏览器一键发布。登录沿用 AI 测评的「交互式浏览器」机制(实时桥接画面),
// 但 UI 是独立的一套(见 SelfMediaLoginModal)。
//
// 后端 portal 路由前缀 = /api/v1/portal/selfmedia,由 selfmedia_enabled 服务端门禁;
// 未开通返回 403 { code:"selfmedia_disabled" }。
import type { AxiosRequestConfig } from 'axios'
import http from './client'

// ── 平台元信息 ────────────────────────────────────────────────
export interface Platform {
  code: string
  name: string
  /** 是否已接入(false=灰显不可选) */
  enabled: boolean
  /** 是否允许绑定/刷新账号登录态；可在正式发布开放前先开启 */
  login_enabled: boolean
  /** 是否已通过桌面真实后台验收，允许创建新的桌面任务；真实发布灰度仍在领取时单独校验。 */
  desktop_publish_enabled?: boolean
  /** 客户端是否内置该平台适配器，与验收状态分离。 */
  desktop_capability?: boolean
  desktop_acceptance_status?: 'pending' | 'accepted'
  desktop_minimum_revision?: string
  desktop_unavailable_reason?: string
  /** 发布必须有封面图 */
  cover_required: boolean
  /** 发布必须含正文配图 */
  require_inline_image: boolean
  /** 标题最小 / 最大字数(0=不限) */
  title_min: number
  title_max: number
  /** 正文最小字数(0=不限) */
  content_min: number
  /** 是否支持由服务端按计划时间启动发布 */
  schedule_enabled?: boolean
  /** 同账号最终提交最小间隔（秒） */
  min_publish_interval_seconds?: number
  /** 最多可提前排期天数 */
  max_schedule_days?: number
  /** 平台说明 / 限制提示(灰显平台也展示) */
  note: string
  /** 该平台登录态必需的 cookie 名(粘贴 Cookie 添加账号时供帮助面板核对) */
  required_cookie_names?: string[]
  /** 账号级非敏感发布参数定义；门户据此动态渲染配置表单 */
  account_config_fields?: AccountConfigField[]
}

export interface AccountConfigOption {
  label: string
  value: string
}

export type AccountConfigOptionField =
  | 'city_code'
  | 'category_code'
  | 'zone_id'
  | 'street_id'
  | 'leibie'
  | 'channel_id'

export interface AccountConfigOptionsParams {
  field: AccountConfigOptionField
  city_code?: string
  category_code?: string
  zone_id?: string
  topic_id?: string
}

export interface AccountConfigOptionsResult {
  items: AccountConfigOption[]
  /** 当前父级条件下平台是否展示这个字段 */
  applicable: boolean
  /** 当前父级条件下平台是否要求选择 */
  required: boolean
}

export interface AccountConfigField {
  key: string
  label: string
  type: 'text' | 'select' | 'tags'
  required: boolean
  /** 加密存储；门户只能看到 has_value，不回显原值 */
  sensitive?: boolean
  numeric?: boolean
  /** 选项需要使用当前账号登录态从平台实时读取 */
  dynamic?: boolean
  default?: string
  placeholder?: string
  help?: string
  options?: AccountConfigOption[]
}

// ── 账号 ──────────────────────────────────────────────────────
export type AccountStatus = 'unknown' | 'healthy' | 'expired' | 'banned'

export interface Account {
  id: number
  tenant_id: number
  /** 创建者用户 ID；账号列表对企业成员全量可见，但登录态操作仍按此字段隔离。 */
  created_by?: number
  platform_code: string
  account_name: string
  login_name: string
  status: AccountStatus
  /** 每日发布上限:0=不限,>0=当天最多几篇(按北京时区当日计) */
  daily_publish_limit: number
  last_check_at?: string
  last_check_note: string
  created_at: string
  updated_at: string
  /** 板块、频道、分类、声明等非敏感发布参数 */
  extra_config?: Record<string, string>
  /** 敏感发布参数仅返回存在状态，永不包含明文 */
  sensitive_config?: Record<string, { has_value: boolean }>
  /** 该账号的出口代理 IP(脱敏只读;null/缺省=尚未分配,首次发文时自动分配) */
  proxy?: ProxyDisplay | null
}

/** 出口代理展示信息(脱敏,无 user/pass;与 metric.ProxyDisplay 同构) */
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

/** 账号保活检测结果(POST /accounts/:id/check 的返回) */
export interface AccountCheckResult {
  status: AccountStatus
  note: string
}

/** 待验收平台真站填表结果；服务端强制 dry_run，不会点击发布按钮。 */
export interface AccountDryRunResult {
  platform_code: string
  platform_name: string
  account_id: number
  article_id: number
  inspection_id?: string
  steps: string[]
  validated: boolean
}

/** 待开放平台的一次性真站验收结果；同一账号+文章即使失败也禁止自动重试。 */
export interface AccountAcceptancePublishResult {
  record_id: number
  platform_code: string
  platform_name: string
  account_id: number
  article_id: number
  status: RecordStatus
  platform_post_id?: string
  published_url?: string
  preview_url?: string
  /** 本次最终提交的证据来源；页面跳转确认或最终点击完成均可确认线上发布成功。 */
  submission_receipt?: 'publish_api_accepted' | 'scoped_success_ui' | 'post_submit_content_list' | 'post_submit_navigation' | 'final_click_submitted'
  navigation_target_kind?: 'article' | 'submitted_list' | 'success_page'
  navigation_page_source?: 'same_tab' | 'new_tab'
  error_code?: string
  error_message?: string
}

// ── 登录会话 ──────────────────────────────────────────────────
// 与 metric 同协议:status 表整体生命周期,phase 表登录子流程位置。
export type LoginSessionStatus = 'waiting' | 'success' | 'failed' | 'expired' | 'cancelled'
export type LoginSessionPhase = 'interactive_login' | 'finalizing' | 'manual_browse' | 'manual_saving'

export interface LoginSession {
  id: number
  tenant_id: number
  platform_code: string
  account_id: number
  /** 一次登录实际保存的账号入口；抖音登录为图文与文章两条。 */
  account_ids?: number[]
  /** 登录目标账号:0=新增账号 >0=重新登录刷新该账号(支持同平台多账号) */
  target_account_id?: number
  proxy_id: number
  network_route: NetworkRoute
  status: LoginSessionStatus
  phase: LoginSessionPhase
  note: string
  /** 客户已点过「我已完成登录」按钮 */
  manual_confirm?: number
  expires_at: string
  created_at: string
}

// ── 发布记录 ──────────────────────────────────────────────────
export type RecordStatus = 'pending' | 'running' | 'success' | 'failed' | 'unknown'
export type ExecutionChannel = 'desktop' | 'online'

// RecordExtra 后端落库的 JSON 对象;current_step 给实时状态文案用。
export interface RecordExtra {
  kind: 'selfmedia'
  account_name: string
  platform_name: string
  /** 当前步骤(实时状态文案) */
  current_step: string
  /** 历史步骤流水 */
  step_history: string[]
  /** 审核中文章的登录态预览链(目前仅网易号):公开 published_url 审核通过前打不开,用它先查看 */
  preview_url?: string
  /** 本次线上发布最终成功证据。 */
  submission_receipt?: 'post_submit_navigation' | 'final_click_submitted' | 'publish_api_accepted' | 'scoped_success_ui' | 'post_submit_content_list'
  navigation_target_kind?: 'article' | 'submitted_list' | 'success_page'
  navigation_page_source?: 'same_tab' | 'new_tab'
  /** 待开放平台的一次性真站验收；失败/未知也不可重试或删除。 */
  acceptance?: boolean
  /** 服务端持久化的重试安全判定；仅 safe_before_submit 允许复用原记录。 */
  retry_safety?: 'safe_before_submit' | 'manual_action_required' | 'outcome_unknown'
  /** 只读核验的持久进度；未配置平台适配器时缺省表示需人工处理。 */
  verification?: {
    stage: 'waiting_for_adapter' | 'auto_checking' | 'manual_required' | 'confirmed'
    reason: string
    last_checked_at?: string
    next_check_at?: string
    attempts: number
  }
  verification_method?: 'read_only_exact' | 'read_only_unique' | 'legacy_inferred'
  verification_confirmed_at?: string
  manual_review?: {
    id: number
    outcome: 'success' | 'failed'
    reviewed_at: string
    user_id: number
    platform_review_status?: 'pending_review' | 'published' | 'review_rejected'
    platform_observed_at?: string
  }
  /** 平台限流的保守恢复时间，仅供展示；到时也不会自动重发。 */
  rate_limit_recover_at?: string
  /** 正文写入失败的结构化摘要；不包含正文、HTML、Cookie 或凭据。 */
  format_validation?: {
    strategy?: string
    capability?: 'rich' | 'rich_degraded' | 'plain'
    expected_structure?: Record<string, number>
    actual_structure?: Record<string, number>
    text_coverage?: number
    format_preserved?: boolean
    draft_reloaded?: boolean
    reason?: string
  }
  /** 手动重试/手动重发允许在线上实时画面中人工介入 */
  allow_manual_intervention?: boolean
  /** 已进入最终提交阶段状态标记，用于锁定只读防重复发文 */
  submit_state?: string
}

export interface SelfMediaRecord {
  id: number
  article_id: number
  platform_code: string
  account_id: number
  status: RecordStatus
  /** 任务创建后固定的执行渠道；running 后禁止切换。 */
  execution_channel?: ExecutionChannel
  attempt_id?: string
  manual_attempt_no?: number
  executor_revision?: string
  device_id?: string
  current_agent?: string
  current_step?: string
  control_mode?: 'agent' | 'manual' | 'human_active' | 'resume_validating' | 'paused' | 'final_submitting'
  progress_percent?: number
  event_sequence?: number
  last_heartbeat_at?: string
  manual_intervention_at?: string
  final_submit_started_at?: string
  /** 已出现最终提交检查点或平台回执；即使历史状态仍为 failed，也禁止重试和删除。 */
  final_submit_protected?: boolean
  historical_submit_protected?: boolean
  manual_review_token?: string
  /** 服务端按当前记录和审核事件计算的人工操作权限。 */
  manual_review_actions?: {
    can_review: boolean
    can_retry: boolean
    /** 最终提交后的核验，或人工重发后本轮提交前失败的再核验。 */
    review_kind?: 'final_submit' | 'pre_submit_after_manual_retry'
    review_block_reason?: ManualActionBlockReason
    retry_block_reason?: ManualActionBlockReason
  }
  published_url: string
  platform_post_id: string
  error_code: string
  error_message: string
  extra?: RecordExtra
  created_at: string
  updated_at: string
  /** 发布完成时间(仅 success 记录有;后端 publish.Record.PublishedAt) */
  published_at?: string
  /** 服务端权威计划开始时间；当前仅淘江湖使用 */
  scheduled_at?: string
}

export interface ManualReviewRequest {
  outcome: 'success' | 'failed'
  expected_token: string
  duplicate_publish_risk_confirmed?: true
  platform_post_id?: string
  published_url?: string
  platform_published_at?: string
  exact_account_article_verified?: boolean
  platform_review_status?: 'pending_review' | 'published' | 'review_rejected'
  platform_observed_at?: string
}

export type ManualActionBlockReason =
  | 'already_reviewed' | 'not_final_submit_record' | 'acceptance_locked'
  | 'auto_checking' | 'receipt_exists' | 'verification_revoked'
  | 'record_not_reviewable' | 'review_required' | 'review_evidence_missing'
  | 'retry_already_used'

export interface ManualRetryRequest {
  review_id: number
  expected_token: string
  duplicate_publish_risk_confirmed: true
}

export interface PreSubmitReviewRequest {
  expected_token: string
  evidence_sha256: string
  platform_observed_at: string
  exact_account_article_verified: true
  draft_only_verified: true
  published_and_review_lists_checked: true
}

export interface PreSubmitReviewResponse {
  review_id: number
}

export interface PreSubmitRecoveryStatus {
  review_id: number
  reviewed_at?: string
  dry_run_passed: boolean
  retry_ready: boolean
  record_token: string
}

export interface PreSubmitRetryRequest extends PreSubmitReviewRequest {
  review_id: number
  single_record_retry_authorized: true
}

export interface RecordInterventionPauseResult {
  ok: boolean
  control_mode: string
  remaining_intervention_seconds: number
  manual_intervention_at?: string
}

export interface RecordInterventionResumeResult {
  ok: boolean
  control_mode: string
  remaining_intervention_seconds: number
}

// RecordDTO = Record + 文章标题(后端 attachTitles 拼出)。
export interface RecordDTO extends SelfMediaRecord {
  article_title: string
  /**
   * 失败现场调试包是否可下载。仅超管代入企业(impersonating)且该失败记录确有调试包时为 true;
   * 普通租户恒 false。调试包内含 cookie 等敏感登录态,故路径不下发,只用此布尔位决定是否显示下载入口。
   */
  debug_bundle_available?: boolean
}

// ── 分发 ──────────────────────────────────────────────────────
export interface DispatchSkipped {
  account_id: number
  account_name: string
  platform: string
  reasons: string[]
}

export interface DispatchResult {
  created: SelfMediaRecord[]
  skipped: DispatchSkipped[]
}

export interface PageResp<T> {
  items: T[]
  total: number
}

export interface ListRecordsParams {
  platform_code?: string
  status?: RecordStatus
  article_id?: number
  start_date?: string
  end_date?: string
  page?: number
  page_size?: number
}

// ── 发布设置 ──────────────────────────────────────────────────
/** 文章去重模式:none=不去重 / all=全部去重(每篇全网一次) / per_platform=单平台去重 */
export type DedupMode = 'none' | 'all' | 'per_platform'

export interface SelfMediaSettings {
  dedup_mode: DedupMode
  /** 账号失败转投:某账号发文失败后是否自动轮询同平台其它账号重试(默认 false=关) */
  account_failover: boolean
  /** 配图未就绪(失败/超时)时,自动·批量发布是否仍强发(默认 false=跳过不发缺图) */
  auto_publish_when_unready: boolean
  /** 是否允许线上发布与线上浏览器操作；未返回时默认按 true 处理 */
  online_publish_enabled?: boolean
  /** 禁用线上发布时的原因说明 */
  online_publish_disabled_reason?: string
}

export interface ListPlatformsResponse {
  items: Platform[]
  /** 是否允许线上发布与线上浏览器操作；未返回时默认按 true 处理 */
  online_publish_enabled?: boolean
  /** 禁用线上发布时的原因说明 */
  online_publish_disabled_reason?: string
}

/** 发布设置部分更新载荷:各字段可单独提交,互不覆盖。 */
export interface SelfMediaSettingsPatch {
  dedup_mode?: DedupMode
  account_failover?: boolean
  auto_publish_when_unready?: boolean
}

const BASE = '/api/v1/portal/selfmedia'

export const selfMediaApi = {
  // ── 平台 ────────────────────────────────────────
  listPlatforms() {
    return http.get<ListPlatformsResponse>(`${BASE}/platforms`)
  },

  // ── 账号 ────────────────────────────────────────
  listAccounts() {
    return http.get<{ items: Account[] }>(`${BASE}/accounts`)
  },
  deleteAccount(id: number) {
    return http.delete<{ ok: boolean }>(`${BASE}/accounts/${id}`)
  },
  // 粘贴 Cookie 文本添加账号(交互式登录之外的第二种方式)。后端智能识别多种格式 +
  // 按平台必需 cookie 校验,落库后后台异步验证 cookie 有效性并抓真实昵称回落作备注。
  addAccountByCookie(platformCode: string, cookieText: string, accountName = '') {
    return http.post<{ ok: boolean; account_id: number; account_ids: number[] }>(`${BASE}/accounts/by-cookie`, {
      platform_code: platformCode,
      cookie_text: cookieText,
      account_name: accountName,
    })
  },
  // 主动跑一次账号健康检测:会启无头浏览器加载 cookies,耗时较长,调用方应有 loading 态。
  checkAccount(id: number) {
    return http.post<AccountCheckResult>(`${BASE}/accounts/${id}/check`)
  },
  // 设置账号每日发布上限(0=不限);企业自有账号自助设置。
  setAccountDailyLimit(id: number, dailyPublishLimit: number) {
    return http.put<{ ok: boolean; daily_publish_limit: number }>(`${BASE}/accounts/${id}/daily-limit`, {
      daily_publish_limit: dailyPublishLimit,
    })
  },
  // 改账号备注名(自定义显示名,覆盖默认平台名/自动编号);企业自有账号自助设置。
  renameAccount(id: number, accountName: string) {
    return http.put<{ ok: boolean; account_name: string }>(`${BASE}/accounts/${id}/name`, {
      account_name: accountName,
    })
  },
  // 保存平台账号发布参数；敏感字段只返回 has_value。
  setAccountPublishConfig(id: number, config: Record<string, string>) {
    return http.put<{
      ok: boolean
      config: Record<string, string>
      sensitive_config: Record<string, { has_value: boolean }>
    }>(`${BASE}/accounts/${id}/publish-config`, { config })
  },
  // 平台动态选项。平台代码/HTML 差异由后端隔离，门户只消费稳定选项及适用性元数据。
  getAccountConfigOptions(id: number, params: AccountConfigOptionsParams) {
    return http.get<AccountConfigOptionsResult>(`${BASE}/accounts/${id}/config-options`, {
      params,
      headers: { 'X-Silent': 'true' },
    })
  },
  // 待验收平台安全填表：使用服务端已保存的账号配置，强制停在最终提交前。
  dryRunAccount(id: number, articleId: number, declareAIGenerated = false, inspect = false) {
    return http.post<AccountDryRunResult>(`${BASE}/accounts/${id}/dry-run`, {
      article_id: articleId,
      declare_ai_generated: declareAIGenerated,
      inspect,
    }, { timeout: 400000 })
  },
  closeDryRunInspection(id: string) {
    return http.delete<{ closed: boolean }>(`${BASE}/dry-run-inspections/${id}`)
  },
  // 已完成 dry-run 平台的一次性真发验收。服务端先创建幂等记录，绝不自动重试/转投。
  acceptancePublishAccount(id: number, articleId: number, declareAIGenerated = false) {
    return http.post<AccountAcceptancePublishResult>(`${BASE}/accounts/${id}/acceptance-publish`, {
      article_id: articleId,
      declare_ai_generated: declareAIGenerated,
      // 只恢复服务端确认“最终提交从未开始”的同一记录；服务端拒绝其它任何重试。
      retry_pre_submit: true,
    }, { timeout: 400000 })
  },

  // ── 手动打开平台会话 ──────────────────────────────
  createBrowserSession(accountId: number) {
    return http.post<LoginSession>(`${BASE}/accounts/${accountId}/browser-sessions`)
  },
  getBrowserSession(id: number) {
    return http.get<LoginSession>(`${BASE}/browser-sessions/${id}`, {
      headers: { 'X-Silent': 'true' },
    })
  },
  saveBrowserSession(id: number) {
    return http.post<LoginSession>(`${BASE}/browser-sessions/${id}/save`, undefined, {
      timeout: 70000,
    })
  },
  closeBrowserSession(id: number) {
    return http.delete<{ ok: boolean }>(`${BASE}/browser-sessions/${id}`, {
      headers: { 'X-Silent': 'true' },
      timeout: 40000,
    })
  },

  // ── 登录会话 ────────────────────────────────────
  // targetAccountId:0/省略=新增账号;>0=重新登录刷新该账号(同平台多账号场景)。
  createLoginSession(platformCode: string, targetAccountId = 0) {
    return http.post<LoginSession>(`${BASE}/login-sessions`, {
      platform_code: platformCode,
      target_account_id: targetAccountId,
    })
  },
  getLoginSession(id: number) {
    // 轮询用,失败静默
    return http.get<LoginSession>(`${BASE}/login-sessions/${id}`, {
      headers: { 'X-Silent': 'true' },
    })
  },
  // 客户在画面里看到已登录但系统判不出来时,点「我已完成登录」调这个。
  confirmLoginSession(id: number) {
    return http.post<{ ok: boolean }>(`${BASE}/login-sessions/${id}/confirm`)
  },
  // 关闭 / 取消登录 modal 时调用,通知后端立即停止无头浏览器。失败静默。
  cancelLoginSession(id: number) {
    return http.delete<{ ok: boolean }>(`${BASE}/login-sessions/${id}`, {
      headers: { 'X-Silent': 'true' },
    })
  },

  // ── 分发(选文发布) ─────────────────────────────
  dispatch(
    body: {
      article_id: number
      account_ids: number[]
      declare_ai_generated?: boolean
      schedule_at?: string
      execution_channel?: ExecutionChannel
    },
    config?: AxiosRequestConfig,
  ) {
    return http.post<DispatchResult>(`${BASE}/dispatch`, body, config)
  },

  // ── 发布设置(文章去重模式 + 账号失败转投;客户自助) ────────────
  getSettings() {
    return http.get<SelfMediaSettings>(`${BASE}/settings`)
  },
  // 部分更新:只传变更的字段(dedup_mode / account_failover / auto_publish_when_unready),后端互不覆盖。
  updateSettings(patch: SelfMediaSettingsPatch) {
    return http.put<{ ok: boolean; dedup_mode?: DedupMode; account_failover?: boolean; auto_publish_when_unready?: boolean }>(
      `${BASE}/settings`,
      patch,
    )
  },

  // ── 发布记录 ────────────────────────────────────
  listRecords(params: ListRecordsParams) {
    return http.get<PageResp<RecordDTO>>(`${BASE}/records`, {
      params,
      // 轮询用,失败静默(避免轮询失败反复弹 toast)
      headers: { 'X-Silent': 'true' },
    })
  },
  getRecord(id: number) {
    return http.get<RecordDTO>(`${BASE}/records/${id}`)
  },
  retryRecord(id: number) {
    return http.post<{ ok: boolean }>(`${BASE}/records/${id}/retry`)
  },
  manualReviewRecord(id: number, request: ManualReviewRequest) {
    return http.post(`${BASE}/records/${id}/manual-review`, request)
  },
  preSubmitReviewRecord(id: number, request: PreSubmitReviewRequest) {
    return http.post<PreSubmitReviewResponse>(`${BASE}/records/${id}/pre-submit-review`, request)
  },
  preSubmitRecoveryStatus(id: number) {
    return http.get<PreSubmitRecoveryStatus>(`${BASE}/records/${id}/pre-submit-recovery`)
  },
  preSubmitRetryRecord(id: number, request: PreSubmitRetryRequest) {
    return http.post<{ ok: boolean }>(`${BASE}/records/${id}/pre-submit-retry`, request)
  },
  manualRetryRecord(id: number, request: ManualRetryRequest) {
    return http.post(`${BASE}/records/${id}/manual-retry`, request)
  },
  pauseRecordIntervention(id: number) {
    return http.post<RecordInterventionPauseResult>(`${BASE}/records/${id}/intervention/pause`)
  },
  resumeRecordIntervention(id: number) {
    return http.post<RecordInterventionResumeResult>(`${BASE}/records/${id}/intervention/resume`)
  },
  changeExecutionChannel(id: number, execution_channel: ExecutionChannel) {
    return http.patch<{ ok: boolean; execution_channel: ExecutionChannel }>(
      `${BASE}/records/${id}/execution-channel`,
      { execution_channel },
    )
  },
  // 下载某条失败记录的「现场调试包」zip(仅超管代入可调,后端二次鉴权)。返回 arraybuffer。
  downloadDebugBundle(id: number) {
    return http.get<ArrayBuffer>(`${BASE}/records/${id}/debug-bundle`, {
      responseType: 'arraybuffer',
      timeout: 60000,
      headers: { 'X-Silent': 'true' },
    })
  },
  // 删一条:排队中(移除队列)/ 发布中(中断并删)/ 失败(清理)。已发布是凭证,后端拒删(404)。
  deleteRecord(id: number) {
    return http.delete<{ ok: boolean }>(`${BASE}/records/${id}`)
  },
  // 多选批量删除/中断:已发布的会被后端跳过,返回实际删除条数。
  batchDeleteRecords(ids: number[]) {
    return http.post<{ ok: boolean; deleted: number }>(`${BASE}/records/batch-delete`, { ids })
  },
  // 一键停止全部「排队中」(可按平台过滤;不影响发布中/已发布/失败),返回删除条数。
  cancelPending(platformCode?: string) {
    return http.post<{ ok: boolean; deleted: number }>(`${BASE}/records/cancel-pending`, undefined, {
      params: platformCode ? { platform_code: platformCode } : undefined,
    })
  },
  // 一键删除全部「失败」记录(可按平台过滤;只删 failed,不影响排队中/发布中/已发布),返回删除条数。
  deleteAllFailed(platformCode?: string) {
    return http.post<{ ok: boolean; deleted: number }>(`${BASE}/records/delete-failed`, undefined, {
      params: platformCode ? { platform_code: platformCode } : undefined,
    })
  },
}

// 文章去重模式 → 选项文案 + 小白说明(门户「发布设置」用)。
export const DEDUP_MODE_LABELS: Record<DedupMode, string> = {
  all: '全部去重',
  per_platform: '单平台去重',
  none: '不去重',
}

export const DEDUP_MODE_HINTS: Record<DedupMode, string> = {
  all:
    '【推荐】每篇文章全网只发一次(一个平台、一个账号)。同一篇不会重复出现在多个平台 —— 这能避免大模型 / 平台风控把「多平台重复内容」判成商业软文 / 垃圾推广。想多平台铺量,请为每个平台分别生成不同的文章。',
  per_platform:
    '同一篇文章在每个平台只发一次,但允许同时发到不同平台(如百家号 + 知乎各一份)。同一平台下的多个账号不会重复收到同一篇。保留跨平台铺矩阵,只防同平台重复。',
  none:
    '不做内容去重:同一篇可发到所有平台、所有账号(系统仍保证「同一账号同一篇」不会被重复创建任务)。重复内容较多时被判软文的风险更高,请谨慎使用。',
}

// 发布失败错误码 → 用户可读文案(与后端 classifyErr 的稳定码对齐)。
export const RECORD_ERROR_LABELS: Record<string, string> = {
  login_required: '账号登录态已失效,请重新登录该平台账号',
  captcha: '平台弹出了验证码/安全验证,本次发布已中止',
  rate_limit: '触发平台频率限制,请稍后重试',
  content_rejected: '内容不符合平台要求',
  pre_submit_validation_failed: '发布前校验未通过',
  account_banned: '账号被平台封禁/限制',
  platform_down: '平台页面异常或不可用,请稍后重试',
  task_prepare_failed: '发布任务准备失败，系统已在发布前停止',
  format_repair_exhausted: '正文写入未完成，系统已在发布前停止',
  unsupported: '该平台暂不支持此操作',
  duplicate: '该文章已发布到此账号,跳过重复发布',
  timeout: '发布超时,请重试',
  unknown: '发布失败',
}

// 平台特定的发布失败提示(优先于通用 RECORD_ERROR_LABELS)。
// 微信公众号「发表」受微信官方安全策略限制,需管理员扫码验证,无法全自动发布 —— 给企业客户明确审核/操作提示。
const PLATFORM_ERROR_LABELS: Record<string, Record<string, string>> = {
  weixin_mp: {
    login_required:
      '微信公众号「发表」受微信官方安全策略限制:新设备/IP 发表时会要求公众号管理员用微信「扫码验证」,无法全自动完成。请用绑定该公众号的管理员微信扫码确认后,再重试发布(此为微信侧人工验证,非账号登录失效)。',
  },
}

/** 发布失败错误码 → 用户可读文案;优先取平台特定提示(如公众号扫码验证),否则取通用标签。 */
export function recordErrorLabel(code?: string, platformCode?: string): string {
  if (platformCode && code && PLATFORM_ERROR_LABELS[platformCode]?.[code]) {
    return PLATFORM_ERROR_LABELS[platformCode][code]
  }
  return (code && RECORD_ERROR_LABELS[code]) || ''
}

// ── 实时浏览器 WS 地址 ────────────────────────────────────────
// 与 MetricInteractiveBrowser.buildWsUrl 同源:同域时浏览器自动带 cookie,
// 后端 middleware.Auth 解 JWT。路径必须以 ws:/wss: 开头。

/** 登录会话实时画面(可交互:转发鼠标键盘)。 */
export function buildLoginViewerWsUrl(sessionId: number): string {
  const loc = window.location
  const proto = loc.protocol === 'https:' ? 'wss:' : 'ws:'
  return `${proto}//${loc.host}${BASE}/login-sessions/${sessionId}/viewer`
}

/** 手动打开平台会话实时画面(可交互)。 */
export function buildBrowserViewerWsUrl(sessionId: number): string {
  const loc = window.location
  const proto = loc.protocol === 'https:' ? 'wss:' : 'ws:'
  return `${proto}//${loc.host}${BASE}/browser-sessions/${sessionId}/viewer`
}

/** 发布记录实时画面(只读:仅渲染帧,不转发输入)。 */
export function buildRecordViewerWsUrl(recordId: number): string {
  const loc = window.location
  const proto = loc.protocol === 'https:' ? 'wss:' : 'ws:'
  return `${proto}//${loc.host}${BASE}/records/${recordId}/viewer`
}

/** 本地 Douyin dry-run 页面实时画面(只读)。 */
export function buildDryRunInspectionViewerWsUrl(id: string): string {
  const loc = window.location
  const proto = loc.protocol === 'https:' ? 'wss:' : 'ws:'
  return `${proto}//${loc.host}${BASE}/dry-run-inspections/${id}/viewer`
}

// ── 状态与展示 ────────────────────────────────────────────────

export const ACCOUNT_STATUS_LABELS: Record<AccountStatus, string> = {
  unknown: '未检测',
  healthy: '正常',
  expired: '已失效',
  banned: '被封禁',
}

export const ACCOUNT_STATUS_COLORS: Record<AccountStatus, string> = {
  unknown: 'default',
  healthy: 'green',
  expired: 'orange',
  banned: 'red',
}

export const RECORD_STATUS_LABELS: Record<RecordStatus, string> = {
  pending: '排队中',
  running: '发布中',
  success: '已发布',
  failed: '失败',
  unknown: '结果待核验',
}

export const RECORD_STATUS_COLORS: Record<RecordStatus, string> = {
  pending: 'default',
  running: 'processing',
  success: 'green',
  failed: 'red',
  unknown: 'orange',
}
