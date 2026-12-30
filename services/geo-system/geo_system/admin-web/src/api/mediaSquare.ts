// admin-web 端媒体广场 API。
//
// 内部 platform_code = meiti,前端任何位置均称作"媒体广场",不暴露上游供应商品牌。
import http from './client'

/** 文档给出的测试环境接口地址(用于"填入测试环境"快捷按钮) */
export const TEST_BASE_URL = 'http://39.108.71.152:8990'

/** 媒体平台对接协议 */
export type MediaSquareProtocol = 'legacy' | 'kuaiyibo' | 'chaojimeijie_v2'

export const PROVIDER_PROTOCOL_OPTIONS: { value: MediaSquareProtocol; label: string }[] = [
  { value: 'legacy', label: '默认采购协议（app_key）' },
  { value: 'kuaiyibo', label: '快易播 3.0（Token）' },
  { value: 'chaojimeijie_v2', label: '超级媒介新版（AppID + Secret）' },
]

export interface MediaSquareCredentials {
  id: number
  name: string
  logo_url: string
  enabled: boolean
  sort_order: number
  supports_refund: boolean
  protocol?: MediaSquareProtocol
  app_key_set: boolean
  app_secret_set?: boolean
  /** 接口基础地址(测试/正式) */
  base_url: string
  /** base_url 是否指向测试地址 */
  is_test: boolean
  /** 同步排除关键词(英文逗号分隔):媒体名称命中即不入库并清理存量 */
  exclude_keywords: string
  /** 是否把共享媒体账号中属于外部系统的回调同步转发 */
  callback_relay_enabled: boolean
  /** 转发目标的 HTTPS 公网 origin，不包含回调路径 */
  callback_relay_base_url: string
  /** 各事件回调 URL(复制到上游供应商后台配置) */
  notify_endpoints: Record<string, string>
  updated_at?: string
}

/** 媒体资源底价对应的「不同角色价」(均为分,中心模式) */
export interface MediaPriceMatrix {
  cost_cents: number
  direct_cents: number
  agent_wholesale_cents: number
}

/** 独立节点模式下的两档价(均为分):代理进货价(成本)+ 对客户报价 */
export interface MediaNodePriceMatrix {
  agent_cost_cents: number
  customer_cents: number
}

/** 资源价目筛选下拉的取值集合(各字段为字符串数组) */
export interface MediaResourceFacets {
  area: string[]
  category: string[]
  platform: string[]
  industry: string[]
}

/** 超管资源价目表的一行:资源属性 + 各角色价。资源属性与媒体广场(企业端)同口径。 */
export interface MediaResourceRow {
  id: number
  provider_id: number
  model_id: number
  resource_id: number
  name: string
  price: number
  area: string
  category: string
  platform: string
  industry: string
  weight: number
  fans: string
  speed: string
  link_type: string
  /** AI 收录引擎(GEO 关键能力),如 "百度AI,元宝";空表示暂无 */
  ai_include: string
  case_link: string
  logo: string
  remark: string
  status: number
  /** 中心模式:三档价(成本/直客/代理进货);独立节点模式为空。 */
  prices?: MediaPriceMatrix
  /** 独立节点模式:两档价(代理成本/客户价);中心模式为空。 */
  node_prices?: MediaNodePriceMatrix
}

/**
 * safeUrl 只放行 http(s):// 与站内相对路径,过滤 javascript:/data: 等伪协议,防点击型 XSS。
 * 上游 logo/案例链接渲染到 :src/:href 前必须经此清洗(后端入库已做协议白名单,这里再兜底)。
 */
export function safeUrl(u?: string): string {
  if (!u) return ''
  const s = u.trim()
  if (/^https?:\/\//i.test(s)) return s
  if (s.startsWith('/')) return s
  return ''
}

export interface MediaSquareOrder {
  id: number
  tenant_id: number
  article_id: number
  article_title?: string // 稿件标题(后端跨租户补;需求4)
  platform_code: string
  status: string
  review_status: string
  review_note: string
  reviewed_by: number
  reviewed_at?: string
  error_code: string
  error_message: string
  published_url: string
  published_at?: string
  created_at: string
  updated_at: string
  extra?: {
    provider_id?: number
    provider_name?: string
    model_id: number
    resource_id: number
    resource_name: string
    price: number
    price_type?: number
    resource_order_id?: string
    resource_order_num?: string
    external_status?: number
    owner?: string
    remark?: string
    reject_reason?: string
    rewrite_status?: string
  }
}

export interface WalletBalance {
  remaining: number
  recharge: number
  consume: number
}

export interface PageResp<T> {
  items: T[]
  total: number
}

/** 企业归属代理信息(超管直客的企业不在 owners map 中) */
export interface OwnerInfo {
  agent_id: number
  agent_name: string
}

export interface SyncProgress {
  provider_id: number
  trigger: string
  started_at: string
  finished_at?: string
  /** init / 媒体类型中文名 / done */
  stage: string
  declared_total: number
  total_pages: number
  pages_done: number
  pages_failed: number
  affected: number
  finished: boolean
  result: string
  error_message?: string
}

export const mediaSquareAdminApi = {
  listProviders() {
    return http.get<{ items: MediaSquareCredentials[] }>('/api/v1/admin/media-square/providers')
  },
  createProvider(body: {
    name: string
    logo_url?: string
    sort_order: number
    protocol?: MediaSquareProtocol
    app_key: string
    app_secret?: string
    base_url: string
    exclude_keywords?: string
    callback_relay_enabled: boolean
    callback_relay_base_url: string
  }) {
    return http.post<MediaSquareCredentials>('/api/v1/admin/media-square/providers', body)
  },
  updateProvider(id: number, body: {
    name: string
    logo_url?: string
    sort_order: number
    protocol?: MediaSquareProtocol
    app_key?: string
    app_secret?: string
    base_url: string
    exclude_keywords?: string
    callback_relay_enabled: boolean
    callback_relay_base_url: string
  }) {
    return http.put<MediaSquareCredentials>(`/api/v1/admin/media-square/providers/${id}`, body)
  },
  setProviderEnabled(id: number, enabled: boolean) {
    return http.patch<MediaSquareCredentials>(`/api/v1/admin/media-square/providers/${id}/enabled`, { enabled })
  },
  providerWallet(id: number) {
    return http.get<WalletBalance>(`/api/v1/admin/media-square/providers/${id}/wallet`)
  },
  syncProvider(id: number, model_id?: number) {
    return http.post<{ ok: boolean; started: boolean }>(`/api/v1/admin/media-square/providers/${id}/sync`, { model_id })
  },
  providerSyncStatus(id: number) {
    return http.get<{ progress: SyncProgress | null }>(`/api/v1/admin/media-square/providers/${id}/sync/status`)
  },
  getCredentials() {
    return http.get<MediaSquareCredentials>('/api/v1/admin/media-square/credentials')
  },
  saveCredentials(body: {
    protocol?: MediaSquareProtocol
    app_key?: string
    app_secret?: string
    base_url: string
    exclude_keywords?: string
    callback_relay_enabled?: boolean
    callback_relay_base_url?: string
  }) {
    return http.put<MediaSquareCredentials>('/api/v1/admin/media-square/credentials', body)
  },
  /** 资源价目表:已同步资源列表 + 各角色价(成本/直客/代理进货)。未传 model_id 时仅列支持类型。 */
  listResources(params: {
    provider_id?: number
    model_id?: number
    keyword?: string
    area?: string
    category?: string
    platform?: string
    industry?: string
    /** "any"=只看有 AI 收录的;或精确引擎名 */
    ai_include?: string
    status?: number
    sort?: string
    page?: number
    page_size?: number
  }) {
    return http.get<PageResp<MediaResourceRow>>('/api/v1/admin/media-square/resources', { params })
  },
  /** 资源价目筛选下拉:按 model_id 返回该类型下可选的地区/分类/平台/行业。 */
  adminFacets(provider_id: number, model_id: number) {
    return http.get<MediaResourceFacets>('/api/v1/admin/media-square/facets', {
      params: { provider_id, model_id },
    })
  },
  wallet() {
    return http.get<WalletBalance>('/api/v1/admin/media-square/wallet')
  },
  syncAll(model_id?: number) {
    return http.post<{ ok: boolean; started: boolean }>('/api/v1/admin/media-square/sync', {
      model_id,
    })
  },
  syncStatus() {
    return http.get<{ progress: SyncProgress | null }>('/api/v1/admin/media-square/sync/status')
  },
  listOrders(params: {
    provider_id?: number
    tenant_id?: number
    model_id?: number
    keyword?: string // 企业名称模糊搜(需求4)
    status?: string
    review_status?: string
    owner?: string // 审核范围:direct=直属/all=全部/数字=指定代理
    page?: number
    page_size?: number
  }) {
    return http.get<
      PageResp<MediaSquareOrder> & {
        owners?: Record<number, OwnerInfo>
        tenant_names?: Record<number, string> // 企业 id → 名称(需求4)
      }
    >('/api/v1/admin/media-square/orders', { params })
  },
  // 审核时只读预览将外发的正文(标题 + 正文 HTML + 粗略字数)。无副作用。
  getArticlePreview(articleId: number) {
    return http.get<{ article_id: number; title: string; content_html: string; word_count: number }>(
      `/api/v1/admin/media-square/articles/${articleId}/preview`,
    )
  },
  review(id: number, decision: 'approved' | 'rejected', note: string) {
    return http.post<MediaSquareOrder>(`/api/v1/admin/media-square/orders/${id}/review`, {
      decision,
      note,
    })
  },
  /**
   * 批量审核。媒体广场审核有外部发稿/退款副作用,后端逐条处理:
   * 返回成功条数 + 失败明细(某条失败不阻断其余)。
   */
  batchReview(ids: number[], decision: 'approved' | 'rejected', note: string) {
    return http.post<{ ok: boolean; succeeded: number; failed: { id: number; error: string }[] }>(
      '/api/v1/admin/review/media-square/batch',
      { ids, decision, note },
    )
  },
}

// 媒体类型(model_id;短视频/代写本期不接入)。
export const MODEL_OPTIONS = [
  { id: 1, label: '网络媒体' },
  { id: 2, label: '自媒体' },
  { id: 3, label: '微信' },
  { id: 4, label: '微博' },
  { id: 5, label: '贴吧' },
  { id: 6, label: '论坛' },
  { id: 7, label: '问答' },
  { id: 8, label: '友链' },
  { id: 10, label: '小红书' },
  { id: 11, label: '百度百科' },
  { id: 12, label: '品牌宝' },
]
const MODEL_LABELS: Record<number, string> = Object.fromEntries(MODEL_OPTIONS.map((m) => [m.id, m.label]))
export function modelLabel(id?: number): string {
  return (id && MODEL_LABELS[id]) || '—'
}

// 本期对接(可同步/下单)的媒体类型:网络媒体 / 自媒体 / 问答。资源价目表只展示这三类。
// 其余 8 类(微信/微博/贴吧/论坛/友链/小红书/百度百科/品牌宝)已排除对接,
// 但 MODEL_OPTIONS 仍保留全量,供历史订单的类型筛选与中文名回显。
export const SUPPORTED_MODEL_OPTIONS = MODEL_OPTIONS.filter((m) => m.id === 1 || m.id === 2 || m.id === 7)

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

export const EXTERNAL_STATUS_LABELS: Record<number, string> = {
  1011: '待安排',
  1001: '已安排',
  1002: '已发布',
  1004: '已退稿',
  1005: '退单申请',
  1006: '改稿中',
}

// 回调 URL 的友好名称。
export const NOTIFY_LABELS: Record<string, string> = {
  event: '事件通知回调',
  order: '统一订单回调',
  resource: '资源批量变更',
  order_progress: '稿件安排进度',
  receipt: '稿件回执',
  refund: '退单终审',
  rewrite: '改稿留言',
  rewrite_result: '改稿结果',
}
