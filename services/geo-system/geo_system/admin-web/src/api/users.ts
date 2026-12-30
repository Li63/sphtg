import http from './client'

export interface User {
  id: number
  tenant_id: number
  username: string
  email: string
  phone: string
  // 本页(用户管理)仅面向"平台超管 + 企业账号";代理账号(agent_admin/agent_user)归
  // 「代理管理」页,后端 /admin/users 默认已剔除,故此处 role 不含 agent_*。
  role: 'super_admin' | 'org_admin' | 'org_user'
  display_name: string
  avatar_url: string
  status: number
  last_login_at?: string
  last_login_ip: string
  created_at: string
  updated_at: string
}

export interface PageResp<T> {
  items: T[]
  total: number
}

export const usersApi = {
  list(params: { tenant_id?: number; role?: string; status?: number; keyword?: string; page?: number; page_size?: number }) {
    return http.get<PageResp<User>>('/api/v1/admin/users', { params })
  },
  create(payload: {
    tenant_id: number
    username: string
    email: string
    password: string
    role: string
    display_name?: string
  }) {
    return http.post<User>('/api/v1/admin/users', payload)
  },
  resetPassword(id: number, password: string) {
    return http.post(`/api/v1/admin/users/${id}/reset-password`, { password })
  },
  setStatus(id: number, status: 0 | 1) {
    return http.patch(`/api/v1/admin/users/${id}/status`, { status })
  },
  remove(id: number) {
    return http.delete(`/api/v1/admin/users/${id}`)
  },
}
