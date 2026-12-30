// admin-web 端 metric 模块 API。
//
// 与 server 端 internal/app/handlers/metric.go 的 admin 路由一一对应:
//   GET    /api/v1/admin/metric/rules
//   GET    /api/v1/admin/metric/rules/:id
//   POST   /api/v1/admin/metric/rules
//   PUT    /api/v1/admin/metric/rules/:id
//   PATCH  /api/v1/admin/metric/rules/:id/enabled
//   DELETE /api/v1/admin/metric/rules/:id
//
//   GET  /api/v1/admin/metric/automation-templates?review=pending
//   POST /api/v1/admin/metric/automation-templates/:id/review
import http from './client'

export interface MetricRule {
  id: number
  platform_code: string
  platform_name: string
  enabled: number
  is_system: number
  home_url: string
  login_url: string
  // 这些 selector/DSL 字段保留为 unknown,UI 用 JSON 编辑器展示
  input_selectors: string[]
  send_selectors: string[]
  response_selectors: string[]
  logged_in_selectors: string[]
  qrcode_selectors: string[]
  /** 老字段:登录态判定 JS,优先级低于 login_check */
  logged_in_check_js?: string
  /** 打开登录页后、抓二维码前的预备动作(豆包要点"登录"按钮) */
  login_prepare_steps?: unknown[]
  /** 二维码抓取 DSL(留空走默认策略链) */
  qr_capture?: {
    text_anchors?: string[][]
    size_min?: number
    size_max?: number
    strategies?: string[]
    svg_min_circles?: number
    ancestor_lookup?: number
  } | null
  /** 登录态判定 DSL(优先级最高) */
  login_check?: {
    all_of?: unknown[]
    any_of?: unknown[]
    js?: string
  } | null
  captcha_config?: { selectors?: string[]; keywords?: string[] }
  prepare_steps?: unknown[]
  done_detection: {
    mode: string
    stable_for_ms?: number
    interval_ms?: number
    min_length?: number
    extra_js?: string
  }
  screenshot_config: {
    mode: string
    expand_css?: string
    scroll_repeats?: number
    selector?: string
  }
  /** 分享链接抓取 DSL:enabled=true 后答复完成自动「点分享→全选→复制链接」抓回官方分享链接(取代截图);留空=走截图 */
  share_config?: {
    enabled?: boolean
    steps?: unknown[]
    link_selector?: string
    from_clipboard?: boolean
    link_regex?: string
    wait_ms?: number
  } | null
  /** 联网搜索信源 CSS 选择器数组(命中答复里搜索结果卡片/引用区的 <a> 链接;留空=不抓信源) */
  citation_selectors?: string[]
  /** 网络层答案抽取 DSL:答案不进 DOM、只走流式 API 的平台(如纳米AI)。⚠ 仅 Python 引擎支持 */
  answer_api?: {
    url_pattern?: string
    format?: string
    text_path?: string
    type_path?: string
    type_value?: string
    prefer_longest?: boolean
    render_via_reload?: boolean
  } | null
  /** 网络层信源抽取 DSL:信源 URL 不在 DOM、只走对话流 API 的平台(如元宝)。⚠ 仅 Python 引擎支持 */
  citation_api?: {
    url_pattern?: string
    format?: string
    type_path?: string
    type_value?: string
    docs_path?: string
    url_field?: string
    title_field?: string
  } | null
  /** 账号显示名抓取 JS:登录后抓平台用户名存为账号备注。⚠ 仅 Python 引擎用(裸 JS 非 JSON) */
  account_name_js?: string
  /** 网络层账号名抽取 DSL:被动捕获页面登录后请求的 profile API 取昵称(doubao/deepseek/nano_ai)。⚠ 仅 Python */
  account_name_api?: {
    url_pattern?: string
    name_path?: string
  } | null
  health_check?: {
    url?: string
    success_selector?: string
    expired_selector?: string
    banned_selector?: string
  }
  ask_timeout_sec: number
  created_at: string
  updated_at: string
}

export interface SeedItem {
  platform_code: string
  ok: boolean
  error?: string
}
export interface SeedReport {
  at: string
  items: SeedItem[]
}
export interface RulesDiagnose {
  db_count: number
  enabled_count: number
  system_count: number
  builtin_count: number
  builtin_codes: string[]
  missing_builtins: string[]
  last_seed_report?: SeedReport
}

export type ReviewStatus = 'pending' | 'approved' | 'rejected'

export interface MetricAutomationTemplate {
  id: number
  tenant_id: number
  name: string
  description: string
  brand_name: string
  product_description: string
  brand_description: string
  region: string
  platforms: string
  question_count: number
  schedule_cron: string
  next_run_at?: string
  last_run_at?: string
  review_status: ReviewStatus
  review_note: string
  reviewed_by: number
  reviewed_at?: string
  enabled: number
  created_at: string
  updated_at: string
}

export const adminMetricApi = {
  // ── 规则 ────────────────────────────
  listRules(kw?: string) {
    return http.get<{ items: MetricRule[] }>('/api/v1/admin/metric/rules', {
      params: { kw },
    })
  },
  getRule(id: number) {
    return http.get<MetricRule>(`/api/v1/admin/metric/rules/${id}`)
  },
  saveRule(payload: Partial<MetricRule>) {
    if (payload.id) {
      return http.put<MetricRule>(`/api/v1/admin/metric/rules/${payload.id}`, payload)
    }
    return http.post<MetricRule>('/api/v1/admin/metric/rules', payload)
  },
  setRuleEnabled(id: number, enabled: boolean) {
    return http.patch(`/api/v1/admin/metric/rules/${id}/enabled`, { enabled })
  },
  deleteRule(id: number) {
    return http.delete(`/api/v1/admin/metric/rules/${id}`)
  },
  /** 强制重置 metric_rules 为 seed.go 中的内置规则(8 个内置平台:豆包/DeepSeek/通义千问/元宝/Kimi/文心/Z.ai/纳米AI)。 */
  resetDefaults() {
    return http.post<{ ok: boolean }>('/api/v1/admin/metric/rules/reset-defaults')
  },
  /** 诊断当前 DB 与 seed.go 一致性,看 missing_builtins 就知道哪个内置规则没在 DB。 */
  diagnose() {
    return http.get<RulesDiagnose>('/api/v1/admin/metric/rules/diagnose')
  },

  // ── 模板审核 ─────────────────────────
  // owner: 审核范围(direct=直属/all=全部/数字=指定代理)
  listAutomationTemplates(review?: ReviewStatus, owner?: string) {
    return http.get<{
      items: MetricAutomationTemplate[]
      owners?: Record<number, { agent_id: number; agent_name: string }>
    }>(
      '/api/v1/admin/metric/automation-templates',
      { params: { review, owner } },
    )
  },
  reviewAutomationTemplate(id: number, approved: boolean, note: string) {
    return http.post(`/api/v1/admin/metric/automation-templates/${id}/review`, {
      approved,
      note,
    })
  },
  /** 批量审核:对仍 pending 的 ids 统一 approved/rejected,返回实际更新条数。 */
  batchReviewAutomationTemplates(ids: number[], approved: boolean, note: string) {
    return http.post<{ ok: boolean; updated: number }>(
      '/api/v1/admin/review/metric-automation/batch',
      { ids, approved, note },
    )
  },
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
