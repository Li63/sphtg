import http from './client'

// 代理管理自己的站群实例，并为名下企业分配账号、开通子站及查看发布诊断。
const BASE = '/api/v1/agent/station-group'

export interface SgAccount {
  id: number
  owner_scope: string
  owner_id: number
  name: string
  base_url: string
  status: number
  last_health_at: string | null
  created_at: string
  updated_at: string
}

export interface SgSavePayload {
  id?: number
  name: string
  base_url: string
  api_key?: string
  status?: number
}

export interface TenantSubsite {
  id: number
  tenant_id: number
  account_id: number
  remote_subsite_id: number
  subsite_url: string
  region_name: string
  master_domain: string
  status: number
  created_at: string
  updated_at: string
}

export interface TenantAssignRow {
  id: number
  tenant_id: number
  account_id: number
  subsite_quota: number
  status: number
  sync_status: 'active' | 'syncing' | 'error' | string
  sync_error?: string
  created_at: string
  updated_at: string
}

export interface StationRegion {
  id: number
  name: string
  province: string
  city: string
  level: number
}

export interface StationPublishDiagnostic {
  id: number
  seq_no: number
  tenant_id: number
  strategy: 'each' | 'random' | 'round_robin' | string
  keyword: string
  title: string
  total_count: number
  success_count: number
  failed_count: number
  canceled_count: number
  status: string
  cancel_requested: boolean
  created_at: string
  updated_at: string
  finished_at?: string | null
}

export interface StationGroupStats {
  total_tasks: number
  active_tasks: number
  succeeded_tasks: number
  failed_tasks: number
  pending_items: number
  running_items: number
  succeeded_items: number
  failed_items: number
}

export interface TenantStationDetail {
  subsites: TenantSubsite[]
  assigns: TenantAssignRow[]
}

export const stationGroupApi = {
  list() {
    return http.get<{ items: SgAccount[] }>(`${BASE}/accounts`)
  },
  save(payload: SgSavePayload) {
    return http.post<{ account: SgAccount }>(`${BASE}/accounts`, payload)
  },
  remove(id: number) {
    return http.delete<{ deleted: number }>(`${BASE}/accounts/${id}`)
  },
  ping(id: number) {
    return http.post<{ ok: boolean; error?: string }>(`${BASE}/accounts/${id}/ping`, {})
  },
  assignTenant(payload: { tenant_id: number; account_id: number; quota: number }) {
    return http.post<{ ok: boolean; assign?: TenantAssignRow }>(`${BASE}/tenants/assign`, payload)
  },
  provisionTenant(payload: {
    tenant_id: number
    account_id: number
    master_domain: string
    schemes: string[]
    region_ids: number[]
    count: number
  }) {
    return http.post<{ created: number; skipped: number; quota_left: number; subsites: TenantSubsite[] }>(
      `${BASE}/tenants/provision`,
      payload,
    )
  },
  tenantSubsites(tid: number) {
    return http.get<TenantStationDetail>(`${BASE}/tenants/${tid}/subsites`)
  },
  regions(accountID: number, params: { keyword?: string; page?: number; page_size?: number } = {}) {
    return http.get<{ list: StationRegion[]; total: number; page: number; page_size: number }>(`${BASE}/regions`, {
      params: { ...params, account_id: accountID },
      headers: { 'X-Silent': '1' },
    })
  },
  tenantTasks(tid: number, params: { page?: number; page_size?: number } = {}) {
    return http.get<{ items: StationPublishDiagnostic[]; total: number; page?: number; page_size?: number }>(
      `${BASE}/tenants/${tid}/tasks`,
      { params, headers: { 'X-Silent': '1' } },
    )
  },
  tenantStats(tid: number) {
    return http.get<{ task_stats: StationGroupStats }>(`${BASE}/tenants/${tid}/stats`, { headers: { 'X-Silent': '1' } })
  },
}
