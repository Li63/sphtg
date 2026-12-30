import http from './client'

export interface Proxy {
  id: number
  ip: string
  port: number
  username: string
  protocol: string
  location: string
  expires_at?: string
  last_check_at?: string
  last_check_latency_ms: number
  last_check_note: string
  status: 'unknown' | 'healthy' | 'failed' | 'expired'
  enabled: number
  created_at: string
  updated_at: string
  quota?: ProxyQuota
  binding_count: number
  assigned_agent_count?: number
  last_assigned_at?: string
}

export interface ProxyQuota {
  period_start?: string
  period_end?: string
  quota_gb: number
  used_gb: number
  usage_ratio: number
  state: 'normal' | 'warning' | 'deprioritized' | 'blocked' | 'unknown' | 'stale'
  captured_at?: string
}

export interface ProxySummary {
  total_quota_gb: number
  total_used_gb: number
  highest_usage_gb: number
  highest_usage_ratio: number
  highest_proxy_ip: string
  blocked_count: number
  unknown_count: number
}

export interface ProxyBrief {
  id: number
  ip: string
  location: string
  status: 'unknown' | 'healthy' | 'failed' | 'expired'
  enabled: number
}

export type ProxyBindingType = 'tenant_fixed' | 'tenant_shared' | 'account'

export interface ProxyBindingItem {
  assignment_id: number
  binding_type: ProxyBindingType
  tenant_id: number
  tenant_name: string
  platform_code: string
  account_id: number
  account_name: string
  account_status: string
  is_public_pool: boolean
  publish_running: boolean
  assigned_at: string
  note: string
}

export interface ProxyBindingsResult {
  proxy: ProxyBrief
  total: number
  tenant_fixed_count: number
  tenant_shared_count: number
  account_count: number
  items: ProxyBindingItem[]
}

export type ProxyMigrateMode = 'drain' | 'rebalance'

export interface ProxyMigrateRequest {
  mode: ProxyMigrateMode
  limit?: number
  target_proxy_ids?: number[]
  disable_source?: boolean
}

export interface ProxyMigrateSourceSummary extends ProxyBrief {
  before_count: number
  after_count: number
}

export interface ProxyMigrateTargetSummary {
  id: number
  ip: string
  location: string
  status: 'unknown' | 'healthy' | 'failed' | 'expired'
  before_count: number
  added_count: number
  after_count: number
}

export interface ProxyMigrateItem {
  assignment_id: number
  group_kind: 'tenant' | 'account'
  tenant_id: number
  platform_code: string
  account_id: number
  account_name: string
  target_proxy_id: number
  target_proxy_ip: string
  same_platform_conflict: boolean
}

export interface ProxyMigrateSkippedItem {
  assignment_id: number
  group_kind: 'tenant' | 'account'
  tenant_id: number
  platform_code: string
  account_id: number
  account_name: string
  reason: 'publish_running' | 'no_eligible_target' | string
}

export interface ProxyMigrateResult {
  source: ProxyMigrateSourceSummary
  mode: ProxyMigrateMode
  dry_run: boolean
  total_bindings: number
  planned_count: number
  migrated_count: number
  skipped_count: number
  remaining_count: number
  source_disabled: boolean
  targets: ProxyMigrateTargetSummary[]
  items: ProxyMigrateItem[]
  skipped: ProxyMigrateSkippedItem[]
}

export const proxiesApi = {
  list(params?: { keyword?: string; status?: string; page?: number; page_size?: number }) {
    return http.get<{ items: Proxy[]; total: number; summary: ProxySummary }>('/api/v1/admin/proxies', { params })
  },
  listBindings(id: number) {
    return http.get<ProxyBindingsResult>(`/api/v1/admin/proxies/${id}/bindings`)
  },
  previewMigrate(id: number, payload: ProxyMigrateRequest) {
    return http.post<ProxyMigrateResult>(`/api/v1/admin/proxies/${id}/migrate/preview`, payload)
  },
  migrate(id: number, payload: ProxyMigrateRequest) {
    return http.post<ProxyMigrateResult>(`/api/v1/admin/proxies/${id}/migrate`, payload)
  },
  importLines(text: string) {
    return http.post<{ created: number; skipped: number; errors: string[] }>(
      '/api/v1/admin/proxies/import', { text },
    )
  },
  check(id: number) {
    return http.post<Proxy>(`/api/v1/admin/proxies/${id}/check`)
  },
  setEnabled(id: number, enabled: 0 | 1) {
    return http.patch(`/api/v1/admin/proxies/${id}/enabled`, { enabled })
  },
  updateExpiry(id: number, expiresAt: string | null) {
    return http.patch<Proxy>(`/api/v1/admin/proxies/${id}/expiry`, { expires_at: expiresAt })
  },
  setUsage(id: number, payload: {
    period_start: string
    period_end?: string
    quota_gb: number
    used_gb: number
    note?: string
  }) {
    return http.put<ProxyQuota>(`/api/v1/admin/proxies/${id}/usage`, payload)
  },
  remove(id: number) {
    return http.delete(`/api/v1/admin/proxies/${id}`)
  },
}
