import http from './client'

export interface Customer {
  id: number
  name: string
  display_name: string
  org_type: string
  parent_agent_id: number
  status: number
  cert_status: string
  storefront_enabled: number // 1=开启「AI 官网」 0=关闭
  metric_enabled: number // 1=开启「AI 测评」 0=关闭
  dashboard_enabled: number // 1=开启「AI 数据看板」 0=关闭
  dashboard_fake_ratio: number // 真假数据百分比 0=全真实 100=全亮眼虚构
  article_review_required: number // 1=文章发布(媒体广场投放)需审核 0=免审
  automation_review_required: number // 1=自动任务需审核 0=免审
  selfmedia_enabled: number // 1=开启「自媒体发文」 0=关闭(仅获授权的代理可为客户开通)
  custom_site_enabled?: number // 1=开启「自定义站点」 0=关闭(仅获授权的代理可为客户开通;迁移0169)
  image_gen_enabled?: number // 1=开启「AI 生图」 0=关闭(默认);关闭时客户门户隐藏全部生图入口
  recharge_enabled?: number // 1=允许客户充值下单 0=关闭
  credit_exchange_enabled?: number // 1=允许客户余额兑换算力 0=关闭
  llm_provider_id?: number // 客户选用的 LLM 模型(api_providers.id);0=平台默认(详情接口返回)
  created_at: string
  // 列表接口随行返回的钱包概览(诉求:企业列表逐行展示余额 + 最近一次自助充值):
  balance_cents?: number // 企业钱包余额(分)
  last_recharge_cents?: number // 最近一次自助充值金额(分);从未充值则缺省/0
  last_recharge_at?: string // 最近一次自助充值时间(ISO);从未充值则缺省
  // 详情接口(GET /customers/:id)返回的更完整字段(列表接口不一定全带):
  industry?: string
  description?: string
  contact_email?: string
  contact_phone?: string
  service_plan?: string
  service_expires_at?: string | null
  cert_review_note?: string
  cert_submitted_at?: string | null
  cert_reviewed_at?: string | null
  cert_payload?: Record<string, unknown>
  // 创建响应专用:管理员密码留空时由后端自动生成,仅此一次回显(明文)。
  generated_password?: string
  // 建客户响应专用:迎新礼结果。signup_gift_granted=本次实际赠送算力值;
  // signup_gift_warning=代理自费赠送因算力不足等未生效时的提示。
  signup_gift_granted?: number
  signup_gift_warning?: string
}

// SignupGiftSetting 代理「新客自费赠送」设置(读端点返回)。
export interface SignupGiftSetting {
  enabled: 0 | 1
  credits: number
  platform_default: number // 关闭时回落的平台免费赠送量(展示参考)
  agent_credits: number // 代理当前算力余量
  max_credits: number // 单笔赠送金额上界
}

// LLMModelOption 平台可选 LLM 模型(不含 key)。
export interface LLMModelOption {
  id: number
  name: string
  model: string
}

// KnowledgeRebuildJob 知识库向量重建任务快照(与超管 admin-web 同结构)。
export interface KnowledgeRebuildFailedItem {
  item_id: number
  title: string
  error: string
}
export interface KnowledgeRebuildJob {
  tenant_id: number
  status: 'running' | 'done' | 'failed'
  total: number
  rebuilt: number
  skipped: number
  processed: number
  failed: KnowledgeRebuildFailedItem[]
  error?: string
  started_at: string
  finished_at?: string
}

// CustomerUser 企业(客户)旗下的登录账号。
export interface CustomerUser {
  id: number
  tenant_id: number
  username: string
  email: string
  role: string // org_admin | org_user
  display_name: string
  status: number // 1=正常 0=停用
  last_login_at?: string | null
  created_at: string
}

export interface AgentTenant {
  id: number
  name: string
  display_name: string
  logo_url: string
  org_type: string
  node_deploy_enabled: number // 1=超管已开放「独立部署」入口 0=未开放
  selfmedia_agent_enabled: number // 1=超管已授权本代理「自媒体发文」能力(可为客户开通) 0=未授权
  custom_site_agent_enabled?: number // 1=超管已授权本代理「自定义站点」能力(可为客户开通) 0=未授权(默认不开放;迁移0169)
  geo_checkup_enabled?: number // 1=超管已授权本代理「GEO体检报告」能力 0=未授权(默认;该功能默认不开放)
  wechat_mp_agent_enabled?: number // 1=超管已授权本代理「商学院·公众号推送渠道」能力 0=未授权(默认不开放,存量已配置公众号者升级时自动开;迁移0161)
  station_group_agent_enabled?: number // 1=超管已授权本代理「站群」能力 0=未授权(默认不开放;迁移0166)
  proxy_pool_enabled?: number // 1=超管已开通「平台代理IP池」 0=未开通
  assigned_proxy_count?: number // 已分配可用平台代理IP数量
}

export interface AgentMe {
  user_id: number
  tenant_id: number
  role: string
  tenant?: AgentTenant
  // 非空表示当前会话是超管「代入代理端」(中心托管),前端据此显示代入横幅 + 退出入口。
  impersonator?: { user_id: number }
}

// 「AI 数据看板·真假参半」后台透明视图(诉求2):仅代理运营可见,真实 vs 美化/虚构对照。
export interface TransparencyMetric {
  key: string
  label: string
  unit: string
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

export const agentApi = {
  me() {
    return http.get<AgentMe>('/api/v1/agent/me')
  },
  // ── 企业(客户)──────────────────────────────────────────────
  listCustomers(params: { keyword?: string; status?: number; page?: number; page_size?: number }) {
    return http.get<{ items: Customer[]; total: number }>('/api/v1/agent/customers', { params })
  },
  getCustomer(id: number) {
    return http.get<Customer>(`/api/v1/agent/customers/${id}`)
  },
  createCustomer(payload: { name: string; display_name?: string; admin_email: string; admin_password: string }) {
    return http.post<Customer>('/api/v1/agent/customers', payload)
  },
  updateCustomer(
    id: number,
    payload: { display_name?: string; industry?: string; description?: string; contact_email?: string; contact_phone?: string },
  ) {
    return http.put<Customer>(`/api/v1/agent/customers/${id}`, payload)
  },
  setCustomerStatus(id: number, enabled: 0 | 1) {
    return http.patch(`/api/v1/agent/customers/${id}/status`, { enabled })
  },
  // 调整旗下企业服务期:两种模式二选一——
  //   相对增减:amount 可正可负(正=续期/负=缩短),unit=day|month|quarter|year;
  //   指定到期日:expires_at=YYYY-MM-DD(后端优先级最高,服务期到该日结束)。
  // 代理不可设"永久"(永久是超管特权;代理传 expires_at 不会设成永久)。plan 可选换套餐。
  extendCustomer(id: number, payload: { amount?: number; unit?: string; plan?: string; expires_at?: string }) {
    return http.post<Customer>(`/api/v1/agent/customers/${id}/extend`, payload)
  },
  resetCustomerAdminPassword(id: number, password: string) {
    return http.post<{ ok: boolean; email: string }>(`/api/v1/agent/customers/${id}/reset-password`, { password })
  },
  reviewCustomerCert(id: number, decision: 'approved' | 'rejected', note: string) {
    return http.post(`/api/v1/agent/customers/${id}/cert/review`, { decision, note })
  },
  setCustomerStorefront(id: number, enabled: 0 | 1) {
    return http.patch(`/api/v1/agent/customers/${id}/storefront`, { enabled })
  },
  setCustomerMetric(id: number, enabled: 0 | 1) {
    return http.patch(`/api/v1/agent/customers/${id}/metric`, { enabled })
  },
  // AI 生图开关(默认关闭):关闭时客户门户完全隐藏生图入口,配图只走图库选图。
  setCustomerImageGen(id: number, enabled: 0 | 1) {
    return http.patch(`/api/v1/agent/customers/${id}/image-gen`, { enabled })
  },
  // ── 企业选用的 LLM 模型(代理为旗下客户代设)──────────────
  llmModels() {
    return http.get<{ items: LLMModelOption[] }>('/api/v1/agent/llm-models')
  },
  setCustomerLLMModel(id: number, providerId: number) {
    return http.patch(`/api/v1/agent/customers/${id}/llm-model`, { provider_id: providerId })
  },
  // ── AI 数据看板(逐企业开关 + 真假数据百分比 + 公开分享链接)──────────────
  getCustomerDashboard(id: number) {
    // fabrication_allowed:本代理是否获中心授权「真假参半」。false 时前端隐藏百分比滑块,仅展示纯真看板与分享链接。
    return http.get<{ enabled: number; fake_ratio: number; share_url: string; fabrication_allowed: boolean }>(
      `/api/v1/agent/customers/${id}/dashboard`,
    )
  },
  setCustomerDashboard(id: number, enabled: 0 | 1) {
    return http.patch<{ ok: boolean; enabled: number; share_url: string }>(
      `/api/v1/agent/customers/${id}/dashboard`,
      { enabled },
    )
  },
  setCustomerDashboardRatio(id: number, ratio: number) {
    return http.patch(`/api/v1/agent/customers/${id}/dashboard-ratio`, { ratio })
  },
  // 「真假参半」后台透明视图:逐指标 真实值 vs 展示值 + 各面板真假归类(仅代理运营可见)。
  getCustomerDashboardTransparency(id: number) {
    return http.get<DashboardTransparency>(`/api/v1/agent/customers/${id}/dashboard-transparency`)
  },
  setCustomerArticleReview(id: number, required: 0 | 1) {
    return http.patch(`/api/v1/agent/customers/${id}/article-review`, { required })
  },
  // 「自媒体发文」逐企业开关:仅获中心授权(selfmedia_agent_enabled=1)的代理可调用。
  setCustomerSelfmedia(id: number, enabled: 0 | 1) {
    return http.patch(`/api/v1/agent/customers/${id}/selfmedia`, { enabled })
  },
  // 「自定义站点」逐企业开关(迁移0169):仅获中心授权(custom_site_agent_enabled=1)的代理可调用。
  setCustomerCustomSite(id: number, enabled: 0 | 1) {
    return http.patch(`/api/v1/agent/customers/${id}/custom-site`, { enabled })
  },
  setCustomerAutomationReview(id: number, required: 0 | 1) {
    return http.patch(`/api/v1/agent/customers/${id}/automation-review`, { required })
  },
  customerWallet(id: number) {
    return http.get<{ balance_cents: number; credits: number }>(`/api/v1/agent/customers/${id}/wallet`)
  },
  topupCustomer(id: number, payload: { balance_cents: number; credits: number }) {
    return http.post<{ ok: boolean; balance_cents: number; credits: number }>(
      `/api/v1/agent/customers/${id}/topup`,
      payload,
    )
  },
  // 逐企业「余额兑换算力」开关:开启后客户可用余额兑换算力值。
  setCustomerCreditExchange(id: number, enabled: 0 | 1) {
    return http.patch(`/api/v1/agent/customers/${id}/credit-exchange`, { enabled })
  },
  // ── 新客自费赠送设置(开关 + 金额,从代理算力扣;关闭则回落平台全局赠送)──────
  getSignupGiftSetting() {
    return http.get<SignupGiftSetting>('/api/v1/agent/settings/signup-gift')
  },
  saveSignupGiftSetting(payload: { enabled: 0 | 1; credits: number }) {
    return http.put<{ ok: boolean }>('/api/v1/agent/settings/signup-gift', payload)
  },
  // ── 名下客户自助充值入口总闸(统一管控全部客户;1=均可自助充值 0=统一关闭只能代理手动充值)──────
  getCustomerRecharge() {
    return http.get<{ enabled: number }>('/api/v1/agent/settings/customer-recharge')
  },
  saveCustomerRecharge(enabled: 0 | 1) {
    return http.put<{ ok: boolean }>('/api/v1/agent/settings/customer-recharge', { enabled })
  },
  // ── 名下客户余额兑换算力入口总闸(统一管控全部客户;1=均可自助兑换 0=统一关闭隐藏门户兑换UI;迁移0151)──────
  getCustomerCreditExchange() {
    return http.get<{ enabled: number }>('/api/v1/agent/settings/customer-credit-exchange')
  },
  saveCustomerCreditExchange(enabled: 0 | 1) {
    return http.put<{ ok: boolean }>('/api/v1/agent/settings/customer-credit-exchange', { enabled })
  },
  // ── 名下客户「运营学堂」显隐总闸(统一管控全部客户;1=显示(仍须已配置公众号) 0=统一隐藏;迁移0153)──────
  getCustomerAcademy() {
    return http.get<{ enabled: number }>('/api/v1/agent/settings/customer-academy')
  },
  saveCustomerAcademy(enabled: 0 | 1) {
    return http.put<{ ok: boolean }>('/api/v1/agent/settings/customer-academy', { enabled })
  },
  getPlatformPromptsSetting() {
    return http.get<{ enabled: number; available?: boolean }>('/api/v1/agent/settings/platform-prompts')
  },
  savePlatformPromptsSetting(enabled: 0 | 1) {
    return http.put<{ ok: boolean }>('/api/v1/agent/settings/platform-prompts', { enabled })
  },
  // 代理代入名下企业:后端写 portal cookie + 返回 redirect 路径(前端 window.open 新标签页打开)。
  impersonateCustomer(id: number) {
    return http.post<{
      ok: boolean
      token: string
      expires_at: string
      tenant: { id: number; name: string; display_name: string }
      redirect: string
    }>(`/api/v1/agent/customers/${id}/impersonate`)
  },
  // 为名下企业重建知识库向量:异步,立即返回 job snapshot,前端轮询 rebuildStatus。
  rebuildCustomerKnowledge(id: number) {
    return http.post<KnowledgeRebuildJob>(`/api/v1/agent/customers/${id}/knowledge/rebuild`)
  },
  customerKnowledgeRebuildStatus(id: number) {
    return http.get<KnowledgeRebuildJob | { status: 'idle' }>(
      `/api/v1/agent/customers/${id}/knowledge/rebuild/status`,
    )
  },
  // ── 企业子账号 ──────────────────────────────────────────────
  listCustomerUsers(id: number, params?: { keyword?: string; page?: number; page_size?: number }) {
    return http.get<{ items: CustomerUser[]; total: number }>(`/api/v1/agent/customers/${id}/users`, { params })
  },
  createCustomerUser(
    id: number,
    payload: { email: string; password: string; role?: 'org_admin' | 'org_user'; display_name?: string },
  ) {
    return http.post<CustomerUser>(`/api/v1/agent/customers/${id}/users`, payload)
  },
  resetCustomerUserPassword(id: number, uid: number, password: string) {
    return http.post(`/api/v1/agent/customers/${id}/users/${uid}/reset-password`, { password })
  },
  setCustomerUserStatus(id: number, uid: number, enabled: 0 | 1) {
    return http.patch(`/api/v1/agent/customers/${id}/users/${uid}/status`, { enabled })
  },
  // 改企业子账号角色(仅 org_admin | org_user;后端有防提权护栏)。
  setCustomerUserRole(id: number, uid: number, role: 'org_admin' | 'org_user') {
    return http.patch(`/api/v1/agent/customers/${id}/users/${uid}/role`, { role })
  },
  // ── 代理团队成员(代理自己租户下的登录账号 agent_admin/agent_user)──────────
  listTeam(params?: { keyword?: string; page?: number; page_size?: number }) {
    return http.get<{ items: CustomerUser[]; total: number }>('/api/v1/agent/team', { params })
  },
  createTeamMember(payload: { email: string; password: string; role?: 'agent_admin' | 'agent_user'; display_name?: string }) {
    return http.post<CustomerUser>('/api/v1/agent/team', payload)
  },
  resetTeamPassword(uid: number, password: string) {
    return http.post(`/api/v1/agent/team/${uid}/reset-password`, { password })
  },
  setTeamStatus(uid: number, enabled: 0 | 1) {
    return http.patch(`/api/v1/agent/team/${uid}/status`, { enabled })
  },
}

// daysLeft 客户端计算服务期剩余天数。null=永久;0=已过期。
export function daysLeft(expiresAt?: string | null): number | null {
  if (!expiresAt) return null
  const ms = new Date(expiresAt).getTime() - Date.now()
  if (ms < 0) return 0
  return Math.floor(ms / 86400000)
}
