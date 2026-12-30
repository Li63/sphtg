import http from './client'

export interface CreditPricing {
  id: number
  action: string
  level: string
  scope_id: number
  amount: number
}

export interface Tier {
  min_cents: number
  max_cents: number
  type: string // fixed | percent
  value: number
}

export interface PricingRule {
  id: number
  scope: string
  scope_id: number
  target: string
  tiers: Tier[]
}

export interface RevenueShare {
  id: number
  event_type: string
  payer_tenant_id: number
  agent_tenant_id: number
  gross_cents: number
  gross_credits: number
  platform_cost_cents: number
  super_profit_cents: number
  agent_profit_cents: number
  created_at: string
}

export interface Withdrawal {
  id: number
  agent_tenant_id: number
  amount_cents: number
  status: string
  note: string
  created_at: string
}

export const pricingApi = {
  listCredit() {
    return http.get<{ items: CreditPricing[] }>('/api/v1/admin/pricing/credit')
  },
  saveCredit(p: { action: string; level: string; amount: number }) {
    return http.put('/api/v1/admin/pricing/credit', p)
  },
  listRules() {
    return http.get<{ items: PricingRule[] }>('/api/v1/admin/pricing/rules')
  },
  saveRule(p: { target: string; tiers: Tier[] }) {
    return http.put('/api/v1/admin/pricing/rules', p)
  },
  listRevenue(params: { page?: number; page_size?: number }) {
    return http.get<{ items: RevenueShare[]; total: number }>('/api/v1/admin/revenue', { params })
  },
  listWithdrawals(params: { page?: number; page_size?: number }) {
    return http.get<{ items: Withdrawal[]; total: number }>('/api/v1/admin/withdrawals', { params })
  },
  reviewWithdrawal(id: number, approve: boolean, note: string) {
    return http.post(`/api/v1/admin/withdrawals/${id}/review`, { approve, note })
  },
}
