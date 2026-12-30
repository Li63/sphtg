import http from './client'

// 代理端「旗下客户全部文章」只读视图。后端按 parent_agent_id 收口,只返回本代理名下企业的文章。
export interface AgentArticleItem {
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

export interface AgentArticleListParams {
  status?: string
  category_id?: number
  keyword?: string
  page?: number
  page_size?: number
}

/** 只读正文预览(后端渲染好的 content_html,前端用 sandbox iframe 隔离渲染) */
export interface ArticlePreview {
  article_id: number
  title: string
  content_html: string
  word_count: number
}

export const agentArticleApi = {
  list(params?: AgentArticleListParams) {
    return http.get<{ items: AgentArticleItem[]; total: number }>('/api/v1/agent/articles', { params })
  },
  /** 越权校验后只读渲染正文(标题 + content_html + 字数)。 */
  preview(id: number) {
    return http.get<ArticlePreview>(`/api/v1/agent/articles/${id}/preview`)
  },
}
