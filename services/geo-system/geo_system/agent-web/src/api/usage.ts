import http from './client'

// 客户用量/消费(来源后端 revenue_shares 聚合)。
export interface CustomerUsageRow {
  tenant_id: number
  name: string
  articles: number
  images: number
  metrics: number
  media_publishes: number
  gross_cents: number // 客户消费总额(分)
  gross_credits: number // 客户消耗算力值
  agent_profit_cents: number // 代理从该客户赚取的差价(分)
}

export interface CustomerUsageDetail {
  tenant_id: number
  articles: number
  images: number
  metrics: number
  media_publishes: number
  gross_cents: number
  gross_credits: number
  agent_profit_cents: number
}

export const usageApi = {
  // 代理名下各客户用量汇总;from/to 为 yyyy-mm-dd(含当日)。
  list(params: { from?: string; to?: string }) {
    return http.get<{ items: CustomerUsageRow[] }>('/api/v1/agent/usage', { params })
  },
  customer(id: number, params: { from?: string; to?: string }) {
    return http.get<CustomerUsageDetail>(`/api/v1/agent/customers/${id}/usage`, { params })
  },
}
