import http from './client'

// 企业站群发布控制面。企业仅能访问自身分配、已启用的子站，不接触实例连接信息或生成技术细节。
const BASE = '/api/v1/portal/station-group'

export type PublishStrategy = 'each' | 'random' | 'round_robin'
export type PublishTaskStatus =
  | 'pending'
  | 'running'
  | 'canceling'
  | 'succeeded'
  | 'partial_failed'
  | 'failed'
  | 'canceled'
export type PublishItemStatus = 'pending' | 'running' | 'retry' | 'succeeded' | 'failed' | 'canceled'
export type PublishStage = 'validate' | 'generate' | 'bill' | 'ingest' | 'finalize'

export interface Subsite {
  id: number
  account_id: number
  remote_subsite_id: number
  subsite_url: string
  region_name: string
  master_domain: string
  status: number
}

export interface SgAccountRef {
  account_id: number
  subsite_quota: number
}

export interface SgPublishPayload {
  account_id?: number
  subsite_ids: number[]
  strategy: PublishStrategy
  prompt_template_id: number
  keyword: string
  title: string
  word_count_range: string
}

export interface PublishTask {
  id: number
  seq_no: number
  tenant_id: number
  strategy: PublishStrategy
  prompt_template_id: number
  keyword: string
  title: string
  word_count_range: string
  created_by: number
  total_count: number
  success_count: number
  failed_count: number
  canceled_count: number
  status: PublishTaskStatus
  cancel_requested: boolean
  started_at?: string | null
  finished_at?: string | null
  created_at: string
  updated_at: string
}

export interface PublishTaskItem {
  id: number
  task_id: number
  tenant_id: number
  account_id: number
  local_subsite_id: number
  remote_subsite_id: number
  subsite_url: string
  region_name: string
  position: number
  status: PublishItemStatus
  stage: PublishStage
  generation_attempts: number
  publish_attempts: number
  next_retry_at?: string | null
  article_id?: number
  remote_page_id?: number
  remote_url_path?: string
  remote_page_url?: string
  render_status?: string
  error_code?: string
  error?: string
  started_at?: string | null
  finished_at?: string | null
  created_at: string
  updated_at: string
}

export interface PublishTaskListResp {
  items: PublishTask[]
  total: number
  page: number
  page_size: number
}

export interface PublishTaskDetailResp {
  task: PublishTask
  items: PublishTaskItem[]
  items_total: number
  page: number
  page_size: number
}

// 统计只包含 GEO 本地持久任务的真实聚合，不推断静态页面、抓取或搜索收录结果。
export interface StationGroupStats {
  total_tasks: number
  active_tasks: number
  succeeded_tasks: number
  failed_tasks: number
  pending_items: number
  running_items: number
  succeeded_items: number
  failed_items: number
}

export const stationGroupApi = {
  subsites() {
    return http.get<{ subsites: Subsite[]; accounts: SgAccountRef[] }>(`${BASE}/subsites`)
  },
  createTask(payload: SgPublishPayload, idempotencyKey: string) {
    return http.post<{ task: PublishTask; reused?: boolean }>(`${BASE}/tasks`, payload, {
      headers: { 'Idempotency-Key': idempotencyKey },
    })
  },
  tasks(params: { status?: PublishTaskStatus; page?: number; page_size?: number } = {}) {
    return http.get<PublishTaskListResp>(`${BASE}/tasks`, { params })
  },
  task(id: number, params: { page?: number; page_size?: number } = {}) {
    return http.get<PublishTaskDetailResp>(`${BASE}/tasks/${id}`, { params })
  },
  cancelTask(id: number) {
    return http.post<{ ok: boolean }>(`${BASE}/tasks/${id}/cancel`, {})
  },
  retryTask(id: number) {
    return http.post<{ ok: boolean }>(`${BASE}/tasks/${id}/retry`, {})
  },
  retryItem(taskID: number, itemID: number) {
    return http.post<{ ok: boolean }>(`${BASE}/tasks/${taskID}/items/${itemID}/retry`, {})
  },
  stats() {
    return http.get<{ task_stats: StationGroupStats }>(`${BASE}/stats`, { headers: { 'X-Silent': '1' } })
  },
}
