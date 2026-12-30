import http from './client'

// 公告(需求1)。受众:direct_customers 直属客户 / agents 中心代理 / agent_customers 非直属客户 /
// own_customers 代理客户 / node_agents 独立部署节点代理(经联邦下发,节点 admin 展示)。
export type AnnouncementAudience =
  | 'direct_customers'
  | 'agents'
  | 'agent_customers'
  | 'own_customers'
  | 'node_agents'

export interface Announcement {
  id: number
  agent_tenant_id: number
  audience: AnnouncementAudience
  page_key: string
  // 分类:notice 普通通知(默认,进顶部通知铃铛)/ biz_school 商学院(进企业门户「商学院」栏目)。
  category?: 'notice' | 'biz_school'
  title: string
  content: string
  level: 'info' | 'warning' | 'critical'
  popup_frequency: 'once' | 'daily' | 'every'
  pinned: number
  status: number
  start_at?: string | null
  end_at?: string | null
  created_by: number
  created_at: string
  updated_at: string
}

export interface AnnouncementInput {
  audience: AnnouncementAudience
  page_key: string
  // 分类:notice 普通通知(默认)/ biz_school 商学院。不传后端默认 notice。
  category?: string
  title: string
  content: string
  level: string
  popup_frequency: string
  pinned: number
  status: number
}

export const announcementApi = {
  list(params: { audience?: string; category?: string; page?: number; page_size?: number }) {
    return http.get<{ items: Announcement[]; total: number }>('/api/v1/admin/announcements', { params })
  },
  create(payload: AnnouncementInput) {
    return http.post<{ item: Announcement }>('/api/v1/admin/announcements', payload)
  },
  update(id: number, fields: Partial<AnnouncementInput>) {
    return http.put<{ ok: boolean }>(`/api/v1/admin/announcements/${id}`, fields)
  },
  remove(id: number) {
    return http.delete<{ ok: boolean }>(`/api/v1/admin/announcements/${id}`)
  },
  // 批量:删除 / 上下架(status 0|1)/ 置顶(pinned 0|1)。返回实际命中条数 affected。
  batchDelete(ids: number[]) {
    return http.post<{ ok: boolean; affected: number }>('/api/v1/admin/announcements/batch-delete', { ids })
  },
  batchStatus(ids: number[], status: number) {
    return http.post<{ ok: boolean; affected: number }>('/api/v1/admin/announcements/batch-status', { ids, status })
  },
  batchPinned(ids: number[], pinned: number) {
    return http.post<{ ok: boolean; affected: number }>('/api/v1/admin/announcements/batch-pinned', { ids, pinned })
  },
  // 节点侧:经联邦从中心拉「node_agents」公告(非节点返回空)。只读展示。
  centralInbox() {
    return http.get<{ items: Announcement[]; error?: string }>('/api/v1/admin/central-announcements')
  },
}
