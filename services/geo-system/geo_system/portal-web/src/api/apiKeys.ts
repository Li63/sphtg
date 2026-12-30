import http from './client'

export interface PortalAPIKey {
  id: number
  tenant_id: number
  user_id: number
  user_name: string
  user_email: string
  user_role: 'org_admin' | 'org_user' | string
  created_by: number
  name: string
  key_prefix: string
  status: number // 1=启用, 0=已吊销
  expires_at: string | null
  last_used_at: string | null
  last_used_ip: string
  revoked_at: string | null
  created_at: string
}

export interface CreatePortalAPIKeyBody {
  name: string
  user_id?: number
  expires_in_days?: number
}

export interface CreatePortalAPIKeyResp {
  item: PortalAPIKey
  key: string
}

export const apiKeysApi = {
  list() {
    return http.get<{ items: PortalAPIKey[] }>('/api/v1/portal/api-keys')
  },
  create(payload: CreatePortalAPIKeyBody) {
    return http.post<CreatePortalAPIKeyResp>('/api/v1/portal/api-keys', payload)
  },
  revoke(id: number) {
    return http.delete<{ ok: boolean }>(`/api/v1/portal/api-keys/${id}`)
  },
}
