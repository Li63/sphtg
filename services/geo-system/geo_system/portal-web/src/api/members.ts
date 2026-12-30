import http from './client'

export interface PortalMember {
  id: number
  tenant_id?: number
  email: string
  username?: string
  display_name?: string
  role: 'org_user'
  status: number
  created_at?: string
  updated_at?: string
}

export interface CreatePortalMemberBody {
  email: string
  display_name: string
  password?: string
}

export interface MemberCredentialResp {
  user?: PortalMember
  member?: PortalMember
  initial_password?: string
  generated_password?: string
  password?: string
}

export const membersApi = {
  list() {
    return http.get<{ items: PortalMember[]; total?: number }>('/api/v1/portal/users')
  },
  create(body: CreatePortalMemberBody) {
    return http.post<MemberCredentialResp>('/api/v1/portal/users', body)
  },
  setStatus(id: number, status: number) {
    return http.patch<{ ok: boolean }>(`/api/v1/portal/users/${id}/status`, { status })
  },
  resetPassword(id: number) {
    return http.post<MemberCredentialResp>(`/api/v1/portal/users/${id}/reset-password`)
  },
}
