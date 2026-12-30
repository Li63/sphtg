import http from './client'

export interface PromptTemplate {
  id: number
  tenant_id: number
  code: string
  name: string
  // 分类名明文(0170):空=未分类;联邦下发/拉副本时名称随行携带。
  category?: string
  article_type?: string
  industry?: string
  // 字数已迁到「生成文章时」配置,模板不再承载字数;此处不再声明 word_count_range(admin 端彻底移除)。
  content: string
  variables?: unknown
  description: string
  is_system: number
  enabled: number
  // source_system_id >0 表示该模板是从模板中心拉取的副本(来源系统模板 id)。
  // content_locked=1 表示正文受保护,接口不返回 content/variables,重新拉取仍保持锁定。
  source_system_id?: number
  content_locked?: number
  version: number
  created_by: number
  created_at: string
  updated_at: string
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

export interface ArticleRewritePrompt {
  enabled: boolean
  content: string
  version: number
  updated_at: string
}

export interface ArticleConversionPrompt {
  key: string
  name: string
  content_type: string
  style: string
  word_count: string
  is_builtin: boolean
  enabled: boolean
  content: string
  version: number
  updated_at: string
}

export type CustomArticleConversionPayload = Pick<ArticleConversionPrompt,
  'name' | 'content_type' | 'style' | 'word_count' | 'content' | 'enabled'>

// 列表筛选"只看未分类"的哨兵值(与后端 prompt.UncategorizedKey 一致)。
export const UNCATEGORIZED = '__none__'

export const promptsApi = {
  getArticleRewritePrompt() {
    return http.get<ArticleRewritePrompt>('/api/v1/admin/article-rewrite-prompt')
  },
  saveArticleRewritePrompt(payload: { enabled: boolean; content: string }) {
    return http.put<ArticleRewritePrompt>('/api/v1/admin/article-rewrite-prompt', payload)
  },
  listArticleConversionPrompts() {
    return http.get<{ items: ArticleConversionPrompt[] }>('/api/v1/admin/article-conversion-prompts')
  },
  createArticleConversionPrompt(payload: CustomArticleConversionPayload) {
    return http.post<ArticleConversionPrompt>('/api/v1/admin/article-conversion-prompts', payload)
  },
  updateCustomArticleConversionPrompt(key: string, payload: CustomArticleConversionPayload) {
    return http.put<ArticleConversionPrompt>(
      `/api/v1/admin/article-conversion-prompts/${encodeURIComponent(key)}/details`, payload,
    )
  },
  deleteCustomArticleConversionPrompt(key: string) {
    return http.delete(`/api/v1/admin/article-conversion-prompts/${encodeURIComponent(key)}`)
  },
  saveArticleConversionPrompt(key: string, payload: { enabled: boolean; content: string }) {
    return http.put<ArticleConversionPrompt>(
      `/api/v1/admin/article-conversion-prompts/${encodeURIComponent(key)}`,
      payload,
    )
  },
  list(params: { keyword?: string; category?: string; page?: number; page_size?: number; tenant_id?: number }) {
    return http.get<PageResp<PromptTemplate>>('/api/v1/admin/prompts', { params })
  },
  get(id: number) {
    return http.get<PromptTemplate>(`/api/v1/admin/prompts/${id}`)
  },
  create(payload: Partial<PromptTemplate>) {
    return http.post<PromptTemplate>('/api/v1/admin/prompts', payload)
  },
  update(id: number, payload: Partial<PromptTemplate>) {
    return http.put(`/api/v1/admin/prompts/${id}`, payload)
  },
  setEnabled(id: number, enabled: 0 | 1) {
    return http.patch(`/api/v1/admin/prompts/${id}/enabled`, { enabled })
  },
  remove(id: number) {
    return http.delete(`/api/v1/admin/prompts/${id}`)
  },
  aiGenerate(payload: {
    purpose: string
    reference?: string
    category?: string
    article_type?: string
    industry?: string
    save?: boolean
    name?: string
    code?: string
  }) {
    return http.post<{ content: string; template?: PromptTemplate; save_error?: string }>(
      '/api/v1/admin/prompts/ai-generate', payload,
    )
  },
  // 仅独立节点可用:节点超管(代理)从中心「模板中心」拉取系统模板到本地(幂等刷新);
  // 上游副本正文固定锁定;重拉仅刷新服务端正文和版本,不会解除视图保护。
  pullFromCentral() {
    return http.post<{ ok: boolean; pulled: number }>('/api/v1/admin/prompts/pull-from-central')
  },
  // ── 分类字典(0170,平台作用域;节点上即节点代理本地库) ──────────────────────
  listCategories() {
    return http.get<{ items: PromptCategory[] }>('/api/v1/admin/prompt-categories')
  },
  createCategory(name: string) {
    return http.post<{ ok: boolean; category: PromptCategory }>('/api/v1/admin/prompt-categories', { name })
  },
  renameCategory(id: number, name: string) {
    return http.put<{ ok: boolean; category: PromptCategory }>(`/api/v1/admin/prompt-categories/${id}`, { name })
  },
  removeCategory(id: number) {
    return http.delete(`/api/v1/admin/prompt-categories/${id}`)
  },
}
