import http from './client'

export interface SnapshotEntry {
  ts: number
  file: string
  step?: string
}

export interface StepHistEntry {
  ts: number
  step: string
}

export interface PublishRecordExtra {
  current_step?: string
  step_history?: StepHistEntry[]
  snapshots?: SnapshotEntry[]
  // 媒体广场等模块会塞自己的字段进来,做一个兜底接收。
  [k: string]: unknown
}

export interface PublishRecord {
  id: number
  tenant_id: number
  article_id: number
  platform_code: string
  account_id: number
  mode: 'manual' | 'auto'
  published_url: string
  platform_post_id: string
  status: 'pending' | 'running' | 'success' | 'failed' | 'unknown'
  execution_channel?: 'desktop' | 'online'
  attempt_id?: string
  executor_revision?: string
  device_id?: string
  current_agent?: string
  current_step?: string
  control_mode?: 'agent' | 'human_active' | 'resume_validating' | 'paused' | 'final_submitting'
  progress_percent?: number
  event_sequence?: number
  last_heartbeat_at?: string
  manual_intervention_at?: string
  final_submit_started_at?: string
  /** 服务端判定存在最终提交或平台回执证据，禁止重试和删除。 */
  final_submit_protected?: boolean
  review_status: 'auto_approved' | 'pending' | 'approved' | 'rejected'
  review_note?: string
  error_code: string
  error_message: string
  published_at?: string
  created_at: string
  updated_at?: string
  extra?: PublishRecordExtra | string

  // 后端附加视图字段
  article_title?: string
  platform_name?: string
  account_name?: string
}

export interface PageResp<T> {
  items: T[]
  total: number
}

export interface PublishDetailResp {
  record: PublishRecord
  snapshots?: SnapshotEntry[]
}

export const publishApi = {
  list(params: { article_id?: number; platform_code?: string; status?: string; page?: number; page_size?: number }) {
    return http.get<PageResp<PublishRecord>>('/api/v1/portal/publish-records', { params })
  },
  publishNow(article_id: number, account_id: number) {
    return http.post<PublishRecord>('/api/v1/portal/publish-records', { article_id, account_id })
  },
  detail(id: number) {
    return http.get<PublishDetailResp>(`/api/v1/portal/publish-records/${id}`)
  },
  snapshotURL(id: number, file: string) {
    // file 形如 "<recordID>/<unixNano>.png",取末尾 filename
    const filename = file.split('/').pop() || ''
    return `/api/v1/portal/publish-records/${id}/snapshots/${encodeURIComponent(filename)}`
  },
}
