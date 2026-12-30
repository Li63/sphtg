import http from './client'
import type { NetworkRoute } from './metric'

const base = '/api/v1/portal/douyin-life'
// The isolated official browser may need a full navigation timeout before it
// can report a section-level failure. Keep this longer than the API's 30s
// navigation limit so the portal can display the actual result.
const silent = { headers: { 'X-Silent': '1' }, timeout: 120000 }

export interface DouyinLifeBinding {
  group_id: string
  group_name: string
  status: 'active' | 'expired'
  accounts: Array<{ id: string; name: string }>
}

export interface DouyinLifeSection {
  status: 'ok' | 'empty' | 'error'
  error?: string
  metrics?: Array<{ key: string; label: string; value: string; unit?: string }>
  columns?: Array<{ key: string; label: string }>
  rows?: Array<Record<string, string>>
}

export interface DouyinLifeOverview {
  start_date: string
  end_date: string
  account_id: string
  source_at?: string
  sections: {
    outcome: DouyinLifeSection
    traffic: DouyinLifeSection
    channels: DouyinLifeSection
    products: DouyinLifeSection
    stores: DouyinLifeSection
  }
}

export interface DouyinLifeLoginSession {
  id: number
  status: string
  phase?: string
  note?: string
  network_route?: NetworkRoute
  viewer_url?: string
}

export const douyinLifeApi = {
  binding: () => http.get<{ binding: DouyinLifeBinding | null }>(`${base}/binding`, silent),
  importCookie: (cookieText: string) =>
    http.post<{ binding: DouyinLifeBinding }>(`${base}/cookie-import`, { cookie_text: cookieText }, silent),
  startLogin: () =>
    http.post<DouyinLifeLoginSession>(`${base}/login-sessions`, {}, silent),
  loginSession: (id: number) => http.get<DouyinLifeLoginSession>(`${base}/login-sessions/${id}`, silent),
  confirmLogin: (id: number) => http.post<DouyinLifeLoginSession>(`${base}/login-sessions/${id}/confirm`, {}, silent),
  cancelLogin: (id: number) => http.delete(`${base}/login-sessions/${id}`, silent),
  overview: (startDate: string, endDate: string, accountId?: string) =>
    http.get<DouyinLifeOverview>(`${base}/overview`, {
      params: { start_date: startDate, end_date: endDate, ...(accountId ? { account_id: accountId } : {}) },
      ...silent,
    }),
}
