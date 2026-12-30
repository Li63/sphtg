import http from './client'
import { parseQueuedGenerateResponse, type GenerateStreamResult } from './generateQueueResponse'

export type ArticleStatus = 'draft' | 'reviewing' | 'approved' | 'rejected' | 'published'
export type ArticleGenerationStatus = '' | 'succeeded' | 'needs_review' | 'billing_hold'
export type ShortVideoScriptStatus = 'none' | 'generating' | 'ready' | 'failed'
export type ConversionContentType = string

export interface ArticleConversionTemplate {
  key: string
  name: string
  content_type: ConversionContentType
  style: string
  word_count: string
}

export interface Article {
  id: number
  seq_no: number // 每租户展示序号(列表展示用,业务仍用 id)
  tenant_id: number
  batch_task_id: number
  title: string
  content: string
  content_md: string
  summary: string
  cover_url: string
  keywords?: unknown
  category_id: number // 用户自定义文章分类;0=未分类
  status: ArticleStatus
  reviewed_by: number
  reviewed_at?: string
  review_note: string
  ai_generated: boolean
  generation_status: ArticleGenerationStatus
  can_confirm_generation: boolean
  visible_word_count: number
  short_video_script_status: ShortVideoScriptStatus
  conversion_template_key?: string
  conversion_content_type?: ConversionContentType
  generated_at?: string
  created_by: number
  created_at: string
  updated_at: string
}

export interface ArticleShortVideoScript {
  id: number
  article_id: number
  status: 'ready'
  template_key: string
  template_name: string
  content_type: ConversionContentType
  title: string
  tags: string[]
  description: string
  body: string
  generated_at?: string
  created_at: string
  updated_at: string
}

export interface ArticleShortVideoScriptUpdate {
  title: string
  tags: string[]
  description: string
  body: string
}

export interface PageResp<T> {
  items: T[]
  total: number
}

export interface ArticleShareResult {
  article_id: number
  title: string
  share_path: string
  expires_at: string
  available: boolean
}

// ── 配图状态(发布门禁 / 可见标签共用) ───────────────────────────────────
// generating=仍在生成(pending>0,任何发布都不允许);failed=正文已完成且配图终态失败
// (pending==0，可发布或补图);ready=全部就绪;none=本文没有任何配图任务(可正常发)。
export type ImageState = 'ready' | 'generating' | 'failed' | 'none'

export interface ImageStatusEntry {
  /** 兼容字段:等于「无在生成任务」(pending==0) */
  ready: boolean
  /** 还在生成的封面/插图任务数 */
  pending: number
  /** 已失败的配图任务数 */
  failed: number
  /** 配图任务总数 */
  total: number
  state: ImageState
}

// 配图状态 → 标签文案 / 颜色(文章列表、详情、发布弹窗共用,口径一致)。
// ready / none 视觉上克制(就绪绿色、无配图灰),generating 蓝色处理中,failed 橙色警告。
export const IMAGE_STATE_LABELS: Record<ImageState, string> = {
  generating: '配图生成中',
  failed: '正文生成完成，配图失败，可正常发布或补图',
  ready: '配图就绪',
  none: '无配图',
}
export const IMAGE_STATE_COLORS: Record<ImageState, string> = {
  generating: 'processing',
  failed: 'orange',
  ready: 'green',
  none: 'default',
}

export interface ManualCreateReq {
  title: string
  content_md: string
  content?: string
  summary?: string
  cover_url?: string
  keywords?: string[]
  category_id?: number
}

export const articlesApi = {
	getGenerationCapabilities() {
		return http.get<{ llm_rewrite_available: boolean }>('/api/v1/portal/articles/generation-capabilities')
	},
  list(params: {
    status?: string
    generation_status?: ArticleGenerationStatus
    keyword?: string
    category_id?: number
    batch_task_id?: number
    page?: number
    page_size?: number
  }) {
    return http.get<PageResp<Article>>('/api/v1/portal/articles', { params })
  },
  // 手动创建文章(不走 AI 生成 pipeline,token 字段会留空)
  create(payload: ManualCreateReq) {
    return http.post<Article>('/api/v1/portal/articles', payload)
  },
  get(id: number) {
    return http.get<Article>(`/api/v1/portal/articles/${id}`)
  },
  listConversionTemplates() {
    return http.get<{ items: ArticleConversionTemplate[] }>('/api/v1/portal/article-conversion-templates')
  },
  generateShortVideoScript(id: number, templateKey: string) {
    return http.post<ArticleShortVideoScript>(
      `/api/v1/portal/articles/${id}/short-video-script/generate`,
      { template_key: templateKey },
      { timeout: 180_000, headers: { 'X-Silent': '1' } },
    )
  },
  getShortVideoScript(id: number) {
    return http.get<ArticleShortVideoScript>(`/api/v1/portal/articles/${id}/short-video-script`)
  },
  updateShortVideoScript(id: number, payload: ArticleShortVideoScriptUpdate) {
    return http.put<ArticleShortVideoScript>(`/api/v1/portal/articles/${id}/short-video-script`, payload)
  },
  // 批量查询多篇文章的「配图」状态(R13 发布门禁):
  //   pending=还在生成的封面/插图任务数,failed=已失败张数,total=配图任务总数;
  //   state 语义:generating=仍在生成(任何发布都不允许)/ failed=配图终态失败(正文仍成功且可发布)/
  //               ready=全部就绪 / none=本文无配图任务(可正常发);
  //   ready 字段保持向后兼容 = pending==0(无在生成任务)。
  imageStatus(ids: number[]) {
    return http.get<{ statuses: Record<string, ImageStatusEntry> }>(
      '/api/v1/portal/articles/image-status',
      { params: { ids: ids.join(',') } },
    )
  },
  // category_id 可选:传值(含 0=移出分类)才调整分类;不传则保持原分类不变(后端用指针区分)。
  update(id: number, payload: { title: string; content_md: string; content?: string; summary?: string; category_id?: number }) {
    return http.put(`/api/v1/portal/articles/${id}`, payload)
  },
  setCover(id: number, coverUrl: string) {
    return http.post(`/api/v1/portal/articles/${id}/cover`, { cover_url: coverUrl })
  },
  // 仅更新摘要(就地编辑用):不回传正文,避免覆盖后台插图替换的最新 content_md
  setSummary(id: number, summary: string) {
    return http.post(`/api/v1/portal/articles/${id}/summary`, { summary })
  },
  remove(id: number) {
    return http.delete(`/api/v1/portal/articles/${id}`)
  },
  bulkRemove(ids: number[]) {
    return http.post<{ ok: boolean; deleted: number }>('/api/v1/portal/articles/bulk-delete', { ids })
  },
  // 批量把文章移动到某分类(category_id=0=移出分类/未分类)。返回实际移动条数 moved。
  setCategoryBulk(ids: number[], categoryId: number) {
    return http.post<{ ok: boolean; moved: number }>('/api/v1/portal/articles/set-category', { ids, category_id: categoryId })
  },
  share(ids: number[]) {
    return http.post<{ items: ArticleShareResult[] }>('/api/v1/portal/articles/shares', { article_ids: ids })
  },
  listShares(ids: number[]) {
    return http.get<{ items: ArticleShareResult[] }>('/api/v1/portal/articles/shares', {
      params: { article_ids: ids.join(',') },
    })
  },
  submit(id: number) {
    return http.post(`/api/v1/portal/articles/${id}/submit`)
  },
  approve(id: number, note?: string) {
    return http.post(`/api/v1/portal/articles/${id}/approve`, { note })
  },
  reject(id: number, note: string) {
    return http.post(`/api/v1/portal/articles/${id}/reject`, { note })
  },
  revert(id: number) {
    return http.post(`/api/v1/portal/articles/${id}/revert`)
  },
  confirmGeneration(id: number) {
    return http.post<{
      ok: boolean
      article_id: number
      article_status: 'approved'
      generation_status: 'succeeded'
      batch_task_id: number
      batch_succeeded: number
      batch_failed: number
      batch_status: string
    }>(`/api/v1/portal/articles/${id}/confirm-generation`)
  },
  // 给已生成的文章一键智能配图:后端按段落均匀插入 N 张占位符,
  // 并复用 generation 的 imagejob 异步链路逐张生图替换。
  // 返回 jobs_submitted = 实际提交的占位符数量。
  autoInlineImages(id: number, count?: number) {
    return http.post<{
      ok: boolean
      /** 本次提交的任务总数(含复用未完成占位符) */
      jobs_submitted: number
      /** 这次新增的占位符数量(0 表示全是复用) */
      new_added: number
      /** 复用的历史未完成占位符数量 */
      reused: number
    }>(`/api/v1/portal/articles/${id}/auto-inline-images`, { count })
  },
  // 让 AI 基于关键词矩阵 + 提示词模板(+ 可选 RAG)产出 5 条工作标题候选。
  // 后端不返回模型/token 等内部信息,仅返回 titles。
  // 两个独立开关均默认 true:
  //   add_time_label  时间标签:候选加入「YYYY年M月」时间标签
  //   optimize_title  二次优化:对候选再做一次润色,使其更具传播力
  //   关闭后拿到的是第一轮原始候选(不带年月 / 未做二次润色)。
  // include_brand_in_title  品牌词:标题是否带企业品牌词,独立可选开关,默认 false(标题不带品牌词)。
  aiGenerateTitle(payload: {
    // 关键词矩阵与一次性自定义关键词二选一。自定义模式只传单元素 keywords。
    keyword_group_id?: number
    keywords?: string[]
    prompt_template_id: number
    use_rag?: boolean
    top_k?: number
    add_time_label?: boolean
    optimize_title?: boolean
    include_brand_in_title?: boolean
    // 标题也用面向客户:开了则站在所选矩阵的细分行业客户视角拟标题
    analyze_target_customer?: boolean
    // 标题聚焦词选取:'random'(随机,默认)/ 'rotate'(轮询)。标题与文章围绕同一个长尾词。
    keyword_pick?: 'random' | 'rotate'
  }) {
    // 后端最多 2 次同步 LLM 调用(候选 + 二次优化),单次 ChatCompletion 上限 60s,
    // 加 RAG/网络抖动总耗时可能逼近 2 分钟。默认 30s 必然超时,这里给 180s 兜底。
    return http.post<{ titles: string[]; focus_keyword?: string; add_time_label?: boolean; optimize_title?: boolean; include_brand_in_title?: boolean; parse_error?: string }>(
      '/api/v1/portal/articles/ai-generate-title',
      payload,
      { timeout: 180_000 },
    )
  },
}

// SSE 事件类型(与 server/internal/app/handlers/article.go 输出对齐)。
export type SseEvent =
  | { type: 'start'; rag_used: boolean; rewrite_enabled?: boolean }
  | { type: 'stage'; stage: 'draft' | 'rewrite'; reset: boolean }
  | { type: 'delta'; text: string; stage?: 'draft' | 'rewrite' }
  | { type: 'finish'; reason: string; stage?: 'draft' | 'rewrite' }
  | {
      type: 'done'
      article_id: number
      title?: string
      content?: string
      visible_word_count: number
      target_min: number
      target_max: number
      within_range: boolean
      complete: boolean
      status: ArticleStatus
      warning?: string
      markdown_char_count: number
      billing_units: number
      rewrite_status?: 'succeeded' | 'failed' | 'not_started'
      rewrite_prompt_version?: number
      quality_warnings?: string[]
    }
  | { type: 'error'; message: string }

export interface GenerateReq {
  // 可选工作标题；最终标题由正文完成后在同一次生成调用末尾反推。
  title?: string
  add_time_label?: boolean
  optimize_title?: boolean
  include_brand_in_title?: boolean
  keywords?: string[]
  keyword_group_id?: number  // 新:文章生成时关键词来源
  // 单篇聚焦词的选取方式:'random'(随机,默认)/ 'rotate'(轮询)。未显式传 keywords 且选了矩阵时,后端据此挑一个长尾词。
  keyword_pick?: 'random' | 'rotate'
  prompt_template_id?: number
  prompt_code?: string
  variables?: Record<string, string>
  model?: string
  use_rag?: boolean
  top_k?: number
  // 手动选择的知识库 item id;空/不传=自动检索全部(需 use_rag=true)。对应「自动/手动选择知识库」。
  knowledge_item_ids?: number[]
  conversion_goal_id?: number  // 可选:决定文章 CTA 方向(>0 时后端把 name/description 注入 prompt;不传/0 则文章不带 CTA)
  // 文章是否带联系方式;默认 false(不带)。关闭时后端会抑制企业资料/转化目标/知识库泄露的联系方式。
  include_contact_info?: boolean
  // 是否 AI 生成摘要(可选);默认 false=摘要留空(无机械兜底),可在详情页手动添加。
  generate_summary?: boolean
  // 所选「敏感话术模板」id(备语料,可多选);空/不传=不启用。后端展开成禁用词表:
  // prompt 硬约束 + 成稿出口确定性删除双保险,确保禁词不进文章。
  sensitive_template_ids?: number[]
  // 生成字数范围(如 "1500-2000");不传=后端默认 1500-2000。字数已从提示词模板迁移到生成时配置。
  word_count_range?: string
  category_id?: number         // 可空:用户自定义文章分类(0 = 未分类)
  // 是否在生成完成后自动 AI 配图(后台会下载、智能压缩后再写入封面与图库)。
  // 不传 / 传 true → 走老行为生图;显式 false → 跳过,后续可在详情页手动选/生图。
  auto_cover?: boolean
  // 是否让 LLM 在文章正文里自动插入 2-4 张配图占位符 ![描述](inline://N),
  // 后端会异步把每个占位符替换成本地生成图。默认 false:开启会显著增加生图额度。
  auto_inline?: boolean
  // 配图来源(封面 / 正文插图各自独立):'ai'(默认)=AI 生图;'gallery'=从图库分类随机选已有图片。
  cover_image_source?: 'ai' | 'gallery'
  cover_gallery_category_id?: number
  inline_image_source?: 'ai' | 'gallery'
  inline_gallery_category_id?: number
  // 是否对所选矩阵的「面向客户」做二次详细分析后再生成(默认 false,避免额外 token)。
  // 需配合 keyword_group_id:面向客户语境取自该矩阵的 target_customer。
  analyze_target_customer?: boolean
  // 是否使用平台统一管理的二次全文优化；默认关闭且页面不记忆。
  optimize_for_llm?: boolean
}

/**
 * 单篇「后台生成」:不流式、不阻塞。提交后立即返回 batch_task_id,客户可关闭页面;
 * 后台 worker 异步生成,完成后文章出现在文章列表。前端可用 batchTasksApi.get(id) 轮询进度。
 */
export function generateArticleAsync(req: GenerateReq) {
  return http.post<{ batch_task_id: number }>('/api/v1/portal/articles/generate-async', req)
}

/**
 * 用 fetch + ReadableStream 消费 SSE。
 *
 * 为什么不用 EventSource:
 *   - EventSource 只支持 GET,且不能带 body
 *   - 我们需要 POST + JSON 入参
 *
 * 不依赖任何第三方,纯 fetch reader。
 */
export async function generateArticleStream(
  req: GenerateReq,
  onEvent: (ev: SseEvent) => void,
  signal?: AbortSignal,
): Promise<GenerateStreamResult> {
  const resp = await fetch('/api/v1/portal/articles/generate', {
    method: 'POST',
    headers: {
      'Content-Type': 'application/json',
      Accept: 'text/event-stream',
    },
    body: JSON.stringify(req),
    credentials: 'include',
    signal,
  })
  if (resp.status === 401) {
    // 与 axios client 拦截器对齐:统一发 unauthorized 事件,让 router 跳登录页。
    window.dispatchEvent(new CustomEvent('geo:unauthorized'))
    throw new Error('未登录或登录已过期')
  }
  const queued = await parseQueuedGenerateResponse(resp)
  if (queued) return queued
  if (!resp.ok || resp.headers.get('content-type')?.includes('application/json')) {
    const raw = await resp.text().catch(() => '')
    let reason = raw || resp.statusText
    try {
      const payload = JSON.parse(raw) as { error?: string; code?: string }
      reason = payload.error || (payload.code === 'insufficient_credits' ? '算力值不足，请先补充算力值' : reason)
    } catch { /* use raw response */ }
    throw new Error(reason || `HTTP ${resp.status}`)
  }
  if (!resp.ok || !resp.body) {
    throw new Error(`HTTP ${resp.status}: ${resp.statusText}`)
  }
  const reader = resp.body.getReader()
  const decoder = new TextDecoder('utf-8')
  let buf = ''
  let terminated = false // 收到 done / error 后置位,主动跳出循环,不再等 server 关 conn
  while (!terminated) {
    const { value, done } = await reader.read()
    if (done) break
    buf += decoder.decode(value, { stream: true })
    // SSE 分隔符是 "\n\n"
    let idx: number
    while ((idx = buf.indexOf('\n\n')) >= 0) {
      const raw = buf.slice(0, idx)
      buf = buf.slice(idx + 2)
      const line = raw.split('\n').find((l) => l.startsWith('data:'))
      if (!line) continue
      const payload = line.slice(5).trim()
      if (!payload) continue
      try {
        const ev = JSON.parse(payload) as SseEvent
        onEvent(ev)
        // done / error 是终结事件,后端写完就 return,前端立刻 break,避免被 keep-alive 心跳挂住
        if (ev.type === 'done' || ev.type === 'error') {
          terminated = true
          try { await reader.cancel() } catch { /* ignore */ }
          break
        }
      } catch {
        // 忽略解析失败的行(可能是心跳注释,但心跳是 ":" 前缀已经被上面过滤)
      }
    }
  }
  return { queued: false }
}
