const api = require('../../utils/api')

Page({
  data: {
    product: null,
    detailImages: [],
    buyerName: '微信顾客',
    buyerPhone: '',
    promoterCode: '',
    submitting: false
  },

  async onLoad(options) {
    const id = Number(options.id)
    if (!id) return
    try {
      const p = await api.get(`/api/v1/customer/shop/${api.config.MERCHANT_ID}/products/${id}`)
      this.setData({
        product: {
          ...p,
          cover_image_url: api.resolveUrl(p.cover_image_url),
          price_yuan: ((p.price_fen || 0) / 100).toFixed(2),
          orig_yuan: p.original_price_fen ? (p.original_price_fen / 100).toFixed(2) : ''
        },
        detailImages: (p.detail_images || []).map((u) => api.resolveUrl(u))
      })
    } catch (e) {}
  },

  onNameInput(e) { this.setData({ buyerName: e.detail.value }) },
  onPhoneInput(e) { this.setData({ buyerPhone: e.detail.value }) },
  onPromoterInput(e) { this.setData({ promoterCode: e.detail.value }) },

  async onBuyNow() {
    if (this.data.submitting) return
    if (!this.data.buyerPhone.trim()) {
      return wx.showToast({ title: '请填写联系手机号', icon: 'none' })
    }
    this.setData({ submitting: true })
    try {
      const order = await api.post('/api/v1/customer/group-buy/orders', {
        merchant_id: api.config.MERCHANT_ID,
        product_id: this.data.product.id,
        quantity: 1,
        customer_name: this.data.buyerName || '微信顾客',
        customer_phone: this.data.buyerPhone.trim(),
        promoter_code: this.data.promoterCode.trim()
      }, { idempotencyKey: api.makeIdempotencyKey('wx_ord') })

      const saved = wx.getStorageSync('laike_orders') || []
      saved.unshift(order)
      wx.setStorageSync('laike_orders', saved.slice(0, 30))

      wx.showModal({
        title: '抢购成功',
        content: `电子团购券码：${order.voucher_code}\n到店出示给前台核销即可！`,
        showCancel: false,
        success: () => wx.switchTab({ url: '/pages/orders/orders' })
      })
    } finally {
      this.setData({ submitting: false })
    }
  }
})
