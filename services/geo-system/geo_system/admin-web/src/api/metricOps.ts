import http from './client'

// metric-ops:运营方 AI 测评账号管理 + 交互式登录 + 报告 PDF 导出。
//
// 与 portal 的 metricApi 同源(三份同源惯例):后端复用同一批 metric handler,仅挂载在
// /api/v1/admin/metric-ops 下(经 AdminOperatorClaims 把操作租户改写为内部售前工作台组织)。
// 账号归运营方自己所有,与企业自有账号隔离;中心超管账号也供企业平台托管测评使用。

export const METRIC_OPS_BASE = '/api/v1/admin/metric-ops'

export type LoginSessionStatus = 'waiting' | 'scanned' | 'success' | 'expired' | 'failed' | 'cancelled'

// LoginSessionPhase 登录会话主阶段(与 status 正交):前端按 phase 切视图,关闭/取消按 status。
export type LoginSessionPhase = 'interactive_login' | 'qr_scan' | 'probing' | 'captcha_pending' | 'finalizing' | 'manual_browse' | 'manual_saving'

export interface LoginSession {
  id: number
  /** 平台端打开窗口时，该账号已在执行的询问数；仅创建响应提供。 */
  active_query_count?: number
  tenant_id: number
  platform_code: string
  account_id: number
  status: LoginSessionStatus
  qrcode_image: string
  proxy_id: number
  network_route: NetworkRoute
  expires_at: string
  note: string
  created_at: string
  updated_at: string
  phase?: LoginSessionPhase
  captcha_solved?: number
  manual_confirm?: number
}

export interface PlatformInfo {
  code: string
  name: string
  /** 运营方是否已绑定该平台账号 */
  bound?: boolean
  /** 账号健康状态:healthy / expired / banned / unknown */
  health?: string
  bindable_reason?: string
  account_id?: number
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
  last_probe?: { status: 'running' | 'success' | 'failed'; failure_reason?: string; checked_at: string }
}

/** 平台账号保活检测结果 */
export interface AccountHealthReport {
  ok?: boolean
  status?: string
  note?: string
}

export interface QueueBlocker {
  proxy_id: number
  held: number
  pending: number
  wait_minutes: number
  query_ids: string
  account_ids: string
}

/** 运营方被分配的代理 IP 展示信息(脱敏;可能为 null=暂未分配) */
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

export interface HealthyProxyOption {
  id: number
  ip: string
  location?: string
  status: string
  enabled: number
  account_count: number
}

export interface AccountProxyRoute {
  proxy_id: number
  proxy_ip: string
  proxy_location?: string
  proxy_status: string
  pinned: boolean
}

export interface AccountProxyRoutesResult {
  default_proxy_id: number
  proxies: HealthyProxyOption[]
  routes: Record<string, AccountProxyRoute>
}

export interface SetAccountProxyResult {
  ok: boolean
  account_id: number
  source_proxy_id: number
  target_proxy_id: number
  pinned: boolean
  pending_queries_updated: number
}

export interface RebalanceProxySummary {
  id: number
  ip: string
  location?: string
  before_count: number
  after_count: number
}

export interface RebalancePlanItem {
  account_id: number
  platform_code: string
  account_name: string
  status: string
  source_proxy_id: number
  target_proxy_id: number
  changed: boolean
}

export interface RebalanceSkippedItem {
  account_id: number
  platform_code: string
  account_name: string
  reason: string
}

export interface RebalanceAccountProxiesResult {
  dry_run: boolean
  proxies: RebalanceProxySummary[]
  plan: RebalancePlanItem[]
  applied_count: number
  unchanged_count: number
  skipped: RebalanceSkippedItem[]
}

export const metricOpsApi = {
  queueBlockers() {
    return http.get<{ blockers: QueueBlocker[] }>(`${METRIC_OPS_BASE}/queue-blockers`, {
      headers: { 'X-Silent': 'true' },
    })
  },
  listPlatforms() {
    return http.get<{ items: PlatformInfo[] }>(`${METRIC_OPS_BASE}/platforms`)
  },

  // ── 账号管理 ─────────────────────────────────────────────
  listAccounts() {
    return http.get<{ items: MetricAccount[]; platforms: Record<string, string> }>(
      `${METRIC_OPS_BASE}/accounts`,
    )
  },
  deleteAccount(accountId: number) {
    return http.delete<{ ok: boolean }>(`${METRIC_OPS_BASE}/accounts/${accountId}`)
  },
  // 粘贴 Cookie 文本添加账号(交互式登录之外的第二种方式);永远新建一行,同平台可多账号。
  addAccountByCookie(platformCode: string, cookieText: string, accountName = '') {
    return http.post<{ ok: boolean; account_id: number }>(`${METRIC_OPS_BASE}/accounts/by-cookie`, {
      platform_code: platformCode,
      cookie_text: cookieText,
      account_name: accountName,
    })
  },
  renameAccount(accountId: number, accountName: string) {
    return http.put<{ ok: boolean; account_name: string }>(
      `${METRIC_OPS_BASE}/accounts/${accountId}/name`,
      { account_name: accountName },
    )
  },
  // 主动跑一次账号保活检测:内部启浏览器加载 cookies 跑 ~30s,调用方要有 loading。
  checkAccountHealth(accountId: number) {
    return http.post<AccountHealthReport>(`${METRIC_OPS_BASE}/accounts/${accountId}/check`, undefined, {
      headers: { 'X-Silent': 'true' },
    })
  },

  createBrowserSession(accountId: number) {
    return http.post<LoginSession>(`${METRIC_OPS_BASE}/accounts/${accountId}/browser-sessions`)
  },
  getBrowserSession(id: number) {
    return http.get<LoginSession>(`${METRIC_OPS_BASE}/browser-sessions/${id}`, {
      headers: { 'X-Silent': 'true' },
    })
  },
  saveBrowserSession(id: number) {
    return http.post<LoginSession>(`${METRIC_OPS_BASE}/browser-sessions/${id}/save`, undefined, {
      timeout: 70000,
    })
  },
  closeBrowserSession(id: number) {
    return http.delete<{ ok: boolean }>(`${METRIC_OPS_BASE}/browser-sessions/${id}`, {
      headers: { 'X-Silent': 'true' },
      timeout: 40000,
    })
  },

  // ── 交互式登录会话 ────────────────────────────────────────
  // accountId>0 = 重新登录(只刷新该账号登录态);0 = 新增账号(同平台可多账号)。
  createLoginSession(platformCode: string, accountId = 0) {
    return http.post<LoginSession>(`${METRIC_OPS_BASE}/login-sessions`, {
      platform_code: platformCode,
      debug: false,
      account_id: accountId,
    })
  },
  getLoginSession(id: number) {
    // 轮询用,失败静默
    return http.get<LoginSession>(`${METRIC_OPS_BASE}/login-sessions/${id}`, {
      headers: { 'X-Silent': 'true' },
    })
  },
  // 关闭弹窗时通知后端立即停浏览器;失败静默(会话也会到 expires_at 自然结束)。
  cancelLoginSession(id: number) {
    return http.delete(`${METRIC_OPS_BASE}/login-sessions/${id}`, {
      headers: { 'X-Silent': 'true' },
    })
  },
  // 画面里已登录但系统判不出来时,用户点「我已登录」→ worker 下一轮直接收 cookies。
  confirmLoginSession(id: number) {
    return http.post(`${METRIC_OPS_BASE}/login-sessions/${id}/confirm`)
  },
  // captcha_pending 阶段用户完成人机验证后点「我已通过验证」。
  notifyCaptchaSolved(id: number) {
    return http.post(`${METRIC_OPS_BASE}/login-sessions/${id}/captcha-solved`)
  },

  // 运营方被分配的代理 IP(登录弹窗展示;null=暂无可用代理,登录会明确失败)。
  myProxy() {
    return http.get<{ proxy: ProxyDisplay | null }>(`${METRIC_OPS_BASE}/my-proxy`)
  },

  // ── 账号级代理 IP 路由（仅超管端） ─────────────────────────
  listAccountProxyRoutes() {
    return http.get<AccountProxyRoutesResult>(`${METRIC_OPS_BASE}/accounts/proxy-routes`)
  },
  setAccountProxy(accountId: number, proxyId: number) {
    return http.put<SetAccountProxyResult>(`${METRIC_OPS_BASE}/accounts/${accountId}/proxy`, {
      proxy_id: proxyId,
    })
  },
  rebalanceAccountProxies(dryRun: boolean) {
    return http.post<RebalanceAccountProxiesResult>(`${METRIC_OPS_BASE}/accounts/rebalance-proxies`, {
      dry_run: dryRun,
    })
  },

  // ── 体检报告 PDF ─────────────────────────────────────────
  // 导出某次体检(metric 任务)的完整报告 PDF;任务在发起方名下,须任务已完成出报告。
  exportTaskPDF(taskId: number) {
    return http.get<ArrayBuffer>(`${METRIC_OPS_BASE}/tasks/${taskId}/export-pdf`, {
      responseType: 'arraybuffer',
      timeout: 60000, // chromium 渲染较慢,给足时间
      headers: { 'X-Silent': 'true' }, // 错误由调用方处理
    })
  },
}

export function buildMetricOpsBrowserViewerWsUrl(sessionId: number): string {
  const loc = window.location
  const proto = loc.protocol === 'https:' ? 'wss:' : 'ws:'
  return `${proto}//${loc.host}${METRIC_OPS_BASE}/browser-sessions/${sessionId}/viewer`
}
