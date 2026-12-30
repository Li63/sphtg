import http from './client'

// 公告(需求1)展示端视图:公告字段 + 当前用户的弹窗/不再提示状态。
export interface AnnouncementView {
  id: number
  agent_tenant_id: number
  audience: string
  page_key: string
  title: string
  content: string
  level: 'info' | 'warning' | 'critical'
  popup_frequency: 'once' | 'daily' | 'every'
  pinned: number
  status: number
  created_at: string
  dismissed: boolean
  last_popped_at?: string | null
}

export const announcementApi = {
  // 当前用户可见公告(后端已按归属解析 + 按页面覆盖)。
  inbox() {
    return http.get<{ items: AnnouncementView[] }>('/api/v1/portal/announcements')
  },
  // 记录一次弹窗(频率控制)。
  markPopped(id: number) {
    return http.post(`/api/v1/portal/announcements/${id}/popped`)
  },
  // 用户「不再提示」。
  dismiss(id: number) {
    return http.post(`/api/v1/portal/announcements/${id}/dismiss`)
  },
}
