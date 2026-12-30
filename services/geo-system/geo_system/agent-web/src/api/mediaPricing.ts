// agent-web 端媒体价目(只读)API。
//
// 内部 platform_code = meiti,前端一律称作"媒体广场 / 媒体价目",不暴露上游供应商品牌。
// 代理仅能看到「进货价(成本)」与「对客户的报价」两档;后端已把 Resource 的
// price/price2/price3 清零,任何位置都不要展示这些原始价字段。
import http from './client'

// 代理资源价目表的一行:资源属性 + 进货价(成本) + 客户价。
// 与媒体广场(企业端)同口径展示资源属性;后端已把 price/price2/price3 清零(代理不可见平台底价)。
export interface AgentMediaResourceRow {
  id: number
  model_id: number
  resource_id: number
  name: string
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
  // 代理进货价(成本),分。
  agent_cost_cents: number
  // 对客户的报价,分。
  customer_cents: number
}

// safeUrl 只放行 http(s):// 与站内相对路径,过滤 javascript:/data: 等伪协议,防点击型 XSS。
// 上游 logo/案例链接渲染到 :src/:href 前必须经此清洗(后端入库已做协议白名单,这里再兜底)。
export function safeUrl(u?: string): string {
  if (!u) return ''
  const s = u.trim()
  if (/^https?:\/\//i.test(s)) return s
  if (s.startsWith('/')) return s
  return ''
}

// 筛选下拉的可选项集合(地区 / 分类 / 平台 / 行业)。
export interface MediaFacets {
  area: string[]
  category: string[]
  platform: string[]
  industry: string[]
}

export interface PageResp<T> {
  items: T[]
  total: number
}

export const mediaPricingApi = {
  // 资源价目表:已同步资源列表 + 进货价(成本) / 客户价。
  listResources(params: {
    model_id?: number
    keyword?: string
    sort?: string
    area?: string
    category?: string
    platform?: string
    industry?: string
    /** "any"=只看有 AI 收录的;或精确引擎名 */
    ai_include?: string
    page?: number
    page_size?: number
  }) {
    return http.get<PageResp<AgentMediaResourceRow>>('/api/v1/agent/media-square/resources', { params })
  },
  // 筛选下拉:地区 / 分类 / 平台 / 行业。
  facets(model_id: number) {
    return http.get<MediaFacets>('/api/v1/agent/media-square/facets', { params: { model_id } })
  },
}

// 本期对接(可下单)的媒体类型:网络媒体 / 自媒体 / 问答,与 admin 的 SUPPORTED_MODEL_OPTIONS 保持一致。
export const SUPPORTED_MODEL_OPTIONS = [
  { id: 1, label: '网络媒体' },
  { id: 2, label: '自媒体' },
  { id: 7, label: '问答' },
]
