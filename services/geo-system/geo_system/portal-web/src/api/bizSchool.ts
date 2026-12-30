import http from './client'

// 商学院:为企业下发的「更新信息 / 运营技巧」内容(只读消费)。
// content 为纯文本(运营者 textarea 录入,支持换行;门户按 white-space:pre-wrap 渲染,不走 v-html)。
export interface BizSchoolItem {
  id: number
  title: string
  content: string // 纯文本(支持换行)
  level: string
  pinned: number
  category: string // 固定为 'biz_school'
  created_at: string
  dismissed: boolean
  last_popped_at?: string | null
}

export const bizSchoolApi = {
  // 当前企业可见的商学院内容(后端已按归属解析)。
  list() {
    return http.get<{ items: BizSchoolItem[] }>('/api/v1/portal/biz-school')
  },
}
