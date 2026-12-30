import http from './client'

// 图库:仅图片素材。底层 API 走 /portal/gallery。
export interface GalleryItem {
  id: number
  tenant_id: number
  kind: 'image'
  name: string
  url: string
  thumb_url: string
  mime: string
  size_bytes: number
  source: 'upload' | 'ai_generated' | 'import'
  category_id: number
  prompt?: string
  tags?: unknown
  // 图片标注(多模态模型自动生成,可人工二次修改/重标注),用于按标注智能选图(0117)。
  description?: string
  annotation_status?: 'none' | 'pending' | 'done' | 'failed'
  created_at: string
  updated_at: string
}

// 图库分类。id=0 是「默认分类」虚拟桶(is_default=true),不可删除/改名,固定置顶。
export interface ImageCategory {
  id: number
  name: string
  description: string
  sort_order: number
  is_default: boolean
  image_count: number
}

// AI 生图任务(异步)。
//
// 设计:后端是"立即落库 + 后台 worker"模型,前端 POST 拿到 job_id 后,
// 2s 间隔 GET /ai-image-jobs/:id 轮询直到 status 进终态。离开页面再回来,
// 用 findRunningJob(scene, related_id) 拉回正在跑的任务继续轮询。
export type ImageJobScene = 'gallery' | 'article_cover'
export type ImageJobStatus = 'pending' | 'running' | 'finalizing' | 'succeeded' | 'failed' | 'cancelled'

export interface ImageJob {
  id: number
  tenant_id: number
  user_id: number
  scene: ImageJobScene
  related_id: number
  prompt_raw: string
  prompt_enhanced: string
  refs?: string[]
  size: string
  quality: string
  auto_save: 0 | 1
  status: ImageJobStatus
  progress: number
  result_url: string
  media_id: number
  duomi_task_id: string
  error_message: string
  started_at?: string
  completed_at?: string
  created_at: string
  updated_at: string
}

export interface ImageJobSubmitPayload {
  prompt: string
  scene?: ImageJobScene
  related_id?: number
  keywords?: string[]
  refs?: string[]
  size?: string
  quality?: string
  auto_save?: boolean
  // gallery 场景生图入库时落到的图库分类(0=默认分类)。
  save_category_id?: number
}

// 终态判断:用 isJobTerminal 替代到处写 ['succeeded','failed','cancelled'].includes。
export function isJobTerminal(status: ImageJobStatus): boolean {
  return status === 'succeeded' || status === 'failed' || status === 'cancelled'
}

export const galleryApi = {
  list(params?: { source?: string; keyword?: string; category_id?: number; page?: number; page_size?: number }) {
    return http.get<{ items: GalleryItem[]; total: number }>('/api/v1/portal/gallery', { params })
  },
  upload(form: FormData) {
    // X-Silent:多选上传时失败提示由组件去抖汇总统一弹,避免全局拦截器逐文件再弹一次。
    return http.post<GalleryItem>('/api/v1/portal/gallery/upload', form, {
      headers: { 'Content-Type': 'multipart/form-data', 'X-Silent': 'true' },
    })
  },
  registerURL(payload: { url: string; name?: string; category_id?: number }) {
    return http.post<GalleryItem>('/api/v1/portal/gallery/register-url', payload)
  },
  rename(id: number, name: string) {
    return http.patch(`/api/v1/portal/gallery/${id}/name`, { name })
  },
  // 多模态模型自动标注一张图片(可重复触发=重新标注)。需平台配置了多模态模型。
  annotate(id: number) {
    return http.post<{ description: string; tags: string[] }>(`/api/v1/portal/gallery/${id}/annotate`)
  },
  // 人工保存/二次修改标注。
  setAnnotation(id: number, description: string, tags?: string[]) {
    return http.put<{ ok: boolean }>(`/api/v1/portal/gallery/${id}/annotation`, { description, tags })
  },
  // 开关「上传后自动标注」(企业自助;默认开)。
  setAutoAnnotate(enabled: 0 | 1) {
    return http.put<{ ok: boolean; enabled: number }>('/api/v1/portal/gallery/auto-annotate', { enabled })
  },
  // 重建智能选图向量(R8)。categoryId 不传=全部分类。未标注图片会标注并按 image 动作计费;已标注图仅免费重建向量。
  rebuildEmbeddings(categoryId?: number) {
    return http.post<{
      started: boolean
      total: number
      to_annotate: number // 需新标注(会计费)的张数
      to_embed: number // 已标注、仅免费重建向量的张数
      est_credits: number
      message?: string
    }>('/api/v1/portal/gallery/rebuild-embeddings', categoryId === undefined ? {} : { category_id: categoryId })
  },
  remove(id: number) {
    return http.delete(`/api/v1/portal/gallery/${id}`)
  },
  bulkRemove(ids: number[]) {
    return http.post<{ ok: boolean; deleted: number }>('/api/v1/portal/gallery/bulk-delete', { ids })
  },
  // 批量把图片移动到目标分类(category_id=0 即移回默认分类)。
  // X-Silent:失败由组件 catch 统一弹,避免与全局拦截器双弹。下同。
  moveCategory(ids: number[], categoryId: number) {
    return http.post<{ ok: boolean; moved: number }>(
      '/api/v1/portal/gallery/move-category',
      { ids, category_id: categoryId },
      { headers: { 'X-Silent': 'true' } },
    )
  },

  // ── 图库分类 ───────────────────────────────────────────────────────────────
  listCategories() {
    return http.get<{ items: ImageCategory[] }>('/api/v1/portal/image-categories')
  },
  createCategory(payload: { name: string; description?: string; sort_order?: number }) {
    return http.post<ImageCategory>('/api/v1/portal/image-categories', payload, { headers: { 'X-Silent': 'true' } })
  },
  updateCategory(id: number, payload: { name?: string; description?: string; sort_order?: number }) {
    return http.put(`/api/v1/portal/image-categories/${id}`, payload, { headers: { 'X-Silent': 'true' } })
  },
  removeCategory(id: number) {
    return http.delete(`/api/v1/portal/image-categories/${id}`, { headers: { 'X-Silent': 'true' } })
  },

  // ── AI 生图任务 ──────────────────────────────────────────────────────────

  // submitImageJob 提交一个生图任务,后端立即返回任务记录(status='pending')。
  submitImageJob(payload: ImageJobSubmitPayload) {
    return http.post<ImageJob>('/api/v1/portal/gallery/ai-image-jobs', payload)
  },

  // getImageJob 拉取任务详情。轮询失败时不弹默认 toast,由调用方按上下文决定怎么提示。
  getImageJob(id: number) {
    return http.get<ImageJob>(`/api/v1/portal/gallery/ai-image-jobs/${id}`, {
      headers: { 'X-Silent': 'true' },
    })
  },

  // findRunningJob 用于"回到页面恢复":按 scene+related_id 找最近一条非终态任务。
  // 后端按 created_at desc 排序,前端取 items[0] 找第一条 pending/running 即可。
  findRunningJob(scene: ImageJobScene, relatedId?: number) {
    return http.get<{ items: ImageJob[]; total: number }>(
      '/api/v1/portal/gallery/ai-image-jobs',
      {
        params: {
          scene,
          related_id: relatedId,
          status: 'running',
          page_size: 1,
        },
        headers: { 'X-Silent': 'true' },
      },
    )
  },
}
