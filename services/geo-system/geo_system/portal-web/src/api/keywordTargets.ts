import http from './client'

export interface KeywordTarget {
  id: number
  seq_no: number // 每租户展示序号(列表展示用,业务仍用 id)
  tenant_id: number
  name: string
  kind: 'main' | 'sub'
  target_count: number
  published_count: number
  tags?: unknown
  created_at: string
  updated_at: string
}

export const keywordTargetsApi = {
  list(params?: { kind?: string; keyword?: string; page?: number; page_size?: number }) {
    return http.get<{ items: KeywordTarget[]; total: number }>('/api/v1/portal/keyword-targets', { params })
  },
  create(payload: { name: string; kind?: string; target_count?: number }) {
    return http.post<KeywordTarget>('/api/v1/portal/keyword-targets', payload)
  },
  batchCreate(payload: { names: string[]; kind?: string; target_count?: number }) {
    return http.post<{ created: number; skipped: number; errors: string[] }>(
      '/api/v1/portal/keyword-targets/batch', payload,
    )
  },
  update(id: number, payload: { name?: string; kind?: string; target_count?: number }) {
    return http.put<KeywordTarget>(`/api/v1/portal/keyword-targets/${id}`, payload)
  },
  remove(id: number) {
    return http.delete(`/api/v1/portal/keyword-targets/${id}`)
  },
  bulkRemove(ids: number[]) {
    return http.post<{ ok: boolean; deleted: number }>('/api/v1/portal/keyword-targets/bulk-delete', { ids })
  },
  generate(payload: { hint?: string; kind?: string; count?: number }) {
    return http.post<{ text: string }>('/api/v1/portal/keyword-targets/generate', payload)
  },
}
