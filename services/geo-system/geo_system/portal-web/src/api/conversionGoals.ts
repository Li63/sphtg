import http from './client'

export interface ConversionGoal {
  id: number
  tenant_id: number
  name: string
  description: string
  // contact_result:文章末尾 CTA 必须落到的"可联系到企业的具体结果"
  // 例如:微信号 abc123 / 电话 13800001234 / 扫码关注 https://xx.com/qr.png
  // 后端强制非空;为空时文章生成会瞎编联系方式。
  contact_result: string
  sort_order: number
  created_at: string
  updated_at: string
}

export interface ConversionGoalCreatePayload {
  name: string
  description?: string
  contact_result: string
  sort_order?: number
}

export interface ConversionGoalUpdatePayload {
  name?: string
  description?: string
  contact_result?: string
  sort_order?: number
}

export const conversionGoalsApi = {
  list() {
    return http.get<{ items: ConversionGoal[] }>('/api/v1/portal/conversion-goals')
  },
  create(payload: ConversionGoalCreatePayload) {
    return http.post<ConversionGoal>('/api/v1/portal/conversion-goals', payload)
  },
  update(id: number, payload: ConversionGoalUpdatePayload) {
    return http.put<ConversionGoal>(`/api/v1/portal/conversion-goals/${id}`, payload)
  },
  remove(id: number) {
    return http.delete(`/api/v1/portal/conversion-goals/${id}`)
  },
  bulkRemove(ids: number[]) {
    return http.post<{ ok: boolean; deleted: number }>('/api/v1/portal/conversion-goals/bulk-delete', { ids })
  },
  generate(hint: string) {
    return http.post<{ text: string; has_org?: boolean }>('/api/v1/portal/conversion-goals/generate', { hint })
  },
}
