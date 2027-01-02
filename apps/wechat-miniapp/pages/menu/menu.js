const api = require('../../utils/api')

Page({
  data: {
    loading: true,
    primaryColor: '#c62d33',
    stores: [],
    selectedStoreIdx: 0,
    categories: [{ id: 0, name: '全部热卖' }],
    activeCategoryId: 0,
    keyword: '',
    allProducts: [],
    visibleProducts: [],
    cart: {},
    cartCount: 0,
    cartTotalYuan: '0.00',
    showCartSheet: false,
    cartList: [],
    detailProduct: null,
    showCheckoutModal: false,
    customerName: '',
    customerPhone: '',
    submitting: false,
    pendingCheckoutSig: '',
    pendingCheckoutKey: ''
  },

  onShow() {
    return this.loadMenu()
  },

  onPullDownRefresh() {
    this.loadMenu().finally(() => wx.stopPullDownRefresh())
  },

  async loadMenu() {
    this.setData({ loading: true })
    try {
      const data = await api.get(`/api/v1/customer/shop/${api.getMerchantId()}`)
      const cats = [{ id: 0, name: '全部热卖' }, ...(data.categories || [])]
      const products = (data.products || []).map((p) => ({
        ...p,
        cover_image_url: api.resolveUrl(p.cover_image_url),
        detail_images: (p.detail_images || []).map((u) => api.resolveUrl(u)),
        price_yuan: ((p.price_fen || 0) / 100).toFixed(2),
        orig_yuan: p.original_price_fen ? (p.original_price_fen / 100).toFixed(2) : ''
      }))
      const savedPhone = api.getMerchantStorage('customer_phone', '')
      const savedName = api.getMerchantStorage('customer_name', '')
      const storeId = api.getMerchantStorage('selected_store_id', 0)
      this.setData({
        loading: false,
        primaryColor: (data.theme && data.theme.primary_color) || '#c62d33',
        stores: data.stores || [],
        selectedStoreIdx: Math.max(0, (data.stores || []).findIndex(store => store.id === storeId)),
        categories: cats,
        allProducts: products,
        customerPhone: savedPhone,
        customerName: savedName
      }, () => {
        this.applyFilter()
        this.syncCart(api.getMerchantStorage('cart', {}))
      })
    } catch (e) {
      this.setData({ loading: false })
    }
  },

  onStoreChange(e) {
    this.setData({ selectedStoreIdx: Number(e.detail.value || 0) }, () => {
      const store = this.data.stores[this.data.selectedStoreIdx]
      if (store) api.setMerchantStorage('selected_store_id', store.id)
      this.applyFilter()
      this.syncCart(this.data.cart)
    })
  },

  onCategoryTap(e) {
    this.setData({ activeCategoryId: Number(e.currentTarget.dataset.id || 0) }, () => this.applyFilter())
  },

  onKeywordInput(e) {
    this.setData({ keyword: e.detail.value || '' }, () => this.applyFilter())
  },

  applyFilter() {
    const { allProducts, activeCategoryId, keyword } = this.data
    const q = keyword.trim().toLowerCase()
    const list = allProducts.filter((p) => {
      const catOk = activeCategoryId === 0 || Number(p.category_id || 0) === activeCategoryId
      const kwOk = !q || `${p.title} ${p.content_desc || ''}`.toLowerCase().includes(q)
      return catOk && kwOk && this.availableInStore(p)
    })
    this.setData({ visibleProducts: list })
  },

  availableInStore(product) {
    const store = this.data.stores[this.data.selectedStoreIdx]
    return !store || !product.applicable_store_ids || !product.applicable_store_ids.length || product.applicable_store_ids.includes(store.id)
  },

  noop() {},

  onAddCart(e) {
    const id = Number(e.currentTarget.dataset.id)
    const prod = this.data.allProducts.find((p) => p.id === id)
    if (!prod || !this.availableInStore(prod)) return
    const next = { ...this.data.cart }
    const cur = next[id] || 0
    if (cur >= (prod.stock || 0)) {
      return wx.showToast({ title: '已达当前库存上限', icon: 'none' })
    }
    next[id] = cur + 1
    this.syncCart(next)
  },

  onSubCart(e) {
    const id = Number(e.currentTarget.dataset.id)
    const next = { ...this.data.cart }
    const cur = next[id] || 0
    if (cur <= 1) delete next[id]
    else next[id] = cur - 1
    this.syncCart(next)
  },

  onClearCart() {
    this.syncCart({})
    this.setData({ showCartSheet: false })
  },

  syncCart(cart) {
    cart = { ...cart }
    const list = []
    let count = 0
    let totalFen = 0
    for (const p of this.data.allProducts) {
      if (!this.availableInStore(p)) { delete cart[p.id]; continue }
      if (cart[p.id]) cart[p.id] = Math.min(cart[p.id], p.stock || 0)
      const qty = cart[p.id] || 0
      if (qty > 0) {
        count += qty
        totalFen += qty * (p.price_fen || 0)
        list.push({ ...p, qty })
      }
    }
    this.setData({
      cart,
      cartList: list,
      cartCount: count,
      cartTotalYuan: (totalFen / 100).toFixed(2)
    })
    api.setMerchantStorage('cart', cart)
  },

  onToggleCartSheet() {
    if (!this.data.cartCount) return
    this.setData({ showCartSheet: !this.data.showCartSheet })
  },

  onOpenDetail(e) {
    const id = Number(e.currentTarget.dataset.id)
    const prod = this.data.allProducts.find((p) => p.id === id) || null
    this.setData({ detailProduct: prod })
  },

  onCloseDetail() {
    this.setData({ detailProduct: null })
  },

  onOpenCheckout() {
    if (!this.data.cartCount) return wx.showToast({ title: '请先选择套餐商品', icon: 'none' })
    this.setData({ showCartSheet: false, showCheckoutModal: true })
  },

  onCloseCheckout() {
    this.setData({ showCheckoutModal: false })
  },

  onNameInput(e) { this.setData({ customerName: e.detail.value }) },
  onPhoneInput(e) { this.setData({ customerPhone: e.detail.value }) },

  async onSubmitCheckout() {
    if (this.data.submitting) return
    const phone = (this.data.customerPhone || '').trim()
    if (!/^1\d{10}$/.test(phone)) {
      return wx.showToast({ title: '请填写 11 位手机号以便发券', icon: 'none' })
    }
    const items = this.data.cartList.map((it) => ({ product_id: it.id, quantity: it.qty }))
    if (!items.length) return
    const store = this.data.stores[this.data.selectedStoreIdx]
    const sig = JSON.stringify({ m: api.getMerchantId(), s: store ? store.id : 0, items, phone })
    const idemKey = (this.data.pendingCheckoutSig === sig && this.data.pendingCheckoutKey)
      ? this.data.pendingCheckoutKey
      : api.makeIdempotencyKey('cart')
    this.setData({ submitting: true, pendingCheckoutSig: sig, pendingCheckoutKey: idemKey })
    try {
      const res = await api.post(
        '/api/v1/customer/group-buy/cart-checkout',
        {
          merchant_id: api.getMerchantId(),
          store_id: store ? store.id : undefined,
          items,
          customer_name: (this.data.customerName || '').trim() || '小程序顾客',
          customer_phone: phone
        },
        { idempotencyKey: idemKey }
      )
      api.setMerchantStorage('customer_phone', phone)
      if (this.data.customerName) api.setMerchantStorage('customer_name', this.data.customerName)
      const prev = api.getMerchantStorage('orders', [])
      const created = Array.isArray(res.orders) ? res.orders : []
      api.setMerchantStorage('orders', [...created, ...prev])
      this.syncCart({})
      this.setData({ showCheckoutModal: false, submitting: false, pendingCheckoutSig: '', pendingCheckoutKey: '' })
      wx.showToast({ title: `已下单 ${created.length} 张券`, icon: 'success' })
      setTimeout(() => api.navigateSmart('/pages/orders/orders'), 400)
    } catch (e) {
      // 仅业务 4xx 错误清空幂等键；网络超时/5xx 保留同一幂等键，重试防重复出券扣库存
      const resetKey = e && e.statusCode && e.statusCode >= 400 && e.statusCode < 500
      this.setData({
        submitting: false,
        pendingCheckoutSig: resetKey ? '' : this.data.pendingCheckoutSig,
        pendingCheckoutKey: resetKey ? '' : this.data.pendingCheckoutKey
      })
    }
  }
})
