import http from './client'

// 敏感话术模板(备语料):一套生成文章时禁止出现的词/短语(如医疗行业禁提"手术室 / X光")。
// 生成文章(单篇/批量/自动任务)时可多选启用:后端把词表注入 prompt 硬约束,并在成稿出口
// 做确定性删除兜底 —— 双保险,模板选了就不会让禁词溜进文章。
export interface SensitiveTemplate {
  id: number
  seq_no: number
  tenant_id: number
  name: string
  description: string
  phrases: string[]
  enabled: number // 1=启用 0=停用(生成表单不展示,存量引用跳过)
  created_at: string
  updated_at: string
}

export const sensitiveTemplatesApi = {
  list() {
    return http.get<{ items: SensitiveTemplate[] }>('/api/v1/portal/sensitive-templates')
  },
  create(payload: { name: string; description?: string; phrases: string[] }) {
    return http.post<SensitiveTemplate>('/api/v1/portal/sensitive-templates', payload)
  },
  update(
    id: number,
    payload: { name?: string; description?: string; phrases?: string[]; enabled?: 0 | 1 },
  ) {
    return http.put<SensitiveTemplate>(`/api/v1/portal/sensitive-templates/${id}`, payload)
  },
  remove(id: number) {
    return http.delete(`/api/v1/portal/sensitive-templates/${id}`)
  },
}
