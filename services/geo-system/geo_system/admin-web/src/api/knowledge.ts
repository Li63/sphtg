import http from './client'

export interface KnowledgeRebuildFailedItem {
  item_id: number
  title: string
  error: string
}

export interface KnowledgeRebuildJob {
  tenant_id: number
  status: 'running' | 'done' | 'failed'
  total: number
  rebuilt: number
  skipped: number
  processed: number
  failed: KnowledgeRebuildFailedItem[]
  error?: string
  started_at: string
  finished_at?: string
}

export const knowledgeApi = {
  // 仅清空向量库,不重新 embed。运维"先清后等用户在 portal 触发"的低破坏路径。
  reset(tenantId: number) {
    return http.post(`/api/v1/admin/knowledge/reset?tenant_id=${tenantId}`)
  },
  // 一步到位:清空 + 全量重新 embed,异步。立即返回 job snapshot,前端轮询 rebuildStatus。
  rebuild(tenantId: number) {
    return http.post<KnowledgeRebuildJob>(`/api/v1/admin/knowledge/rebuild?tenant_id=${tenantId}`)
  },
  rebuildStatus(tenantId: number) {
    return http.get<KnowledgeRebuildJob | { status: 'idle' }>(
      `/api/v1/admin/knowledge/rebuild/status?tenant_id=${tenantId}`,
    )
  },
}
