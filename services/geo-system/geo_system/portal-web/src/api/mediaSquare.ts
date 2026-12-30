// mediaSquare.ts 媒体广场对接 API 客户端。
//
// "媒体广场"是对外用户名称,内部对应后端 platform_code=meiti。
// 前端任何字符串、注释都不暴露上游供应商品牌。
import type { AxiosRequestConfig } from 'axios'
import http from './client'

// ─── 媒体类型(model_id;短视频/代写本期不接入) ─────────────────
export interface ModelType {
  id: number
  label: string
  /** 价格类型选择(微信/微博多档价) */
  priceTypes?: { value: number; label: string }[]
  /** 需要"关键词"(友链=关键词,百科=词条名) */
  keyword?: '关键词' | '词条名'
}

// ALL_MODEL_TYPES 历史全量类型,仅用于已存在订单的中文名/价格档回显。
// 本期对外对接「网络媒体」「自媒体」「问答」,其余 8 类已排除,不出现在选择 tab 里。
export const ALL_MODEL_TYPES: ModelType[] = [
  { id: 1, label: '网络媒体' },
  { id: 2, label: '自媒体' },
  {
    id: 3,
    label: '微信',
    priceTypes: [
      { value: 0, label: '头条' },
      { value: 2, label: '普条' },
    ],
  },
  {
    id: 4,
    label: '微博',
    priceTypes: [
      { value: 0, label: '直发' },
      { value: 1, label: '任务' },
      { value: 2, label: '转发' },
    ],
  },
  { id: 5, label: '贴吧' },
  { id: 6, label: '论坛' },
  { id: 7, label: '问答' },
  { id: 8, label: '友链', keyword: '关键词' },
  { id: 10, label: '小红书' },
  { id: 11, label: '百度百科', keyword: '词条名' },
  { id: 12, label: '品牌宝' },
]

// SUPPORTED_MODEL_IDS 本期对接(可同步/可下单/可在 tab 选择)的媒体类型。
export const SUPPORTED_MODEL_IDS = [1, 2, 7]

// MODEL_TYPES 选择/同步用的类型(仅支持类型):tab、资源选择器、下单均基于它。
export const MODEL_TYPES: ModelType[] = ALL_MODEL_TYPES.filter((m) =>
  SUPPORTED_MODEL_IDS.includes(m.id),
)

// MODEL_LABELS 覆盖全部历史类型,保证旧订单(可能含已排除类型)中文名正确回显。
export const MODEL_LABELS: Record<number, string> = Object.fromEntries(
  ALL_MODEL_TYPES.map((m) => [m.id, m.label]),
)

export function modelLabel(id?: number): string {
  return (id && MODEL_LABELS[id]) || '—'
}

// modelType 在全量类型里查,使旧订单的价格档/关键词元数据仍可解析。
export function modelType(id?: number): ModelType | undefined {
  return ALL_MODEL_TYPES.find((m) => m.id === id)
}

// safeUrl 只放行 http(s):// 与站内相对路径的 URL,过滤 javascript:/data: 等伪协议。
// 上游资源链接/回链等不可信内容渲染到 :href/:src 前必须经此清洗,防点击型 XSS。
export function safeUrl(u?: string): string {
  if (!u) return ''
  const s = u.trim()
  if (/^https?:\/\//i.test(s)) return s
  if (s.startsWith('/')) return s
  return ''
}

export interface MediaProvider {
  id: number
  name: string
  logo_url: string
  enabled: boolean
  sort_order: number
  supports_refund: boolean
}

export interface MediaResource {
  id: number
  provider_id: number
  model_id: number
  resource_id: number
  name: string
  price: number
  price2: number
  price3: number
  area: string
  category: string
  platform: string
  industry: string
  weight: number
  fans: string
  speed: string
  link_type: string
  /** AI收录引擎(GEO 关键能力),如 "百度AI,元宝";空表示暂无 */
  ai_include: string
  case_link: string
  logo: string
  remark: string
  status: number
  fetched_at?: string
}

export interface ListResourcesParams {
  provider_id: number
  model_id?: number
  keyword?: string
  area?: string
  category?: string
  platform?: string
  industry?: string
  /** "any"=只看有 AI 收录的;或精确引擎名 */
  ai_include?: string
  price_min?: number
  price_max?: number
  sort?: 'price_asc' | 'price_desc' | 'weight_desc'
  page?: number
  page_size?: number
}

export interface PageResp<T> {
  items: T[]
  total: number
}

export interface ResourceFacets {
  area: string[]
  category: string[]
  platform: string[]
  industry: string[]
}

export interface MediaOrderExtra {
  provider_id?: number
  provider_name?: string
  model_id: number
  resource_id: number
  resource_name: string
  /** org_user 的订单响应会完全省略费用。 */
  price?: number
  price_type?: number
  resource_order_id?: string
  resource_order_num?: string
  /** 上游状态码:1011 待安排 / 1001 已安排 / 1002 已发布 / 1004 已退稿 / 1005 退单申请 / 1006 改稿中 */
  external_status?: number
  published_url?: string
  reject_reason?: string
  owner?: string
  remark?: string
  keyword?: string
  news_links?: string
  business_license?: string
  company_logo?: string
  wx_original_url?: string
  wx_cover?: string
  baike_site_url?: string
  /** 改稿线程状态:none/requested/agreed/rejected/done */
  rewrite_status?: string
  last_synced_at?: string
}

export interface MediaOrder {
  id: number
  tenant_id: number
  article_id: number
  /** 后端 attachTitles 拼出来的文章标题;缺失时为空串 */
  article_title?: string
  platform_code: string
  status: 'pending' | 'running' | 'success' | 'failed'
  review_status: 'pending' | 'approved' | 'rejected' | 'auto_approved'
  review_note: string
  reviewed_by: number
  reviewed_at?: string
  error_code: string
  error_message: string
  published_url: string
  published_at?: string
  extra?: MediaOrderExtra
  created_at: string
  updated_at: string
}

export interface RewriteMessage {
  id: number
  record_id: number
  tenant_id: number
  /** out=企业 in=上游 */
  direction: 'out' | 'in'
  /** message/agree/reject/result */
  kind: string
  content: string
  created_at: string
}

export interface PlaceOrderBody {
  /** 单篇分发(老入口);多篇请用 article_ids。两者至少给其一,article_ids 优先。 */
  article_id?: number
  /** 多篇分发:媒体广场多选文章、文章列表批量分发。M 篇 × N 媒体 = M×N 条投放。 */
  article_ids?: number[]
  provider_id: number
  model_id: number
  resource_ids: number[]
  remark?: string
  owner?: string
  price_type?: number
  keyword?: string
  news_links?: string
  business_license?: string
  company_logo?: string
  baike_site_url?: string
  wx_original_url?: string
  wx_cover?: string
}

export interface PlaceOrderResult {
  created: MediaOrder[]
  /** article_id:多文章批量分发时标明被跳过的文章(单篇省略) */
  skipped: { resource_id: number; article_id?: number; reason: string }[]
}

export const mediaSquareApi = {
  listProviders(includeDisabled = false) {
    return http.get<{ items: MediaProvider[] }>('/api/v1/portal/media-square/providers', {
      params: includeDisabled ? { include_disabled: 1 } : undefined,
    })
  },
  listResources(params: ListResourcesParams) {
    return http.get<PageResp<MediaResource>>('/api/v1/portal/media-square/resources', { params })
  },
  facets(provider_id: number, model_id: number) {
    return http.get<ResourceFacets>('/api/v1/portal/media-square/facets', { params: { provider_id, model_id } })
  },
  getResource(provider_id: number, id: number) {
    return http.get<MediaResource>(`/api/v1/portal/media-square/resources/${id}`, { params: { provider_id } })
  },
  place(body: PlaceOrderBody, config?: AxiosRequestConfig) {
    return http.post<PlaceOrderResult>('/api/v1/portal/media-square/orders', body, config)
  },
  listOrders(params: {
    provider_id?: number
    article_id?: number
    model_id?: number
    status?: string
    review_status?: string
    external_status?: number
    page?: number
    page_size?: number
  }) {
    return http.get<PageResp<MediaOrder>>('/api/v1/portal/media-square/orders', { params })
  },
  exportOrders(ids: number[]) {
    return http.post<Blob>(
      '/api/v1/portal/media-square/orders/export',
      { ids },
      { responseType: 'blob', headers: { 'X-Silent': '1' } },
    )
  },
  refund(id: number, reason: string) {
    return http.post(`/api/v1/portal/media-square/orders/${id}/refund`, { reason })
  },
  /** type:0=发起改稿留言 1=同意 2=拒绝 */
  rewrite(id: number, msg: string, type: number) {
    return http.post(`/api/v1/portal/media-square/orders/${id}/rewrite`, { message: msg, type })
  },
  rewriteList(id: number) {
    return http.get<{ items: RewriteMessage[] }>(`/api/v1/portal/media-square/orders/${id}/rewrite`)
  },
  refresh(id: number) {
    return http.post<MediaOrder>(`/api/v1/portal/media-square/orders/${id}/refresh`)
  },
}

// ─── 状态与展示 ─────────────────────────────────────────────

export const ORDER_STATUS_LABELS: Record<string, string> = {
  pending: '待处理',
  running: '处理中',
  success: '已完成',
  failed: '失败',
}

export const REVIEW_STATUS_LABELS: Record<string, string> = {
  pending: '待审核',
  approved: '审核通过',
  rejected: '审核拒绝',
  auto_approved: '已自动通过',
}

// 上游订单状态码 → 文案。
export const EXTERNAL_STATUS_LABELS: Record<number, string> = {
  1011: '待安排',
  1001: '已安排',
  1002: '已发布',
  1004: '已退稿',
  1005: '退单申请',
  1006: '改稿中',
}

export const EXTERNAL_STATUS_OPTIONS = Object.entries(EXTERNAL_STATUS_LABELS).map(([v, label]) => ({
  value: Number(v),
  label,
}))

export interface ResolvedOrderStatus {
  label: string
  color: string
}

function externalStatusColor(s: number): string {
  if (s === 1002) return 'green'
  if (s === 1004) return 'red'
  if (s === 1011) return 'gold'
  if (s === 1001) return 'blue'
  if (s === 1006) return 'purple'
  if (s === 1005) return 'orange'
  return 'default'
}

// resolveOrderStatus 统一计算订单的显示状态:
//   1. external_status 已同步 → 用上游状态码(权威)
//   2. 已发到上游(resource_order_id)但状态未同步 → 视作"待安排"
//   3. review_status=pending/rejected → 审核态
//   4. 兜底本地 status
export function resolveOrderStatus(r: MediaOrder | null | undefined): ResolvedOrderStatus {
  if (!r) return { label: '-', color: 'default' }
  const ext = r.extra?.external_status
  if (ext && EXTERNAL_STATUS_LABELS[ext]) {
    return { label: EXTERNAL_STATUS_LABELS[ext], color: externalStatusColor(ext) }
  }
  if (isDispatched(r)) return { label: '待安排', color: 'gold' }
  if (r.review_status === 'pending') return { label: '待审核', color: 'orange' }
  if (r.review_status === 'rejected') return { label: '审核拒绝', color: 'red' }
  if (r.status === 'failed') return { label: '失败', color: 'red' }
  if (r.status === 'success') return { label: '已完成', color: 'green' }
  return { label: ORDER_STATUS_LABELS[r.status] || r.status, color: 'default' }
}

export function isDispatched(r: MediaOrder | null | undefined): boolean {
  return !!(r?.extra?.resource_order_id || r?.extra?.resource_order_num || (r?.extra?.external_status && r.extra.external_status > 0))
}

export function effectiveExternalStatus(r: MediaOrder | null | undefined): number {
  if (!r) return 0
  if (r.extra?.external_status && r.extra.external_status > 0) return r.extra.external_status
  if (isDispatched(r)) return 1011
  return 0
}

export function isOrderTerminal(r: MediaOrder | null | undefined): boolean {
  if (!r) return false
  if (effectiveExternalStatus(r) === 1004) return true
  if (r.review_status === 'rejected') return true
  if (r.status === 'failed' && !isDispatched(r)) return true
  return false
}

const APPROVED_REVIEWS = new Set(['approved', 'auto_approved'])

// 退稿申请:已发到上游,且未处于已退稿/退单申请中。
export function canRefundOrder(r: MediaOrder | null | undefined): boolean {
  if (!r || !APPROVED_REVIEWS.has(r.review_status) || !isDispatched(r)) return false
  return ![1004, 1005].includes(effectiveExternalStatus(r))
}

// 改稿:已安排/已发布/改稿中时可发起线上改稿沟通。
export function canRewriteOrder(r: MediaOrder | null | undefined): boolean {
  if (!r || !APPROVED_REVIEWS.has(r.review_status) || !isDispatched(r)) return false
  return [1001, 1002, 1006].includes(effectiveExternalStatus(r))
}

// 重发:终态或本地失败时按当前参数再投放一次。
export function canResendOrder(r: MediaOrder | null | undefined): boolean {
  if (!r) return false
  if (!r.extra?.resource_id || !r.article_id) return false
  return isOrderTerminal(r)
}
