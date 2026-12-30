import http from './client'

export interface AdminArticleItem {
  id: number
  tenant_id: number
  tenant_name?: string
  batch_task_id: number
  category_id: number
  title: string
  summary: string
  cover_url: string
  status: string
  review_note: string
  created_at: string
  updated_at: string
}

export interface AdminArticleListParams {
  tenant_id?: number
  status?: string
  category_id?: number
  keyword?: string
  owner?: string // 审核范围:direct=直属/all=全部/数字=指定代理
  page?: number
  page_size?: number
}

/** 企业归属代理信息(超管直客的企业不在 owners map 中) */
export interface OwnerInfo {
  agent_id: number
  agent_name: string
}

/** 只读正文预览(后端渲染好的 content_html,前端用 sandbox iframe 隔离渲染) */
export interface ArticlePreview {
  article_id: number
  title: string
  content_html: string
  word_count: number
}

export const adminArticleApi = {
  list(params?: AdminArticleListParams) {
    return http.get<{ items: AdminArticleItem[]; total: number; owners?: Record<number, OwnerInfo> }>(
      '/api/v1/admin/articles',
      { params },
    )
  },
  get(id: number) {
    return http.get<AdminArticleItem & { content?: string; content_md?: string }>(`/api/v1/admin/articles/${id}`)
  },
  /** 只读预览将展示的正文(标题 + content_html + 字数);复用媒体广场审核同款只读渲染。 */
  preview(id: number) {
    return http.get<ArticlePreview>(`/api/v1/admin/articles/${id}/preview`)
  },
  del(id: number) {
    return http.delete(`/api/v1/admin/articles/${id}`)
  },
}
