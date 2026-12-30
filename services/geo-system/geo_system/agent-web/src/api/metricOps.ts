import http from './client'

// metric-ops:代理(售前 GEO 体检)【自有】AI 测评账号管理 + 交互式登录 + 报告 PDF 导出。
//
// 与 portal 的 metricApi 同源(三份同源惯例):后端复用同一批 metric handler,仅挂载在
// /api/v1/agent/metric-ops 下(claims.TenantID 本就是代理组织 id,须超管授权 geo_checkup_enabled)。
// 账号归代理自己所有,与任何企业客户的测评账号完全隔离。

export const METRIC_OPS_BASE = '/api/v1/agent/metric-ops'

export type LoginSessionStatus = 'waiting' | 'scanned' | 'success' | 'expired' | 'failed' | 'cancelled'

// LoginSessionPhase 登录会话主阶段(与 status 正交):前端按 phase 切视图,关闭/取消按 status。
export type LoginSessionPhase = 'interactive_login' | 'qr_scan' | 'probing' | 'captcha_pending' | 'finalizing'

export interface LoginSession {
  id: number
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
}

/** 平台账号保活检测结果 */
export interface AccountHealthReport {
  ok?: boolean
  status?: string
  note?: string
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

export const metricOpsApi = {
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
    return http.post<AccountHealthReport>(`${METRIC_OPS_BASE}/accounts/${accountId}/check`)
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
