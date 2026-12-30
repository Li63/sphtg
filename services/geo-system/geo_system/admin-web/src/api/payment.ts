import http from './client'

export interface PaymentChannelView {
  code: string
  display_name: string
  enabled: boolean
  configured: boolean
}

export interface RechargeOrderRow {
  id: number
  order_no: string
  tenant_id: number
  amount_cents: number
  channel: string
  status: string
  provider_order_no: string
  paid_at: string | null
  created_at: string
}

export interface SaveChannelPayload {
  display_name: string
  enabled: boolean
  config?: Record<string, string>
}

// 支付方式 → 通道 路由(后台决定 微信/支付宝/银联 各走哪个通道)。
export interface MethodRouteRow {
  method: string
  enabled: number
  channel: string
}

export interface SaveMethodPayload {
  enabled: boolean
  channel: string
}

export const paymentApi = {
  listChannels() {
    return http.get<{ items: PaymentChannelView[] }>('/api/v1/admin/payment/channels')
  },
  saveChannel(code: string, payload: SaveChannelPayload) {
    return http.put(`/api/v1/admin/payment/channels/${code}`, payload)
  },
  listMethods() {
    return http.get<{ items: MethodRouteRow[] }>('/api/v1/admin/payment/methods')
  },
  saveMethod(method: string, payload: SaveMethodPayload) {
    return http.put(`/api/v1/admin/payment/methods/${method}`, payload)
  },
  listOrders(params: { page?: number; page_size?: number }) {
    return http.get<{ items: RechargeOrderRow[]; total: number }>('/api/v1/admin/payment/orders', { params })
  },
}
