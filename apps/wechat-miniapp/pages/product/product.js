const api = require('../../utils/api')
const { navigateToStore } = require('../../utils/navigation')

Page({
  data: {
    product: null,
    detailImages: [],
    buyerName: '微信顾客',
    buyerPhone: '',
    promoterCode: '',
    submitting: false,
    pendingKey: '',
    pendingSig: ''
  },

  async onLoad(options) {
    const id = Number(options.id)
    if (!id) return
    try {
      const p = await api.get(`/api/v1/customer/shop/${api.getMerchantId()}/products/${id}`)
      this.setData({
        buyerPhone: api.getMerchantStorage('customer_phone', ''),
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

  onAddCart() {
    const product = this.data.product
    const cart = api.getMerchantStorage('cart', {})
    if (!product || (cart[product.id] || 0) >= (product.stock || 0)) return wx.showToast({ title: '已达库存上限', icon: 'none' })
    cart[product.id] = (cart[product.id] || 0) + 1
    const currentStore = api.getMerchantStorage('selected_store_id', 0)
    const stores = product.stores || []
    if (stores.length && !stores.some(store => store.id === currentStore)) api.setMerchantStorage('selected_store_id', stores[0].id)
    api.setMerchantStorage('cart', cart)
    api.navigateSmart('/pages/menu/menu')
  },

  onNavStore(e) { navigateToStore((this.data.product.stores || []).find(s => s.id === Number(e.currentTarget.dataset.id))) },

  async onBuyNow() {
    if (this.data.submitting) return
    if (!this.data.product || this.data.product.stock <= 0) return wx.showToast({ title: '商品已售罄', icon: 'none' })
    if (!/^1\d{10}$/.test(this.data.buyerPhone.trim())) {
      return wx.showToast({ title: '请填写联系手机号', icon: 'none' })
    }
    const sig = JSON.stringify([this.data.product.id, this.data.buyerPhone.trim(), this.data.promoterCode.trim()])
    const key = sig === this.data.pendingSig && this.data.pendingKey || api.makeIdempotencyKey('wx_ord')
    this.setData({ submitting: true, pendingKey: key, pendingSig: sig })
    try {
      const order = await api.post('/api/v1/customer/group-buy/orders', {
        merchant_id: api.getMerchantId(),
        product_id: this.data.product.id,
        quantity: 1,
        customer_name: this.data.buyerName || '微信顾客',
        customer_phone: this.data.buyerPhone.trim(),
        promoter_code: this.data.promoterCode.trim()
      }, { idempotencyKey: key })
      this.setData({ pendingKey: '', pendingSig: '' })

      const saved = api.getMerchantStorage('orders', []) || []
      saved.unshift(order)
      api.setMerchantStorage('orders', saved.slice(0, 30))

      wx.showModal({
        title: '抢购成功',
        content: `电子团购券码：${order.voucher_code}\n到店出示给前台核销即可！`,
        showCancel: false,
        success: () => api.navigateSmart('/pages/orders/orders')
      })
    } catch (e) {
      if (e.statusCode >= 400 && e.statusCode < 500) this.setData({ pendingKey: '', pendingSig: '' })
    } finally {
      this.setData({ submitting: false })
    }
  }
})
