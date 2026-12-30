import http from './client'

export interface KnowledgeItem {
  id: number
  seq_no: number // 每租户展示序号(列表展示用,业务仍用 id)
  tenant_id: number
  title: string
  content: string
  source: string
  source_type?: 'manual' | 'file' | 'web' | 'template' // 来源类型(需求5)
  category_id: number // 知识库分类;0=默认分类
  tags?: unknown
  chunk_count: number
  embedded_at?: string
  created_by: number
  created_at: string
  updated_at: string
}

export interface KnowledgeSearchHit {
  item_id: number
  chunk_index: number
  content: string
  similarity: number
  item_title?: string
}

export interface PageResp<T> {
  items: T[]
  total: number
}

export const knowledgeApi = {
  list(params: {
    keyword?: string
    page?: number
    page_size?: number
    category_id?: number
    sort_by?: 'title' | 'seq_no' | 'chunk_count' | 'created_at' | 'updated_at' | 'id'
    sort_order?: 'asc' | 'desc'
  }) {
    return http.get<PageResp<KnowledgeItem>>('/api/v1/portal/knowledge', { params })
  },
  get(id: number) {
    return http.get<KnowledgeItem>(`/api/v1/portal/knowledge/${id}`)
  },
  create(payload: { title: string; content: string; source?: string; tags?: string[]; category_id?: number }) {
    return http.post<KnowledgeItem>('/api/v1/portal/knowledge', payload)
  },
  update(
    id: number,
    payload: { title: string; content: string; source?: string; tags?: string[]; category_id?: number },
  ) {
    return http.put<KnowledgeItem>(`/api/v1/portal/knowledge/${id}`, payload)
  },
  remove(id: number) {
    return http.delete(`/api/v1/portal/knowledge/${id}`)
  },
  bulkRemove(ids: number[]) {
    return http.post<{ ok: boolean; deleted: number }>('/api/v1/portal/knowledge/bulk-delete', { ids })
  },
  // 批量把知识条目移动到目标分类(category_id=0=默认分类);只改归档分类,不重新向量化。
  // X-Silent:失败由组件 catch 统一弹,避免与全局拦截器双弹。
  moveCategory(ids: number[], categoryId: number) {
    return http.post<{ ok: boolean; moved: number }>(
      '/api/v1/portal/knowledge/move-category',
      { ids, category_id: categoryId },
      { headers: { 'X-Silent': 'true' } },
    )
  },
  search(q: string, k: number = 5) {
    return http.post<{ items: KnowledgeSearchHit[] }>('/api/v1/portal/knowledge/search', { q, k })
  },
  // 一键插入默认知识库模板(7 份白标模板,含 {{预留变量}} 占位符,插入后需逐条编辑填真)。
  // 幂等:已存在同名条目会被后端跳过。返回新建/跳过条数。
  seedDefaults() {
    return http.post<{ created: number; skipped: number; embed_failed: number }>(
      '/api/v1/portal/knowledge/seed-defaults',
    )
  },
  upload(form: FormData) {
    // 统一形状 {item, warning?}:成功只回 item,embed 失败额外带 warning。
    // X-Silent:多选上传失败提示由组件去抖汇总统一弹,避免全局拦截器逐文件再弹。
    return http.post<{ item: KnowledgeItem; warning?: string }>('/api/v1/portal/knowledge/upload', form, {
      headers: { 'Content-Type': 'multipart/form-data', 'X-Silent': 'true' },
    })
  },
  // 网页导入(需求5):抓取网址正文入库(source_type=web)。后端带 SSRF 防护;
  // SPA/公众号等动态页抓不到正文时返回友好错误。
  importUrl(payload: { url: string; title?: string; category_id?: number }) {
    return http.post<{ item: KnowledgeItem; warning?: string }>('/api/v1/portal/knowledge/import-url', payload)
  },
  // 一键重建本企业向量库:清空 chromem collection + 全量重新 embed。
  // 仅在 embedding provider/model 切换导致历史维度对不上(检索抛 dim_mismatch)时用。
  // 异步:立即返回 job snapshot,前端轮询 rebuildStatus 拿进度。
  rebuild() {
    return http.post<KnowledgeRebuildJob>('/api/v1/portal/knowledge/rebuild')
  },
  rebuildStatus() {
    // status === 'idle' 表示这台 server 上还没人触发过(可能刚重启)。
    return http.get<KnowledgeRebuildJob | { status: 'idle' }>('/api/v1/portal/knowledge/rebuild/status')
  },
}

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
