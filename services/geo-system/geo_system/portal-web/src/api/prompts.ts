import http from './client'

export interface PromptTemplate {
  id: number
  origin?: 'platform' | 'agent' | 'enterprise'
  seq_no: number // 每租户展示序号(列表展示用,业务仍用 id;系统模板 tenant_id=0 为 0)
  tenant_id: number
  code: string
  name: string
  // 分类名明文(0170):空=未分类;副本从模板中心带来的分类名也原样展示,可建同名分类纳入管理。
  category?: string
  article_type?: string
  industry?: string
  word_count_range?: string
  // 自建模板返回正文;从模板中心拉取的锁定副本不返回正文,但仍可被服务端用于文章生成。
  content: string
  variables?: unknown
  description: string
  is_system: number
  // source_system_id >0 表示该模板是从模板中心拉取的副本(来源系统模板 id)。
  // content_locked=1 表示正文受保护,接口不返回 content/variables,重新拉取仍保持锁定。
  source_system_id?: number
  content_locked?: number
  enabled: number
  version: number
  created_by: number
  created_at: string
  updated_at: string
}

export function promptOriginLabel(prompt: PromptTemplate): string {
  return prompt.origin === 'platform' ? '系统提示词' : prompt.origin === 'agent' ? '代理模板' : '企业提示词'
}

export interface PageResp<T> {
  items: T[]
  total: number
}

// 分类字典+在用名称的合并项:id>0=字典行(可改名/删除);id=0=仅存在于模板上的携带名。
export interface PromptCategory {
  id: number
  name: string
  count: number
}

// 列表筛选"只看未分类"的哨兵值(与后端 prompt.UncategorizedKey 一致)。
export const UNCATEGORIZED = '__none__'

export const promptsApi = {
  list(params: { keyword?: string; category?: string; page?: number; page_size?: number }) {
    return http.get<PageResp<PromptTemplate>>('/api/v1/portal/prompts', { params })
  },
  get(id: number) {
    return http.get<PromptTemplate>(`/api/v1/portal/prompts/${id}`)
  },
  create(payload: Partial<PromptTemplate>) {
    return http.post<PromptTemplate>('/api/v1/portal/prompts', payload)
  },
  update(id: number, payload: Partial<PromptTemplate>) {
    return http.put(`/api/v1/portal/prompts/${id}`, payload)
  },
  setEnabled(id: number, enabled: 0 | 1) {
    return http.patch(`/api/v1/portal/prompts/${id}/enabled`, { enabled })
  },
  remove(id: number) {
    return http.delete(`/api/v1/portal/prompts/${id}`)
  },
  bulkRemove(ids: number[]) {
    return http.post<{ ok: boolean; deleted: number }>('/api/v1/portal/prompts/bulk-delete', { ids })
  },
  aiGenerate(payload: {
    purpose: string
    reference?: string
    category?: string
    article_type?: string
    industry?: string
    word_count_range?: string
    save?: boolean
    name?: string
  }) {
    return http.post<{
      content: string
      template?: PromptTemplate
      save_error?: string
      has_org?: boolean
      has_kb?: boolean
    }>('/api/v1/portal/prompts/ai-generate', payload)
  },
  // 模板中心:列出系统级共享模板(tenant_id=0 且 enabled=1)。
  listMarketplace(params: { keyword?: string; category?: string; page?: number; page_size?: number }) {
    return http.get<PageResp<PromptTemplate>>('/api/v1/portal/prompts/marketplace', { params })
  },
  // 模板中心:批量拉取选中的系统模板到当前企业自己的模板列表。
  copyFromMarketplace(ids: number[]) {
    return http.post<{
      ok: boolean
      copied: number
      failed?: { id: number; reason: string }[]
    }>('/api/v1/portal/prompts/copy-from-marketplace', { ids })
  },
  // ── 分类字典(0170,企业作用域) ─────────────────────────────────────────────
  listCategories() {
    return http.get<{ items: PromptCategory[] }>('/api/v1/portal/prompt-categories')
  },
  createCategory(name: string) {
    return http.post<{ ok: boolean; category: PromptCategory }>('/api/v1/portal/prompt-categories', { name })
  },
  renameCategory(id: number, name: string) {
    return http.put<{ ok: boolean; category: PromptCategory }>(`/api/v1/portal/prompt-categories/${id}`, { name })
  },
  removeCategory(id: number) {
    return http.delete(`/api/v1/portal/prompt-categories/${id}`)
  },
  // 模板中心浏览页的分类筛选项(跨作用域在用名称)。
  marketplaceCategories() {
    return http.get<{ items: string[] }>('/api/v1/portal/prompts/marketplace-categories')
  },
  sharedCategories() {
    return http.get<{ items: string[] }>('/api/v1/portal/prompts/shared-categories')
  },
}
