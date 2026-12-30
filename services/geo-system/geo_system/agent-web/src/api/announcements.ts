import http from './client'

// 公告(需求1)。
export interface Announcement {
  id: number
  agent_tenant_id: number
  audience: string
  category: string // notice=普通通知(默认) / biz_school=商学院
  page_key: string
  title: string
  content: string
  level: 'info' | 'warning' | 'critical'
  popup_frequency: 'once' | 'daily' | 'every'
  pinned: number
  status: number
  created_at: string
  updated_at: string
}

// 展示端视图:公告 + 当前用户弹窗/不再提示状态。
export interface AnnouncementView extends Announcement {
  dismissed: boolean
  last_popped_at?: string | null
}

export interface AnnouncementInput {
  page_key: string
  title: string
  content: string
  level: string
  popup_frequency: string
  pinned: number
  status: number
  category?: string // notice(默认) / biz_school
}

// 代理管理自己发给客户的公告(own_customers)。
export const announcementApi = {
  list(params: { category?: string; page?: number; page_size?: number }) {
    return http.get<{ items: Announcement[]; total: number }>('/api/v1/agent/announcements', { params })
  },
  create(payload: AnnouncementInput) {
    return http.post<{ item: Announcement }>('/api/v1/agent/announcements', payload)
  },
  update(id: number, fields: Partial<AnnouncementInput>) {
    return http.put<{ ok: boolean }>(`/api/v1/agent/announcements/${id}`, fields)
  },
  remove(id: number) {
    return http.delete<{ ok: boolean }>(`/api/v1/agent/announcements/${id}`)
  },
  // 批量:删除 / 上下架(status 0|1)/ 置顶(pinned 0|1)。返回实际命中条数 affected。
  batchDelete(ids: number[]) {
    return http.post<{ ok: boolean; affected: number }>('/api/v1/agent/announcements/batch-delete', { ids })
  },
  batchStatus(ids: number[], status: number) {
    return http.post<{ ok: boolean; affected: number }>('/api/v1/agent/announcements/batch-status', { ids, status })
  },
  batchPinned(ids: number[], pinned: number) {
    return http.post<{ ok: boolean; affected: number }>('/api/v1/agent/announcements/batch-pinned', { ids, pinned })
  },
}

// 代理端展示:超管发给代理的公告。
export const announcementInboxApi = {
  inbox() {
    return http.get<{ items: AnnouncementView[] }>('/api/v1/agent/announcement-inbox')
  },
  markPopped(id: number) {
    return http.post(`/api/v1/agent/announcement-inbox/${id}/popped`)
  },
  dismiss(id: number) {
    return http.post(`/api/v1/agent/announcement-inbox/${id}/dismiss`)
  },
}
