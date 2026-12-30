import http from './client'

export interface PlatformAccount {
  id: number
  tenant_id: number
  platform_code: string
  account_name: string
  login_name: string
  status: 'unknown' | 'healthy' | 'expired' | 'banned'
  last_check_at?: string
  last_check_note: string
  extra_config?: Record<string, string>
  created_by: number
  created_at: string
  updated_at: string
}

export interface HealthReport {
  ok: boolean
  status: string
  note: string
  quota_left: number
}

export interface PageResp<T> {
  items: T[]
  total: number
}

export interface PlatformOption {
  code: string
  name: string
  // 仅 listPlatforms({ with_account: true }) 模式下后端会回填:该平台对当前租户可用账号数
  account_count?: number
}

// AvailableAccount 是 /platform-accounts/available 的返回元素 — 故意比
// PlatformAccount 简化,只暴露下拉选号需要的字段(账号管理页 / 文章发布 / 自动任务通用)。
export interface AvailableAccount {
  id: number
  account_name: string
  login_name?: string
  is_public_pool?: number
  platform_code: string
  status?: 'unknown' | 'unchecked' | 'healthy' | 'expired' | 'banned'
}

export const platformAccountsApi = {
  // with_account=true 时,只返回该租户至少有 1 个可用账号(自有 + 公共池)的平台。
  // 用于"自动任务模板 / 文章发布"这类下拉,避免用户选了平台再发现没账号。
  listPlatforms(opts?: { with_account?: boolean }) {
    const params: Record<string, string> = {}
    if (opts?.with_account) params.with_account = '1'
    return http.get<{ items: PlatformOption[] }>('/api/v1/portal/platforms', { params })
  },
  list(params: {
    platform_code?: string
    status?: string
    keyword?: string
    page?: number
    page_size?: number
    // 仅返回 publishrule 范围内的"可发布"账号,过滤掉 metric 扫码登录(豆包/DeepSeek 等)
    // 写入的 AI 测评账号;PlatformAccountsView / 文章发布选号一律应传 1。
    publishable_only?: 0 | 1
  }) {
    return http.get<PageResp<PlatformAccount>>('/api/v1/portal/platform-accounts', { params })
  },
  get(id: number) {
    return http.get<PlatformAccount>(`/api/v1/portal/platform-accounts/${id}`)
  },
  save(payload: {
    id?: number
    platform_code: string
    account_name: string
    login_name?: string
    cookie_json?: string
    extra_config?: Record<string, string>
  }) {
    return http.post<PlatformAccount>('/api/v1/portal/platform-accounts', payload)
  },
  remove(id: number) {
    return http.delete(`/api/v1/portal/platform-accounts/${id}`)
  },
  bulkRemove(ids: number[]) {
    return http.post<{ ok: boolean; deleted: number }>('/api/v1/portal/platform-accounts/bulk-delete', { ids })
  },
  check(id: number) {
    return http.post<HealthReport>(`/api/v1/portal/platform-accounts/${id}/check`)
  },
  // listAvailable 拉取当前企业在某平台上的全部可用账号(自有 + 公共池),
  // 用于"先选平台 → 再选账号"两步式发布。
  //
  // 数据规则(后端 platformaccount.Service.AvailableForTenant):
  //   - 已封号(banned)账号也会返回(前端再 disabled),让用户能看到"为什么没法选"
  //   - 公共池账号被回填 is_public_pool=1,UI 上加【公共池】标签
  //
  // 必传 platform_code;空字符串后端会返回全租户全平台账号,不要这么用。
  listAvailable(platformCode: string) {
    return http.get<{ items: AvailableAccount[] }>(
      '/api/v1/portal/platform-accounts/available',
      { params: { platform_code: platformCode } },
    )
  },
}
