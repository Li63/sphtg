import http from './client'

export interface WalletSummary {
  balance_cents: number
  credits: number
  /** 兑换比例:1 元余额可兑换的算力值数量(默认 1000)。 */
  credits_per_yuan: number
}

export interface Txn {
  id: number
  biz_type: string
  memo: string
  created_at: string
  delta_cents?: number
  balance_after?: number
  delta?: number
  credits_after?: number
  // 目标企业(后端读时解析:给谁充值/赚谁的差价;自身账务无目标则缺省)
  target_tenant_id?: number
  target_tenant_name?: string
}

export interface PaymentMethod {
  method: string
  display_name: string
  channel: string
}

/** 代理 C 端经营汇总:名下客户企业累计充值 + 我累计赚取的分成(单位均为分)。 */
export interface AgentSummary {
  /** 我名下所有客户企业的累计充值额(分) */
  customer_recharge_cents: number
  /** 客户消费后我累计赚取的分成(分) */
  earnings_cents: number
}

export interface RechargeResp {
  order_no: string
  pay_url: string
  form_html: string
  amount_cents: number
  method: string
  /** 订单/二维码过期时刻(下单时下发给通道的 time_expire),前端倒计时以此为准。 */
  expire_at?: string | null
}

/** 充值订单。列表(rechargeOrders)返回完整字段;单订单查询(orderStatus)仅含 order_no/status/amount_cents/paid_at。 */
export interface RechargeOrder {
  id?: number
  order_no: string
  amount_cents: number
  /** 支付方式:wechat/alipay/unionpay */
  method?: string
  /** 订单状态:pending 待支付 / paid 已到账 / failed 失败 / expired 已过期 */
  status: string
  /** 到账时间,未支付为空 */
  paid_at?: string | null
  created_at?: string
  /** 订单/二维码过期时刻。 */
  expire_at?: string | null
}

export const walletApi = {
  summary() {
    return http.get<WalletSummary>('/api/v1/agent/wallet')
  },
  // C 端经营汇总:名下客户累计充值 + 我累计赚取的分成(失败不阻塞钱包页其余部分)
  agentSummary() {
    return http.get<AgentSummary>('/api/v1/agent/wallet/agent-summary')
  },
  transactions(kind: 'balance' | 'credit', params: { page?: number; page_size?: number }) {
    return http.get<{ items: Txn[]; total: number }>('/api/v1/agent/wallet/transactions', {
      params: { ...params, kind },
    })
  },
  // 代理自助:批发进货(充值余额 + 买算力值)
  paymentMethods() {
    return http.get<{ items: PaymentMethod[] }>('/api/v1/agent/wallet/payment-methods')
  },
  recharge(amountCents: number, method: string) {
    return http.post<RechargeResp>('/api/v1/agent/wallet/recharge', { amount_cents: amountCents, method })
  },
  buyCredits(credits: number) {
    return http.post<{ credits?: number; balance_cents?: number; added?: number; code?: string; error?: string }>(
      '/api/v1/agent/wallet/buy-credits',
      { credits },
    )
  },
  // 充值订单对账(进货充值的支付记录)
  rechargeOrders(params: { page?: number; page_size?: number }) {
    return http.get<{ items: RechargeOrder[]; total: number }>('/api/v1/agent/wallet/recharge-orders', {
      params,
    })
  },
  orderStatus(orderNo: string) {
    return http.get<RechargeOrder>(`/api/v1/agent/wallet/recharge-orders/${orderNo}`)
  },
  /** 「我已完成支付」主动查单兜底:回调可能丢失,显式触发后端向通道查真实状态并入账。 */
  syncOrderStatus(orderNo: string) {
    return http.post<RechargeOrder>(`/api/v1/agent/wallet/recharge-orders/${orderNo}/sync`)
  },
}
