import http from './client'

export type ReviewStatus = 'pending' | 'approved' | 'rejected'

export interface AutomationTemplate {
  id: number
  tenant_id: number
  name: string
  description: string
  keyword_group_id: number
  keyword_group_ids?: number[]
  keyword_group_strategy?: string
  keyword_target_ids?: number[]
  prompt_template_ids?: number[]
  conversion_goal_ids?: number[]
  prompt_strategy?: string
  target_platforms?: string[]
  platform_strategy?: string
  target_account_ids?: number[]
  publish_mode: 'manual' | 'auto'
  schedule_cron: string
  // 生成选项(与单篇/批量生成对齐,持久化在模板上)
  auto_cover?: number
  auto_inline_images?: number
  cover_image_source?: 'ai' | 'gallery'
  inline_image_source?: 'ai' | 'gallery'
  knowledge_item_ids?: number[]
  sensitive_template_ids?: number[]
  word_count_range?: string
  include_contact_info?: number
  generate_summary?: number
  analyze_target_customer?: number
  // 标题三开关(审核快照展示)
  title_add_time_label?: number
  title_optimize?: number
  include_brand_in_title?: number
  // 媒体广场渠道配置;不启用时为 null/undefined。
  // 注:真实存储只有 model_id(1=网络媒体 2=自媒体…);media_kind 是老前端字段,portal 从不下发,
  // 审核端应据 model_id 判定媒体种类(见 formatMediaSquare),不能读恒 undefined 的 media_kind。
  media_square?: {
    enabled: boolean
    model_id?: number
    media_kind?: 'news' | 'wemedia'
    resource_ids: number[]
    publish_form?: number
    publish_type?: number
    account_rule?: number
  } | null
  // 自媒体通道配置(发企业自有账号,免审免费);不启用时为 null/undefined
  selfmedia?: {
    enabled: boolean
    account_ids: number[]
  } | null
  // 自定义站点通道配置(发客户自有网站,免审免费);不启用时为 null/undefined
  custom_sites?: {
    enabled: boolean
    site_ids: number[]
  } | null
  review_status: ReviewStatus
  review_note: string
  reviewed_by: number
  reviewed_at?: string
  enabled: number
  last_run_at?: string
  created_at: string
  updated_at: string
}

/** 企业归属代理信息(超管直客的企业不在 owners map 中) */
export interface OwnerInfo {
  agent_id: number
  agent_name: string
}

export const automationAdminApi = {
  list(params?: { review_status?: ReviewStatus; tenant_id?: number; owner?: string; page?: number; page_size?: number }) {
    return http.get<{
      items: AutomationTemplate[]
      total: number
      owners?: Record<number, OwnerInfo>
      // 企业 tenant_id → 企业展示名(display_name 优先);用于列表「企业名(ID)」展示
      tenant_names?: Record<number, string>
    }>('/api/v1/admin/automation-templates', { params })
  },
  review(id: number, decision: 'approved' | 'rejected', note: string) {
    return http.post(`/api/v1/admin/automation-templates/${id}/review`, { decision, note })
  },
  /** 批量审核:对仍 pending 的 ids 统一 approved/rejected,返回实际更新条数。 */
  batchReview(ids: number[], decision: 'approved' | 'rejected', note: string) {
    return http.post<{ ok: boolean; updated: number }>('/api/v1/admin/review/automation/batch', {
      ids,
      decision,
      note,
    })
  },
}
