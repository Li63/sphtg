import http from './client'

export type ReviewStatus = 'pending' | 'approved' | 'rejected'

// 模板里的媒体广场配置。空 / enabled=false 表示不启用。
//
// 文章 approved 后,后端按 (model_id, resource_ids) 创建若干 publish_records 进入待审。
// 也支持 filter 自动挑选(用于"模板没显式列 id 但配了筛选条件"的兜底场景)。
export interface MediaSquareConfig {
  enabled: boolean
  /** 创建配置时选定的平台快照；旧配置缺失时后端回落默认平台。 */
  provider_id: number
  model_id: number
  resource_ids: number[]
  price_type?: number
  // 每次自动跑从所选媒体里怎么挑:all(全投,默认)/ random(随机N个)/ rotate(轮流N个)。
  // pick_count 即 N,上限=所选媒体数;N<=0 或 ≥所选数 等价全投。rotate 游标在后端模板上。
  strategy?: 'all' | 'random' | 'rotate'
  pick_count?: number
  filter?: {
    keyword?: string
    area?: string
    category?: string
    platform?: string
    industry?: string
    ai_include?: string
    price_min?: number
    price_max?: number
  }
}

// 模板/批量生成里的自媒体通道配置。空 / enabled=false 表示不启用。
//
// 文章 approved 后,后端按 account_ids 派发发布记录(免审核、免计费),实际浏览器发文
// 由自媒体对账循环执行,会先等该文章的封面/插图生成完成再发。
export interface SelfMediaChannelConfig {
  enabled: boolean
  account_ids: number[]
  /** 旧模板缺省仍走线上；桌面任务只由用户点击桌面端“开始发布”领取。 */
  execution_channel?: 'online' | 'desktop'
  // 自动/批量发布时是否勾选平台「内容由 AI 生成」声明(对齐手动发布弹窗的同名开关)。
  // 默认 false（不声明，行为不变）；后端 Dispatch 透传给各平台发文器。
  declare_ai_generated?: boolean
}

// 模板/批量生成里的自定义站点通道配置(迁移0169)。空 / enabled=false 表示不启用。
// 文章 approved 后,后端按 site_ids 派发发布记录(免审核、免计费),HTTP 直发由 customsite 对账循环执行。
export interface CustomSiteChannelConfig {
  enabled: boolean
  site_ids: number[]
}

export interface AutomationTemplate {
  id: number
  seq_no: number // 每租户展示序号(列表展示用,业务仍用 id)
  tenant_id: number
  name: string
  description: string
  // keyword_group_id 兼容字段:新建模板时由 keyword_group_ids[0] 自动回填。
  keyword_group_id: number
  // 关键词矩阵多选;每次跑按 keyword_group_strategy 挑一组
  keyword_group_ids?: number[]
  keyword_group_strategy?: 'random' | 'round_robin' | 'first'
  keyword_target_ids?: number[]
  prompt_template_ids?: number[]
  prompt_strategy?: 'random' | 'round_robin' | 'first'
  conversion_goal_ids?: number[]
  provider_id: number
  model_snapshot: string
  target_platforms?: string[]
  platform_strategy?: 'round_robin' | 'random'
  target_account_ids?: number[]
  // publish_mode 后端保留字段,前端已不再暴露,统一为 'auto'
  publish_mode: 'manual' | 'auto'
  schedule_cron: string
  // 是否在每次任务跑完后,异步触发 AI 配图(后台会做下载+智能压缩+本地化)。
  // 0=关闭(默认,避免老模板悄悄消耗生图额度);1=开启。
  auto_cover: 0 | 1
  // 是否在每次任务跑完后,让 LLM 在文章正文里自动插入 2-4 张配图占位符,
  // 后端会异步生图并把占位符替换成本地 URL。0=关闭(默认),1=开启。
  auto_inline_images: 0 | 1
  // 配图来源(封面/正文插图各自独立):'ai'=AI 生图;'gallery'=从指定图库分类智能/随机选已有图片。
  // 封面与正文插图均默认 'gallery'(R14;选 'ai' 时才走 AI 生图)。
  cover_image_source: 'ai' | 'gallery'
  cover_gallery_category_id: number
  inline_image_source: 'ai' | 'gallery'
  inline_gallery_category_id: number
  // 与单篇/批量生成对齐的生成选项(自动任务定时跑,持久化在模板上):
  //   knowledge_item_ids   手动选择的知识库 item id(空/不传=自动检索全部)
  //   include_contact_info 是否带联系方式;0=不带(默认,抑制泄露),1=带
  //   generate_summary     是否 AI 生成摘要;0=不生成(默认,摘要留空、无机械兜底),1=生成
  //   word_count_range     生成字数范围(如 1500-2000;空=系统默认 1500-2000)
  knowledge_item_ids?: number[]
  include_contact_info: 0 | 1
  generate_summary: 0 | 1
  // 所选「敏感话术模板」id(可多选);空/不传=不启用。执行器每次运行现展开词表,
  // 模板词条后续修改对本任务即时生效(prompt 硬约束 + 出口确定性删除双保险)。
  sensitive_template_ids?: number[]
  word_count_range: string
  // 生成前对所选矩阵的「面向客户」做二次分析(0=关默认,1=开)。与单篇/批量同名开关对齐。
  analyze_target_customer: 0 | 1
  // 标题处理三开关(与单篇/批量手动生成同口径):
  //   title_add_time_label 标题加「YYYY年M月」时间标签(1=开默认;迁移 0129)
  //   title_optimize       标题二次优化(LLM 把拓词改写为更具传播力的标题;1=开默认;迁移 0129)
  //   include_brand_in_title 标题带企业品牌词(0=不带默认,1=带;迁移 0121)
  title_add_time_label: 0 | 1
  title_optimize: 0 | 1
  include_brand_in_title: 0 | 1
  // 媒体广场渠道配置;不启用时为 null/undefined
  media_square?: MediaSquareConfig | null
  // 自媒体通道配置(发企业自有账号);不启用时为 null/undefined
  selfmedia?: SelfMediaChannelConfig | null
  // 自定义站点通道配置(发客户自有网站,迁移0169);不启用时为 null/undefined
  custom_sites?: CustomSiteChannelConfig | null
  review_status: ReviewStatus
  review_note: string
  reviewed_by: number
  reviewed_at?: string
  enabled: number
  last_run_at?: string
  // 运行可见性(迁移0178):last_attempt_at=最近一次认领执行(无论成败);
  // last_error=最近一次失败原因(成功后清空)——根治「失败几十次门户仍显示未运行」。
  last_attempt_at?: string
  last_success_at?: string
  last_error?: string
  created_at: string
  updated_at: string
}

// 一次自动任务执行记录(automation_runs)。
export interface AutomationRun {
  id: number
  template_id: number
  trigger_kind: 'cron' | 'manual'
  scheduled_slot: string
  status: 'running' | 'succeeded' | 'failed'
  stage: string
  article_id: number
  error_code: string
  error_message: string
  started_at?: string
  finished_at?: string
  created_at: string
}

// 模板产物一行:模板产出的一篇文章 + 该文的渠道发布汇总。
// 每次执行产出 1 篇文章,倒序产物列表即该模板的执行历史时间线。
export interface AutomationArtifact {
  id: number
  seq_no: number
  title: string
  status: string
  created_at: string
  publish_total: number // 渠道发布记录总数(含手动补发);total-success-failed 即进行中
  publish_success: number
  publish_failed: number
  publish_intents?: Array<{
    channel: string
    status: 'pending' | 'done' | 'skipped' | 'failed'
    last_error: string
  }>
}

export interface BulkSkipItem {
  id: number
  reason: string
}

export interface BulkSetEnabledResult {
  ok: boolean
  updated: number
  skipped: number
  skipped_items: BulkSkipItem[]
}

export interface BulkTriggerResult {
  ok: boolean
  triggered: number
  skipped: number
  run_ids: number[]
  skipped_items: BulkSkipItem[]
}

export const automationTemplatesApi = {
  list(params?: { page?: number; page_size?: number }) {
    return http.get<{ items: AutomationTemplate[]; total: number }>('/api/v1/portal/automation-templates', { params })
  },
  artifacts(id: number, params?: { page?: number; page_size?: number }) {
    return http.get<{ items: AutomationArtifact[]; total: number }>(`/api/v1/portal/automation-templates/${id}/artifacts`, { params })
  },
  runs(id: number, params?: { page?: number; page_size?: number }) {
    return http.get<{ items: AutomationRun[]; total: number }>(`/api/v1/portal/automation-templates/${id}/runs`, { params })
  },
  // 手动触发一次执行(与 cron 同一 Claim→Run 链;同分钟重复点击返回 409)。
  trigger(id: number) {
    return http.post<{ ok: boolean; run_id: number }>(`/api/v1/portal/automation-templates/${id}/run`, {})
  },
  bulkTrigger(ids: number[]) {
    return http.post<BulkTriggerResult>('/api/v1/portal/automation-templates/bulk-run', { ids })
  },
  save(payload: Partial<AutomationTemplate>) {
    if (payload.id) {
      return http.put<AutomationTemplate>(`/api/v1/portal/automation-templates/${payload.id}`, payload)
    }
    return http.post<AutomationTemplate>('/api/v1/portal/automation-templates', payload)
  },
  setEnabled(id: number, enabled: 0 | 1) {
    return http.patch(`/api/v1/portal/automation-templates/${id}/enabled`, { enabled })
  },
  bulkSetEnabled(ids: number[], enabled: 0 | 1) {
    return http.post<BulkSetEnabledResult>('/api/v1/portal/automation-templates/bulk-enabled', { ids, enabled })
  },
  remove(id: number) {
    return http.delete(`/api/v1/portal/automation-templates/${id}`)
  },
  bulkRemove(ids: number[]) {
    return http.post<{ ok: boolean; deleted: number }>('/api/v1/portal/automation-templates/bulk-delete', { ids })
  },
}
