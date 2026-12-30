import http from './client'

export interface ArticleCategory {
  id: number
  tenant_id: number
  name: string
  description: string
  sort_order: number
  article_count: number
  created_at: string
  updated_at: string
}

export const articleCategoriesApi = {
  list() {
    return http.get<{ items: ArticleCategory[] }>('/api/v1/portal/article-categories')
  },
  create(payload: { name: string; description?: string; sort_order?: number }) {
    return http.post<ArticleCategory>('/api/v1/portal/article-categories', payload)
  },
  update(id: number, payload: Partial<ArticleCategory>) {
    return http.put(`/api/v1/portal/article-categories/${id}`, payload)
  },
  remove(id: number) {
    return http.delete(`/api/v1/portal/article-categories/${id}`)
  },
}
