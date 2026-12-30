import http from './client'

export interface B2BProviderConfig {
  channel_id: string
  username: string
  has_password: boolean
  base_url: string
  global_enabled: number
  direct_portal_visible: number
  cost_open_cents: number
  cost_news_cents: number
  agent_open_cents: number
  agent_news_cents: number
  direct_open_cents: number
  direct_news_cents: number
}

export interface B2BProviderConfigUpdate {
  channel_id: string
  username: string
  password?: string
  base_url: string
  global_enabled: number
  direct_portal_visible: number
  cost_open_cents: number
  cost_news_cents: number
  agent_open_cents: number
  agent_news_cents: number
  direct_open_cents: number
  direct_news_cents: number
}

export interface B2BAgentConfigItem {
  agent_tenant_id: number
  agent_name: string
  platform_agent_enabled: number
  override_agent_open_cents: number | null
  override_agent_news_cents: number | null
  effective_agent_open_cents: number
  effective_agent_news_cents: number
  portal_visible: number
  customer_open_cents: number
  customer_news_cents: number
}

export interface B2BOrder {
  id: number
  idem_key: string
  tenant_id: number
  agent_tenant_id: number
  biz_type: string
  ref_id: number
  gross_cents: number
  platform_cost_cents: number
  super_profit_cents: number
  agent_profit_cents: number
  status: string
  error_msg: string
  operator_id: number
  created_at: string
}

export const b2bShopApi = {
  getConfig() {
    return http.get<B2BProviderConfig>('/api/v1/admin/b2b-shop/config')
  },
  saveConfig(payload: B2BProviderConfigUpdate) {
    return http.put<B2BProviderConfig>('/api/v1/admin/b2b-shop/config', payload)
  },
  testChannel() {
    return http.post<{ ok: boolean; message: string; channel_info: unknown }>('/api/v1/admin/b2b-shop/channel/test')
  },
  getChannelRecords(type: 'channel' | 'charge' | 'record') {
    return http.get<{ type: string; data: unknown }>('/api/v1/admin/b2b-shop/channel/records', { params: { type } })
  },
  chargeItem(uid: number) {
    return http.post<{ ok: boolean; data: unknown }>('/api/v1/admin/b2b-shop/channel/charge-item', { uid })
  },
  listAgents() {
    return http.get<{ items: B2BAgentConfigItem[] }>('/api/v1/admin/b2b-shop/agents')
  },
  updateAgent(
    agentId: number,
    payload: {
      platform_agent_enabled: number
      override_agent_open_cents: number | null
      override_agent_news_cents: number | null
    },
  ) {
    return http.put(`/api/v1/admin/b2b-shop/agents/${agentId}`, payload)
  },
  listOrders(params: { page?: number; page_size?: number; biz_type?: string; status?: string }) {
    return http.get<{ items: B2BOrder[]; total: number }>('/api/v1/admin/b2b-shop/orders', { params })
  },
}
