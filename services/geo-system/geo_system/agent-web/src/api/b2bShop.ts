import http from './client'

export interface AgentB2BConfig {
  global_enabled: number
  platform_agent_enabled: number
  agent_open_cents: number
  agent_news_cents: number
  portal_visible: number
  customer_open_cents: number
  customer_news_cents: number
}

export interface AgentB2BOrder {
  id: number
  tenant_id: number
  biz_type: string
  gross_cents: number
  agent_profit_cents: number
  status: string
  error_msg: string
  created_at: string
}

export const agentB2bShopApi = {
  getConfig() {
    return http.get<AgentB2BConfig>('/api/v1/agent/b2b-shop/config')
  },
  saveConfig(payload: { portal_visible: number; customer_open_cents: number; customer_news_cents: number }) {
    return http.put<AgentB2BConfig>('/api/v1/agent/b2b-shop/config', payload)
  },
  listOrders(params: { page?: number; page_size?: number; biz_type?: string; status?: string }) {
    return http.get<{ items: AgentB2BOrder[]; total: number }>('/api/v1/agent/b2b-shop/orders', { params })
  },
}
