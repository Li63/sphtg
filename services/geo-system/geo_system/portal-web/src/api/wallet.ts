import http from './client'

export interface WalletSummary {
  balance_cents: number
  credits: number
  /** 兑换比例:1 元余额可兑换的算力值数量(默认 1000)。 */
  credits_per_yuan: number
}

export interface WalletTxn {
  id: number
  delta_cents: number
  balance_after: number
  biz_type: string
  ref_type: string
  ref_id: number
  memo: string
  created_at: string
}

export interface CreditTxn {
  id: number
  delta: number
  credits_after: number
  biz_type: string
  ref_type: string
  ref_id: number
  memo: string
  created_at: string
}

export interface BuyCreditsResp {
  credits?: number
  balance_cents?: number
  /** 本次实际到账算力值。 */
  added?: number
  code?: string
  error?: string
}

// 可用支付方式(后台已启用且其通道配置就绪)。
export interface PaymentMethod {
  method: string
  display_name: string
  channel: string
}

export interface RechargeResp {
  order_no: string
  pay_url: string
  form_html: string
  amount_cents: number
  method: string
  channel: string
  /** 订单/二维码过期时刻(下单时下发给通道的 time_expire),前端倒计时以此为准。 */
  expire_at?: string | null
}

export interface RechargeOrderStatus {
  order_no: string
  status: string
  amount_cents: number
  paid_at: string | null
  expire_at?: string | null
}

export const walletApi = {
  summary() {
    return http.get<WalletSummary>('/api/v1/portal/wallet')
  },
  walletTxns(params: { page?: number; page_size?: number }) {
    return http.get<{ items: WalletTxn[]; total: number }>('/api/v1/portal/wallet/transactions', {
      params: { ...params, kind: 'balance' },
    })
  },
  creditTxns(params: { page?: number; page_size?: number }) {
    return http.get<{ items: CreditTxn[]; total: number }>('/api/v1/portal/wallet/transactions', {
      params: { ...params, kind: 'credit' },
    })
  },
  /** 按余额金额(分)兑换算力值;到账算力值 = 金额 × 兑换比例 / 100。
   *  idemKey:节点形态兑换幂等键(每次兑换意图生成一次、跨重试/双击复用),防丢响应/重复提交重复兑换。 */
  buyCreditsBySpend(amountCents: number, idemKey?: string) {
    return http.post<BuyCreditsResp>('/api/v1/portal/wallet/buy-credits', { amount_cents: amountCents, idem_key: idemKey })
  },
  /** 按算力值数量购买(兼容旧端)。 */
  buyCredits(credits: number, idemKey?: string) {
    return http.post<BuyCreditsResp>('/api/v1/portal/wallet/buy-credits', { credits, idem_key: idemKey })
  },
  paymentMethods() {
    return http.get<{ items: PaymentMethod[] }>('/api/v1/portal/wallet/payment-methods')
  },
  recharge(amountCents: number, method: string) {
    return http.post<RechargeResp>('/api/v1/portal/wallet/recharge', { amount_cents: amountCents, method })
  },
  rechargeOrder(orderNo: string) {
    return http.get<RechargeOrderStatus>(`/api/v1/portal/wallet/recharge-orders/${orderNo}`)
  },
  /** 「我已完成支付」主动查单兜底:回调可能丢失,显式触发后端向通道查真实状态并入账。 */
  syncRechargeOrder(orderNo: string) {
    return http.post<RechargeOrderStatus>(`/api/v1/portal/wallet/recharge-orders/${orderNo}/sync`)
  },
}
