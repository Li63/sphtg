import http from './client'

export interface DesktopDevice {
  id: string
  user_id: number
  name: string
  os: string
  client_version: string
  access_expires_at: string
  refresh_expires_at: string
  revoked_at?: string
  last_seen_at?: string
  created_at: string
}

export const desktopDevicesApi = {
  list: () => http.get<{ items: DesktopDevice[] }>('/api/v1/portal/desktop/devices', { headers: { 'X-Silent': '1' } }),
  revoke: (id: string) => http.delete(`/api/v1/portal/desktop/devices/${encodeURIComponent(id)}`),
}
