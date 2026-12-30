// batchTasks.ts 批量文章生成任务 API。
//
// 配合后端:
//   POST /api/v1/portal/batch-tasks/bulk  关键词矩阵 + 提示词模板均可多选
//   GET  /api/v1/portal/batch-tasks       列表
//   GET  /api/v1/portal/batch-tasks/:id   详情
//   POST /api/v1/portal/batch-tasks/:id/cancel  取消
import http from './client'
import type { CustomSiteChannelConfig, MediaSquareConfig, SelfMediaChannelConfig } from './automationTemplates'
import type { PublishRecord } from './publishRecords'

// 批量自动发布完整配置(与后端 batchpublish.Config 对齐):
// 媒体广场字段平铺 + 可选自媒体通道 + 可选自定义站点通道(迁移0169)。
// 只开免费通道时媒体广场字段传 enabled:false 即可。
export interface BatchPublishConfig extends MediaSquareConfig {
  selfmedia?: SelfMediaChannelConfig
  selfmedia_execution_channel?: 'online' | 'desktop'
  custom_sites?: CustomSiteChannelConfig
}

// 批量自动发布明细:每篇文章的出箱状态 + 投到的各媒体广场订单。
export interface PublishDetailItem {
  article_id: number
  article_title: string
  status: 'pending' | 'placed' | 'skipped' | 'failed'
  error_message: string
  placed_at?: string
  placements: PublishRecord[]
}

export interface BatchInputIssue {
  code: 'missing_template_variables' | 'unsupported_browsing'
  template_id: number
  template_name: string
  missing_fields?: string[]
  message: string
}

export type BatchTaskStatus = 'pending' | 'running' | 'done' | 'failed' | 'canceled'

// 自动发布出箱汇总(仅开了 auto_publish 的批量任务返回)。
export interface PublishSummary {
  total: number
  pending: number
  placed: number
  skipped: number
  failed: number
  // 失败计数中实际已保存、可进入文章页检查的草稿数（含质量待确认与计费暂缓）。
  failed_article_count: number
}

export interface BatchTask {
  id: number
  seq_no: number // 每租户展示序号(列表展示用,业务仍用 id)
  tenant_id: number
  name: string
  // batch=批量任务;single=单篇后台生成(total=1)。
  kind?: 'batch' | 'single'
  keyword_group_id: number
  prompt_template_ids?: number[]
  provider_id: number
  model: string
  optimize_for_llm?: 0 | 1
  rewrite_prompt_version?: number
  total: number
  succeeded: number
  failed: number
  status: BatchTaskStatus
  // 是否开启了「生成完成后自动发布」(媒体广场)。
  auto_publish?: 0 | 1
  // 自动发布出箱汇总:已投/待发/跳过/失败。仅 auto_publish 批返回。
  publish_summary?: PublishSummary
  started_at?: string
  finished_at?: string
  created_by: number
  created_at: string
  updated_at: string
}

export interface BulkCreateReq {
  name: string
  keyword_group_ids: number[]
  // 新字段:本批文章总数。后端按 keyword_group_strategy 给每篇挑一组矩阵,再在词列表里取词。
  total_count: number
  // 关键词矩阵多选分发策略,与提示词分发策略对齐。
  keyword_group_strategy?: 'random' | 'round_robin' | 'first'
  prompt_template_ids: number[]
  prompt_strategy?: 'random' | 'round_robin' | 'first'
  model?: string
  use_rag?: boolean
  // 与单篇生成同语义,在 batch 维度统一应用:
  //   conversion_goal_id  全批次共用 CTA(>0 时注入 prompt)
  //   category_id         全批次落同一分类(0/undefined = 未分类)
  //   auto_cover          true 时,worker 生成成功后异步提交封面图任务
  //   auto_inline         true 时,LLM 在正文里输出 inline 占位符并异步生图替换
  conversion_goal_id?: number
  category_id?: number
  auto_cover?: boolean
  auto_inline?: boolean
  // 配图来源(封面 / 正文插图各自独立):'ai'(默认)=AI 生图;'gallery'=从图库分类随机选已有图片。
  cover_image_source?: 'ai' | 'gallery'
  cover_gallery_category_id?: number
  inline_image_source?: 'ai' | 'gallery'
  inline_gallery_category_id?: number
  // 与单篇生成同语义,全批统一应用:
  //   knowledge_item_ids   手动选择的知识库 item id(空/不传=自动检索全部,需 use_rag=true)
  //   include_contact_info 文章是否带联系方式(默认 false,抑制泄露)
  //   generate_summary     是否 AI 生成摘要(可选;默认 false=摘要留空,无机械兜底)
  //   word_count_range     生成字数范围(如 1500-2000;不传=后端默认 1500-2000)
  knowledge_item_ids?: number[]
  include_contact_info?: boolean
  generate_summary?: boolean
  // 对全批每篇文章执行平台托管的第二阶段全文重写；默认 false。
  optimize_for_llm?: boolean
  // 所选「敏感话术模板」id(可多选);后端入队前展开成禁用词表,全批统一生效(prompt 硬约束 + 出口删除)。
  sensitive_template_ids?: number[]
  word_count_range?: string
  // 入队前对每条 entry.title (关键词词条) 的两个独立开关,均默认 true
  // (后端按 *bool 区分未传 / 显式 false):
  //   add_time_label  时间标签:加「YYYY年M月」(确定性字符串拼接,不调用 LLM)
  //   optimize_title  二次优化:改写为更具传播力的完整标题(按 20 条/批调用 LLM)
  // 两者都关则入队的 title 是原始关键词词条。
  add_time_label?: boolean
  optimize_title?: boolean
  // 品牌词:标题是否带企业品牌词。独立可选开关,默认 false(标题不带品牌词);仅二次优化开启时生效。
  include_brand_in_title?: boolean
  // 是否对每个所选矩阵的「面向客户」做一次二次分析(每矩阵一次,组内文章复用),默认 false。
  analyze_target_customer?: boolean
  // 生成 + 配图完成后自动发布(每篇独立触发)。默认 false。
  auto_publish?: boolean
  // 发布配置:媒体广场字段平铺 + 可选自媒体通道;auto_publish=true 时至少配置一个渠道。
  publish_config?: BatchPublishConfig
}

export const batchTasksApi = {
  list(params?: { status?: BatchTaskStatus; keyword?: string; page?: number; page_size?: number }) {
    return http.get<{ items: BatchTask[]; total: number }>('/api/v1/portal/batch-tasks', { params })
  },
  get(id: number) {
    return http.get<BatchTask>(`/api/v1/portal/batch-tasks/${id}`)
  },
  bulkCreate(payload: BulkCreateReq) {
    // 后端入队前对每条 entry.title 做「带年月时间标签 + 二次优化」改写,
    // 1000 篇按 20 条/批 ≈ 50 次 LLM 调用。默认 30s 必然超时,这里给 5 分钟。
    // 5 分钟与 docs/deployment.md 推荐的 nginx proxy_read_timeout 300s 对齐;
    // 若部署侧把 proxy_read_timeout 调更长,本处可同步加大。
    return http.post<{ batch_task: BatchTask; enqueued: number }>(
      '/api/v1/portal/batch-tasks/bulk',
      payload,
      { timeout: 300_000 },
    )
  },
  cancel(id: number) {
    return http.post<{ ok: boolean }>(`/api/v1/portal/batch-tasks/${id}/cancel`)
  },
  // 自动发布明细:每篇文章投到哪些媒体及其状态。
  publishDetail(id: number) {
    return http.get<{ items: PublishDetailItem[] }>(`/api/v1/portal/batch-tasks/${id}/publish-detail`)
  },
}
