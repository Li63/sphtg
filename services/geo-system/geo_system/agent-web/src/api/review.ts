import http from './client'

export interface PendingCounts {
  cert: number
  automation: number
  media: number
  total: number
}

// 自动任务模板(代理审核视图;后端已脱敏 provider/model)。
export interface ReviewTemplate {
  id: number
  tenant_id: number
  name: string
  description: string
  review_status: string
  review_note: string
  schedule_cron: string
  created_at: string
  // 「查看任务内容」只读面板用到的配置字段(后端 toTemplateViews 已透传)
  publish_mode?: 'manual' | 'auto'
  keyword_group_id?: number
  prompt_strategy?: string
  target_platforms?: string[]
  platform_strategy?: string
  auto_cover?: number
  auto_inline_images?: number
  word_count_range?: string
  include_contact_info?: number
  generate_summary?: number
  analyze_target_customer?: number
  enabled?: number
  media_square?: {
    enabled: boolean
    media_kind: 'news' | 'wemedia'
    resource_ids: number[]
  } | null
  // 自媒体通道(发客户自有账号,免审免费);不启用时为 null/undefined
  selfmedia?: {
    enabled: boolean
    account_ids: number[]
  } | null
}

// 媒体广场投放订单(字段较多,保留 index 签名透传)。
export interface MediaOrder {
  id: number
  tenant_id: number
  article_id: number
  article_title?: string
  review_status: string
  status: string
  created_at: string
  [k: string]: unknown
}

type Decision = 'approved' | 'rejected'

export const reviewApi = {
  pendingCounts() {
    return http.get<PendingCounts>('/api/v1/agent/review/pending-counts')
  },
  // 自动任务模板
  listAutomation(params: { review_status?: string; page?: number; page_size?: number }) {
    return http.get<{ items: ReviewTemplate[]; total: number; tenant_names?: Record<number, string> }>(
      '/api/v1/agent/review/automation-templates',
      { params },
    )
  },
  reviewAutomation(id: number, decision: Decision, note: string) {
    return http.post(`/api/v1/agent/review/automation-templates/${id}/review`, { decision, note })
  },
  batchAutomation(ids: number[], decision: Decision, note: string) {
    return http.post<{ ok: boolean; updated: number }>('/api/v1/agent/review/automation/batch', { ids, decision, note })
  },
  // 媒体广场投放订单
  listMedia(params: { review_status?: string; status?: string; page?: number; page_size?: number }) {
    return http.get<{ items: MediaOrder[]; total: number }>('/api/v1/agent/review/media-square/orders', { params })
  },
  reviewMedia(id: number, decision: Decision, note: string) {
    return http.post(`/api/v1/agent/review/media-square/orders/${id}/review`, { decision, note })
  },
  batchMedia(ids: number[], decision: Decision, note: string) {
    return http.post<{ ok: boolean; succeeded: number; failed: { id: number; error: string }[] }>(
      '/api/v1/agent/review/media-square/batch',
      { ids, decision, note },
    )
  },
}
