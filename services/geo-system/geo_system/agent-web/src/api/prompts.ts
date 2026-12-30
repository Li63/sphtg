import http from './client'

// 代理「提示词模板中心」(0160,对齐节点代理):
//   - 自建模板:tenant_id=0 + owner_agent_id=本代理,仅名下企业的模板中心可见/可拉取;正文可见可编辑。
//   - 平台模板:只读浏览元数据;可逐个「拉取」为本代理的上游副本——正文固定锁定,
//     名称/类型/行业/上下架可自管(与节点「从中心拉取」同语义)。

export interface PromptTemplate {
  id: number
  tenant_id: number
  owner_agent_id?: number
  name: string
  category?: string
  article_type?: string
  industry?: string
  content: string
  variables?: unknown
  description: string
  is_system: number
  // content_locked=1 表示正文受保护,接口不返回 content/variables,重新拉取仍保持锁定
  content_locked?: number
  // source_system_id>0:上游副本的来源平台模板 id(再次拉取=幂等刷新)
  source_system_id?: number
  enabled: number
  version: number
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

// 列表筛选"只看未分类"的哨兵值(与后端 prompt.UncategorizedKey 一致)。
export const UNCATEGORIZED = '__none__'

const BASE = '/api/v1/agent/prompts'

export const promptsApi = {
  list(params: { keyword?: string; category?: string; page?: number; page_size?: number }) {
    return http.get<PageResp<PromptTemplate>>(BASE, { params })
  },
  // 平台模板只读浏览(元数据,正文屏蔽)
  marketplace(params: { keyword?: string; category?: string; page?: number; page_size?: number }) {
    return http.get<PageResp<PromptTemplate>>(`${BASE}/marketplace`, { params })
  },
  create(payload: Partial<PromptTemplate>) {
    return http.post<PromptTemplate>(BASE, payload)
  },
  update(id: number, payload: Partial<PromptTemplate>) {
    return http.put(`${BASE}/${id}`, payload)
  },
  setEnabled(id: number, enabled: 0 | 1) {
    return http.patch(`${BASE}/${id}/enabled`, { enabled })
  },
  remove(id: number) {
    return http.delete(`${BASE}/${id}`)
  },
  // 拉取平台模板为本代理的锁定上游副本;幂等:已拉过则刷新服务端正文/版本,不会解锁正文。
  pull(id: number) {
    return http.post<{ ok: boolean; template: PromptTemplate; refreshed: boolean }>(`${BASE}/${id}/pull`)
  },
  aiGenerate(payload: {
    purpose: string
    reference?: string
    category?: string
    article_type?: string
    industry?: string
    save?: boolean
    name?: string
  }) {
    return http.post<{ content: string; template?: PromptTemplate; save_error?: string }>(
      `${BASE}/ai-generate`,
      payload,
      { timeout: 120_000 },
    )
  },
  // ── 分类字典(0170,中心代理作用域) ─────────────────────────────────────────
  listCategories() {
    return http.get<{ items: PromptCategory[] }>('/api/v1/agent/prompt-categories')
  },
  createCategory(name: string) {
    return http.post<{ ok: boolean; category: PromptCategory }>('/api/v1/agent/prompt-categories', { name })
  },
  renameCategory(id: number, name: string) {
    return http.put<{ ok: boolean; category: PromptCategory }>(`/api/v1/agent/prompt-categories/${id}`, { name })
  },
  removeCategory(id: number) {
    return http.delete(`/api/v1/agent/prompt-categories/${id}`)
  },
  // 平台模板库浏览页的分类筛选项(在用名称)。
  marketplaceCategories() {
    return http.get<{ items: string[] }>(`${BASE}/marketplace-categories`)
  },
}
