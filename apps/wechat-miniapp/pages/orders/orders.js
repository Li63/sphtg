const api = require('../../utils/api')

Page({
  data: {
    orders: [],
    queryNo: ''
  },

  onShow() {
    const list = (api.getMerchantStorage('orders', []) || []).map((o) => ({
      ...o,
      amount_yuan: ((o.amount_fen || 0) / 100).toFixed(2)
    }))
    this.setData({ orders: list })
  },

  onQueryInput(e) { this.setData({ queryNo: e.detail.value }) },

  async onLookup() {
    const no = this.data.queryNo.trim()
    if (!no) return
    try {
      const o = await api.get(`/api/v1/customer/group-buy/orders/${encodeURIComponent(no)}`, {
        merchant_id: api.getMerchantId()
      })
      const list = [o, ...this.data.orders.filter((x) => x.order_no !== o.order_no)]
      api.setMerchantStorage('orders', list)
      this.onShow()
      wx.showToast({ title: '已刷新订单状态', icon: 'success' })
    } catch (e) {}
  },

  async onRefund(e) {
    const no = e.currentTarget.dataset.no
    try {
      await api.post(`/api/v1/customer/group-buy/orders/${no}/refund-apply`, { reason: '小程序顾客申请未使用退款' })
      wx.showToast({ title: '已提交退款申请', icon: 'success' })
      this.setData({ queryNo: no })
      this.onLookup()
    } catch (err) {}
  }
})
