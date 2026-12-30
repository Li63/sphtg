import http from './client'

export interface Agent {
  id: number
  name: string
  display_name: string
  org_type: string
  status: number
  cert_status: string
  service_expires_at: string | null
  created_at: string
  // 列表附加资产(后端聚合)
  balance_cents: number
  credits: number
  customer_count: number
  total_earning_cents: number
  node_deploy_enabled: number // 1=已开放「独立部署」入口
  dashboard_fabrication_allowed: number // 1=已授权「看板真假参半」(否则该代理只能出纯真面板)
  selfmedia_agent_enabled: number // 1=已授权「自媒体发文」,该代理才可为旗下客户开启
  custom_site_agent_enabled: number // 1=已授权「自定义站点」,该代理才可为旗下客户开启(迁移0169)
  geo_checkup_enabled: number // 1=已授权「GEO体检报告」(默认0不开放,迁移0158)
  wechat_mp_agent_enabled: number // 1=已授权「商学院·公众号推送渠道」(默认0不开放,存量已配置公众号者升级回填1,迁移0161)
  station_group_agent_enabled: number // 1=已授权「站群」(默认0不开放,迁移0166)
  proxy_pool_enabled: number // 1=已开启「平台代理IP池」
  assigned_proxy_count: number // 已分配有效代理 IP 数
}

export interface AgentProxyItem {
  id: number
  ip: string
  port: number
  location: string
  status: string
  enabled: number
  expires_at?: string | null
  binding_count: number
}

export interface AgentProxyPoolView {
  proxy_pool_enabled: number
  assigned_proxy_ids: number[]
  assigned_proxies: AgentProxyItem[]
  available_proxies: AgentProxyItem[]
}

// 媒体差价阶梯(与 pricing 一致)。value:fixed 为分、percent 为整数百分比。
export interface MediaTier {
  min_cents: number
  max_cents: number
  type: 'fixed' | 'percent'
  value: number
}

// 单代理算力进货档:成本 / 全局代理档 / 该代理覆盖值(0=未设,继承全局)。
export interface AgentCreditMarkup {
  action: string
  cost: number
  agent_global: number
  agent_override: number
}

export interface AgentMarkupView {
  credit: AgentCreditMarkup[]
  media_tiers: MediaTier[]
  media_global_tiers: MediaTier[]
}

export const agentsApi = {
  list(params: { keyword?: string; page?: number; page_size?: number }) {
    return http.get<{ items: Agent[]; total: number }>('/api/v1/admin/agents', { params })
  },
  create(payload: { name: string; display_name?: string; admin_email: string; admin_password: string }) {
    return http.post('/api/v1/admin/agents', payload)
  },
  resetPassword(id: number, password: string) {
    return http.post<{ ok: boolean; email: string }>(`/api/v1/admin/agents/${id}/reset-password`, { password })
  },
  // 代入代理端:中心托管代理→redirect=/agent/(同源,已写 agent cookie);
  // node 独立部署→external=true,redirect 为节点入口绝对外链(整页跳转,由节点本地签会话)。
  impersonate(id: number) {
    return http.post<{
      ok: boolean
      external?: boolean
      redirect: string
      token?: string
      expires_at?: string
      tenant: { id: number; name: string; display_name: string }
    }>(`/api/v1/admin/agents/${id}/impersonate`)
  },
  getMarkup(id: number) {
    return http.get<AgentMarkupView>(`/api/v1/admin/agents/${id}/markup`)
  },
  saveMarkup(id: number, payload: { credit: { action: string; amount: number }[]; media_tiers: MediaTier[] }) {
    return http.put(`/api/v1/admin/agents/${id}/markup`, payload)
  },
  // 开/关某代理的「独立部署」入口(与签发 license 联动:签发自动开,吊销且无有效 license 自动关)。
  setNodeDeploy(id: number, enabled: 0 | 1) {
    return http.patch(`/api/v1/admin/agents/${id}/node-deploy`, { enabled })
  },
  // 开/关某代理的「自媒体发文」授权:授权后该代理才可为旗下客户开启自媒体发文。
  setAgentSelfmedia(id: number, enabled: 0 | 1) {
    return http.patch(`/api/v1/admin/agents/${id}/selfmedia`, { enabled })
  },
  // 开/关某代理的「自定义站点」授权(迁移0169):授权后该代理才可为旗下客户开启自定义站点发布。
  setAgentCustomSite(id: number, enabled: 0 | 1) {
    return http.patch(`/api/v1/admin/agents/${id}/custom-site`, { enabled })
  },
  // 开/关某代理的「看板真假参半」授权:关(默认)该代理只能出纯真看板;开后才可调真假数据百分比 >0。
  // 对中心托管代理与其 node 独立部署均生效(node 经联邦 /node/account 拉取该位)。
  setDashboardFabrication(id: number, enabled: 0 | 1) {
    return http.patch(`/api/v1/admin/agents/${id}/dashboard-fabrication`, { enabled })
  },
  // 开/关某代理的「GEO体检报告」授权(默认不开放):授权后该代理端才显示体检入口并可给名下企业发起。
  setGeoCheckup(id: number, enabled: 0 | 1) {
    return http.patch(`/api/v1/admin/agents/${id}/geo-checkup`, { enabled })
  },
  // 开/关某代理的「商学院·公众号推送渠道」授权(默认不开放,迁移0161):关闭表现同"未配置公众号"——
  // 代理端隐藏推送渠道配置,其名下客户的运营学堂/扫码绑定/微信推送即时全停。
  setWechatMpAgent(id: number, enabled: 0 | 1) {
    return http.patch(`/api/v1/admin/agents/${id}/wechat-mp`, { enabled })
  },
  // 开/关某代理的「站群」授权(默认不开放,迁移0166):授权后该代理端才显示站群账号配置并可给名下企业分配子站。
  setStationGroup(id: number, enabled: 0 | 1) {
    return http.patch(`/api/v1/admin/agents/${id}/station-group`, { enabled })
  },
  // 开/关某代理的「平台代理IP池」授权
  setProxyPoolEnabled(id: number, enabled: 0 | 1) {
    return http.patch<{ ok: boolean }>(`/api/v1/admin/agents/${id}/proxy-pool`, { enabled })
  },
  // 查看某代理的代理 IP 分配视图（已分配 + 平台可用列表）
  listAgentProxies(id: number) {
    return http.get<AgentProxyPoolView>(`/api/v1/admin/agents/${id}/proxies`)
  },
  // 保存某代理的代理 IP 分配列表
  setAgentProxies(id: number, proxy_ids: number[]) {
    return http.put<{ ok: boolean; assigned_proxy_ids: number[]; assigned_proxy_count: number }>(
      `/api/v1/admin/agents/${id}/proxies`,
      { proxy_ids },
    )
  },

  // 代理本身是组织(org_type=agent),余额/调账/启停/改名/删除复用通用 org 端点。
  wallet(id: number) {
    return http.get<{ balance_cents: number; credits: number }>(`/api/v1/admin/orgs/${id}/wallet`)
  },
  adjustWallet(id: number, payload: { balance_cents: number; credits: number; memo: string }) {
    return http.post<{ ok: boolean; balance_cents: number; credits: number }>(
      `/api/v1/admin/orgs/${id}/wallet/adjust`,
      payload,
    )
  },
  setStatus(id: number, status: 0 | 1) {
    return http.patch(`/api/v1/admin/orgs/${id}/status`, { status })
  },
  // 取完整组织资料(编辑前用,避免回写时清空未展示字段)。
  get(id: number) {
    return http.get<AgentDetail>(`/api/v1/admin/orgs/${id}`)
  },
  // 后端 Update 会整列覆盖,故须把未编辑字段一并回传以保留原值。
  update(id: number, payload: Partial<AgentDetail>) {
    return http.put(`/api/v1/admin/orgs/${id}`, payload)
  },
  remove(id: number) {
    return http.delete(`/api/v1/admin/orgs/${id}`)
  },
}

// 完整代理资料(编辑场景用)。
export interface AgentDetail extends Agent {
  logo_url?: string
  industry?: string
  description?: string
  contact_email?: string
  contact_phone?: string
}
