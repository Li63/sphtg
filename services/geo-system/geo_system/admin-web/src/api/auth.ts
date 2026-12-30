import http from './client'

export interface MeResp {
  user_id: number
  tenant_id: number
  role: string
  expires_at: string
}

export interface LoginResp {
  token: string
  expires_at: string
  user: {
    id: number
    tenant_id: number
    username: string
    email: string
    role: string
    display_name: string
    avatar_url: string
  }
}

export const authApi = {
  login(email: string, password: string) {
    return http.post<LoginResp>('/api/v1/public/admin/login', { email, password })
  },
  logout() {
    return http.post('/api/v1/public/admin/logout')
  },
  me() {
    return http.get<MeResp>('/api/v1/admin/me')
  },
}
