import http from './client'

export type CombineMode = 'cartesian' | 'paired' | 'random'

/** 拓词模式:ai(LLM 自然长尾词,读 ai_keywords 缓存)/ mechanical(combine_modes 确定性组合)/ manual(manual_keywords 手动清单)。 */
export type ExpandMode = 'ai' | 'mechanical' | 'manual'

/** 机械模式的一组组合:有序的维度 key 列表,如 ['region','core','industry']。多组取并集去重。 */
export type CombineModeGroup = Array<'region' | 'prefix' | 'core' | 'industry' | 'suffix'>


export interface Dimensions {
  core: string[] // 用户可见名称:产品/服务词
  industry: string[] // 用户可见名称:商家类型词;沿用旧 key 以兼容现有接口/数据
  region: string[]
  prefix: string[]
  suffix: string[]
}

/** 面向客户:大类(category)+ 细分行业列表(industries)。不参与笛卡尔,仅作生成/提问的人设语境。 */
export interface TargetCustomer {
  category: string
  industries: string[]
}

export interface KeywordGroup {
  id: number
  seq_no: number // 每租户展示序号(列表展示用,业务仍用 id)
  tenant_id: number
  name: string
  description: string
  dimensions?: Dimensions
  target_customer?: TargetCustomer
  primary_keywords?: string[]
  sub_keywords?: string[]
  combine_mode: CombineMode
  expand_mode?: ExpandMode
  combine_modes?: CombineModeGroup[]
  ai_keywords?: string[]
  ai_keyword_count?: number
  manual_keywords?: string[]
  created_at: string
  updated_at: string
}

export interface ExpandResult {
  group_id: number
  mode: string
  total: number
  words: string[]
  auto_cap?: number // AI 拓词自动上限(按矩阵词量推导)
}

export const keywordGroupsApi = {
  list() {
    return http.get<{ items: KeywordGroup[] }>('/api/v1/portal/keyword-groups')
  },
  get(id: number) {
    return http.get<KeywordGroup>(`/api/v1/portal/keyword-groups/${id}`)
  },
  create(payload: {
    name: string
    description?: string
    dimensions?: Dimensions
    target_customer?: TargetCustomer
    primary_keywords?: string[]
    sub_keywords?: string[]
    combine_mode?: CombineMode
    expand_mode?: ExpandMode
    combine_modes?: CombineModeGroup[]
    ai_keyword_count?: number
    manual_keywords?: string[]
  }) {
    return http.post<KeywordGroup>('/api/v1/portal/keyword-groups', payload)
  },
  update(id: number, payload: Partial<{
    name: string
    description: string
    dimensions: Dimensions
    target_customer: TargetCustomer
    primary_keywords: string[]
    sub_keywords: string[]
    combine_mode: CombineMode
    expand_mode: ExpandMode
    combine_modes: CombineModeGroup[]
    ai_keyword_count: number
    manual_keywords: string[]
  }>) {
    return http.put<KeywordGroup>(`/api/v1/portal/keyword-groups/${id}`, payload)
  },
  remove(id: number) {
    return http.delete(`/api/v1/portal/keyword-groups/${id}`)
  },
  bulkRemove(ids: number[]) {
    return http.post<{ ok: boolean; deleted: number }>('/api/v1/portal/keyword-groups/bulk-delete', { ids })
  },
  expand(id: number, max = 200) {
    return http.post<ExpandResult>(`/api/v1/portal/keyword-groups/${id}/expand`, { max })
  },
  /** AI 模式:【异步】触发一次后台 AI 拓词,立即返回 generating;真正生成在后台跑,用 expandStatus 轮询。
   *  count>0 覆盖并持久化本次目标条数。这样不占用长连接,杜绝生成超时。 */
  refreshExpand(id: number, count?: number) {
    return http.post<{ generating: boolean; started: boolean }>(
      `/api/v1/portal/keyword-groups/${id}/refresh-expand`, { count: count || 0 },
    )
  },
  /** 轮询后台 AI 拓词进度:generating=是否在生成;words=当前/完成后的词;error=失败原因;auto_cap=自动上限。 */
  expandStatus(id: number) {
    return http.get<{ generating: boolean; words: string[]; total: number; auto_cap: number; error: string }>(
      `/api/v1/portal/keyword-groups/${id}/expand-status`,
    )
  },
  aiGenerate(payload: { hint: string; save?: boolean; name?: string }) {
    return http.post<{
      group?: KeywordGroup
      dimensions?: Dimensions
      target_customer?: TargetCustomer
      raw?: string
      error?: string
      save_error?: string
      has_org?: boolean
      has_kb?: boolean
    }>('/api/v1/portal/keyword-groups/ai-generate', payload)
  },
}
