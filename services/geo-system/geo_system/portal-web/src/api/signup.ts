import http from './client'

export interface SignupStatus {
  enabled: boolean
  password_min_len: number
}

export interface SignupReq {
  org_name: string
  display_name?: string
  industry?: string
  username: string
  email: string
  password: string
}

export const signupApi = {
  status() {
    return http.get<SignupStatus>('/api/v1/public/signup/status')
  },
  signup(req: SignupReq) {
    return http.post<{
      ok: boolean
      organization_id: number
      user_id: number
      service_expires_at: string
      message: string
    }>('/api/v1/public/signup', req)
  },
}
