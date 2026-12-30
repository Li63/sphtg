import http from './client'

// 知识库分类。id=0 是「默认分类」虚拟桶(is_default=true),不可删除/改名,固定置顶。
// 与图库分类(ImageCategory)同构,差别只是计数字段叫 item_count(知识条目数)。
export interface KnowledgeCategory {
  id: number
  name: string
  description: string
  sort_order: number
  is_default: boolean
  item_count: number
}

// 增删改用 X-Silent:失败由组件 catch 统一弹,避免与全局拦截器双弹。list 不静默(由调用方静默兜底)。
export const knowledgeCategoriesApi = {
  list() {
    return http.get<{ items: KnowledgeCategory[] }>('/api/v1/portal/knowledge-categories')
  },
  create(payload: { name: string; description?: string; sort_order?: number }) {
    return http.post<KnowledgeCategory>('/api/v1/portal/knowledge-categories', payload, { headers: { 'X-Silent': 'true' } })
  },
  update(id: number, payload: { name?: string; description?: string; sort_order?: number }) {
    return http.put(`/api/v1/portal/knowledge-categories/${id}`, payload, { headers: { 'X-Silent': 'true' } })
  },
  remove(id: number) {
    return http.delete(`/api/v1/portal/knowledge-categories/${id}`, { headers: { 'X-Silent': 'true' } })
  },
}
