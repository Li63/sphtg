import http from './client'

export interface Organization {
  id: number
  name: string
  display_name: string
  // org_type 区分企业/代理(本页只应出现 enterprise);parent_agent_id 表示归属代理(0=超管直客)。
  // 后端已默认按 enterprise 过滤,这两个字段用于前端核对/防回归(如混入代理可被察觉)。
  org_type?: 'enterprise' | 'agent'
  parent_agent_id?: number
  agent_name?: string // 归属代理显示名(后端按 parent_agent_id 填充;直属超管为空)
  logo_url?: string
  industry: string
  description: string
  contact_email?: string
  contact_phone?: string
  status: number // 1=active 0=suspended
  storefront_enabled: number // 1=开启「AI 官网/立门面」 0=关闭
  metric_enabled: number // 1=开启「AI 测评」 0=关闭
  metric_account_source?: 'tenant' | 'platform' // 缺省按 tenant；platform=严格使用中心公共账号池
  dashboard_enabled: number // 1=开启「AI 数据看板」 0=关闭
  dashboard_fake_ratio: number // 真假数据百分比 0-100(0=全真实,100=全亮眼虚构)
  article_review_required: number // 1=文章发布(媒体广场投放)需审核 0=免审
  automation_review_required: number // 1=自动任务需审核 0=免审
  selfmedia_enabled?: number // 1=开启「自媒体发文」(铺矩阵·自媒体账号管理) 0=关闭
  custom_site_enabled?: number // 1=开启「自定义站点」(发客户自有网站) 0=关闭(迁移0169)
  custom_site_limit?: number // 每企业可配自定义站点数上限;0=不限,默认10(迁移0169)
  image_gen_enabled?: number // 1=开启「AI 生图」 0=关闭(默认);关闭时门户隐藏全部生图入口
  llm_provider_id?: number // 企业选用的 LLM 模型(api_providers.id);0=平台默认(按优先级自动)
  proxy_dedicated?: number // 企业代理IP:1=固定出口IP(可与其他企业共享代理) 0=普通共享
  recharge_enabled?: number // 1=允许自助扫码充值 0=关闭(不影响已有余额消费与代理代充)
  credit_exchange_enabled?: number // 1=允许余额兑换算力 0=关闭(不影响已有算力消费)

  // 企业列表行内展示(GET /api/v1/admin/orgs 下发):钱包余额 + 最近一次自助充值。
  // 均为可选(旧后端/从未充值企业可能缺省):
  balance_cents?: number // 企业钱包余额(分)
  last_recharge_cents?: number // 最近一次自助充值金额(分);从未充值缺省/0
  last_recharge_at?: string // 最近一次自助充值时间(ISO);从未充值缺省

  cert_status: 'unverified' | 'pending' | 'verified' | 'rejected'
  cert_payload?: Record<string, unknown>
  cert_submitted_at?: string | null
  cert_reviewed_at?: string | null
  cert_reviewer_id?: number
  cert_review_note?: string
  service_plan: string
  service_started_at?: string | null
  service_expires_at?: string | null
  created_at: string
  updated_at: string
}

// LLMModelOption 平台可选 LLM 模型(不含 key)。
export interface LLMModelOption {
  id: number
  name: string
  model: string
}

export interface PageResp<T> {
  items: T[]
  total: number
  page?: number
  page_size?: number
}

export interface FixedRouteProxy {
  id: number
  ip: string
  location?: string
  status: string
  binding_tenant_count: number
}

export interface FixedProxyRoute {
  enabled: boolean
  state: 'disabled' | 'assigned' | 'unassigned' | 'unavailable'
  proxy: FixedRouteProxy | null
  candidates: FixedRouteProxy[]
}

// 「AI 数据看板·真假参半」后台透明视图(诉求2):仅运营可见,展示真实 vs 美化/虚构对照。
export interface TransparencyMetric {
  key: string
  label: string
  unit: string // "%" 或 ""
  real: number
  displayed: number
  type: 'real' | 'beautified' | 'fabricated'
}
export interface TransparencyPanel {
  key: string
  label: string
  type: 'real' | 'beautified' | 'fabricated' | 'empty'
  note: string
}
export interface DashboardTransparency {
  ratio: number
  metrics: TransparencyMetric[]
  panels: TransparencyPanel[]
}

export const orgsApi = {
  list(params: { keyword?: string; status?: number; page?: number; page_size?: number }) {
    // selfmedia_allowed / custom_site_allowed:当前管理端能否操作对应开关(中心恒 true;节点看中心授权的代理能力位)
    return http.get<PageResp<Organization> & { selfmedia_allowed?: boolean; custom_site_allowed?: boolean }>(
      '/api/v1/admin/orgs',
      { params },
    )
  },
  get(id: number) {
    return http.get<Organization>(`/api/v1/admin/orgs/${id}`)
  },
  create(payload: Partial<Organization>) {
    return http.post<Organization>('/api/v1/admin/orgs', payload)
  },
  update(id: number, payload: Partial<Organization>) {
    return http.put(`/api/v1/admin/orgs/${id}`, payload)
  },
  setStatus(id: number, status: 0 | 1) {
    return http.patch(`/api/v1/admin/orgs/${id}/status`, { status })
  },
  setStorefront(id: number, enabled: 0 | 1) {
    return http.patch(`/api/v1/admin/orgs/${id}/storefront`, { enabled })
  },
  setMetric(id: number, enabled: 0 | 1) {
    return http.patch(`/api/v1/admin/orgs/${id}/metric`, { enabled })
  },
  setMetricAccountSource(id: number, source: 'tenant' | 'platform') {
    return http.patch<{ ok: boolean; metric_account_source: 'tenant' | 'platform' }>(
      `/api/v1/admin/orgs/${id}/metric-account-source`,
      { source },
    )
  },
  // AI 生图开关(默认关闭):关闭时门户完全隐藏生图入口,配图只走图库选图。
  setImageGen(id: number, enabled: 0 | 1) {
    return http.patch(`/api/v1/admin/orgs/${id}/image-gen`, { enabled })
  },
  // 企业选用的 LLM 模型(超管代设;0=平台默认)。列可选模型 + 设置。
  llmModels() {
    return http.get<{ items: LLMModelOption[] }>('/api/v1/admin/llm-models')
  },
  setLLMModel(id: number, providerId: number) {
    return http.patch(`/api/v1/admin/orgs/${id}/llm-model`, { provider_id: providerId })
  },
  // 开/关某企业的「自媒体发文」:开后企业可在「铺矩阵·自媒体账号管理」登录自媒体平台并发文。
  setSelfmedia(id: number, enabled: 0 | 1) {
    return http.patch(`/api/v1/admin/orgs/${id}/selfmedia`, { enabled })
  },
  // 开/关某企业的「自定义站点」(迁移0169):开后企业可在「铺矩阵·自定义站点」接入自有网站并发文;
  // limit 可选,顺带调整站点数上限(0=不限)。
  setCustomSite(id: number, enabled: 0 | 1, limit?: number) {
    return http.patch(`/api/v1/admin/orgs/${id}/custom-site`, { enabled, limit })
  },

  getProxyRoute(id: number) {
    return http.get<FixedProxyRoute>(`/api/v1/admin/orgs/${id}/proxy-route`)
  },
  setProxyRoute(id: number, payload: { enabled: boolean; proxy_id?: number; reassign?: boolean }) {
    return http.put<FixedProxyRoute>(`/api/v1/admin/orgs/${id}/proxy-route`, payload)
  },
  // 充值下单开关:关闭后该企业无法自助扫码充值(不影响已有余额消费与代理代充)。
  setOrgRecharge(id: number, enabled: 0 | 1) {
    return http.patch(`/api/v1/admin/orgs/${id}/recharge`, { enabled })
  },
  // 余额兑换算力开关:关闭后该企业无法把钱包余额兑换成算力(不影响已有算力消费)。
  setOrgCreditExchange(id: number, enabled: 0 | 1) {
    return http.patch(`/api/v1/admin/orgs/${id}/credit-exchange`, { enabled })
  },
  // AI 数据看板:逐企业开关 + 真假数据百分比 + 公开分享链接(share_url 仅从此处接口返回,Organization JSON 不含)
  getDashboard(id: number) {
    // fabrication_allowed:该企业是否获「真假参半」授权(中心超管直客恒 true;node/未授权代理客户为 false)。
    return http.get<{ enabled: number; fake_ratio: number; share_url: string; fabrication_allowed: boolean }>(
      `/api/v1/admin/orgs/${id}/dashboard`,
    )
  },
  setDashboard(id: number, enabled: 0 | 1) {
    return http.patch<{ ok: boolean; enabled: number; share_url: string }>(
      `/api/v1/admin/orgs/${id}/dashboard`,
      { enabled },
    )
  },
  setDashboardRatio(id: number, ratio: number) {
    return http.patch(`/api/v1/admin/orgs/${id}/dashboard-ratio`, { ratio })
  },
  // 「真假参半」后台透明视图:按当前生效 ratio 给出逐指标 真实值 vs 展示值 + 各面板真假归类。
  getDashboardTransparency(id: number) {
    return http.get<DashboardTransparency>(`/api/v1/admin/orgs/${id}/dashboard-transparency`)
  },
  setArticleReview(id: number, required: 0 | 1) {
    return http.patch(`/api/v1/admin/orgs/${id}/article-review`, { required })
  },
  setAutomationReview(id: number, required: 0 | 1) {
    return http.patch(`/api/v1/admin/orgs/${id}/automation-review`, { required })
  },
  // 调整服务期:amount 可正可负(正=续期/负=缩短),unit=day|month|quarter|year;
  // permanent=true 时设为永久(忽略 amount/unit)。expires_at=指定绝对到期日(YYYY-MM-DD)。
  // 后端优先级:expires_at > permanent > amount。plan 可选换套餐。
  extend(
    id: number,
    payload: { amount?: number; unit?: string; plan?: string; permanent?: boolean; expires_at?: string },
  ) {
    return http.post<Organization>(`/api/v1/admin/orgs/${id}/extend`, payload)
  },
  reviewCert(id: number, decision: 'approved' | 'rejected', note: string) {
    return http.post<Organization>(`/api/v1/admin/orgs/${id}/cert/review`, { decision, note })
  },
  remove(id: number) {
    return http.delete(`/api/v1/admin/orgs/${id}`)
  },
  wallet(id: number) {
    return http.get<{ balance_cents: number; credits: number }>(`/api/v1/admin/orgs/${id}/wallet`)
  },
  adjustWallet(id: number, payload: { balance_cents: number; credits: number; memo: string }) {
    return http.post<{ ok: boolean; balance_cents: number; credits: number }>(
      `/api/v1/admin/orgs/${id}/wallet/adjust`,
      payload,
    )
  },
  // 超管代入企业:后端写 portal cookie + 返回 redirect 路径
  impersonate(id: number) {
    return http.post<{
      ok: boolean
      token: string
      expires_at: string
      tenant: { id: number; name: string; display_name: string }
      redirect: string
    }>(`/api/v1/admin/orgs/${id}/impersonate`)
  },
}

// daysLeft 客户端计算剩余天数。null = 永久。
export function daysLeft(expiresAt?: string | null): number | null {
  if (!expiresAt) return null
  const exp = new Date(expiresAt).getTime()
  const ms = exp - Date.now()
  if (ms < 0) return 0
  return Math.floor(ms / 86400000)
}
