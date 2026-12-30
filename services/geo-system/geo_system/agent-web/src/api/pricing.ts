import http from './client'

export interface CreditPricing {
  action: string
  level: string
  scope_id: number
  amount: number
}

export interface Tier {
  min_cents: number
  max_cents: number
  type: string
  value: number
}

export interface PricingRule {
  target: string
  tiers: Tier[]
}

export interface RevenueShare {
  id: number
  event_type: string
  payer_tenant_id: number
  gross_cents: number
  agent_profit_cents: number
  created_at: string
}

export interface Withdrawal {
  id: number
  amount_cents: number
  status: string
  note: string
  created_at: string
}

export const pricingApi = {
  // 返回 items=自己对客户的档(agent_customer),base=超管设的 cost/agent/direct(看 agent 档作进货价)
  listCredit() {
    return http.get<{ items: CreditPricing[]; base: CreditPricing[] }>('/api/v1/agent/pricing/credit')
  },
  saveCredit(p: { action: string; amount: number }) {
    return http.put('/api/v1/agent/pricing/credit', p)
  },
  listRules() {
    return http.get<{ items: PricingRule[] }>('/api/v1/agent/pricing/rules')
  },
  saveRule(tiers: Tier[]) {
    return http.put('/api/v1/agent/pricing/rules', { tiers })
  },
  listRevenue(params: { page?: number; page_size?: number }) {
    return http.get<{ items: RevenueShare[]; total: number }>('/api/v1/agent/revenue', { params })
  },
  earnings() {
    return http.get<{ available_cents: number }>('/api/v1/agent/earnings')
  },
  listWithdrawals(params: { page?: number; page_size?: number }) {
    return http.get<{ items: Withdrawal[]; total: number }>('/api/v1/agent/withdrawals', { params })
  },
  requestWithdrawal(amountCents: number) {
    return http.post('/api/v1/agent/withdrawals', { amount_cents: amountCents })
  },
}
