const api = require('../../utils/api')

Page({
  data: {
    loading: true,
    shopName: api.config.SHOP_NAME,
    theme: { primary_color: '#e11d48', bg_color: '#f6f7f9' },
    components: [],
    products: [],
    filteredProducts: [],
    coupons: [],
    reviews: [],
    primaryStore: null,
    keyword: ''
  },

  onLoad() {
    this.loadShop()
  },

  onPullDownRefresh() {
    this.loadShop().finally(() => wx.stopPullDownRefresh())
  },

  async loadShop() {
    this.setData({ loading: true })
    try {
      const data = await api.get(`/api/v1/customer/shop/${api.config.MERCHANT_ID}`)
      const products = (data.products || []).map((p) => ({
        ...p,
        cover_image_url: api.resolveUrl(p.cover_image_url),
        price_yuan: ((p.price_fen || 0) / 100).toFixed(2),
        orig_yuan: p.original_price_fen ? (p.original_price_fen / 100).toFixed(2) : ''
      }))
      const components = ((data.schema && data.schema.components) || []).map((c) => {
        if (c.type === 'banner' && c.props && Array.isArray(c.props.items)) {
          return {
            ...c,
            props: {
              ...c.props,
              items: c.props.items.map((it) => ({
                ...it,
                image_url: api.resolveUrl(it.image_url)
              }))
            }
          }
        }
        return c
      })
      if (data.shop_name) {
        wx.setNavigationBarTitle({ title: data.shop_name })
      }
      this.setData({
        loading: false,
        shopName: data.shop_name || api.config.SHOP_NAME,
        theme: data.theme || this.data.theme,
        components,
        products,
        filteredProducts: products,
        coupons: data.coupons || [],
        reviews: data.reviews || [],
        primaryStore: (data.stores && data.stores[0]) || null
      })
    } catch (e) {
      this.setData({ loading: false })
    }
  },

  onSearchInput(e) {
    const q = (e.detail.value || '').trim().toLowerCase()
    const list = q
      ? this.data.products.filter((p) => `${p.title} ${p.content_desc || ''}`.toLowerCase().includes(q))
      : this.data.products
    this.setData({ keyword: e.detail.value, filteredProducts: list })
  },

  onOpenProduct(e) {
    const id = e.currentTarget.dataset.id
    wx.navigateTo({ url: `/pages/product/product?id=${id}` })
  },

  onQuickNav(e) {
    const target = e.currentTarget.dataset.target
    if (target === 'booking') wx.switchTab({ url: '/pages/booking/booking' })
    else if (target === 'member') wx.switchTab({ url: '/pages/member/member' })
    else if (target === 'orders') wx.switchTab({ url: '/pages/orders/orders' })
    else wx.showToast({ title: '已定位热门团购区', icon: 'none' })
  },

  onGoTab(e) {
    wx.switchTab({ url: e.currentTarget.dataset.url })
  },

  onBannerTap() {
    if (this.data.products.length) {
      wx.navigateTo({ url: `/pages/product/product?id=${this.data.products[0].id}` })
    }
  },

  onCallStore() {
    const phone = this.data.primaryStore && this.data.primaryStore.phone
    if (!phone) return wx.showToast({ title: '门店暂未设置电话', icon: 'none' })
    wx.makePhoneCall({ phoneNumber: phone })
  },

  onNavStore() {
    const st = this.data.primaryStore
    if (!st) return
    wx.openLocation({
      latitude: Number(st.lat || 39.90923),
      longitude: Number(st.lng || 116.397428),
      name: st.name,
      address: st.address || st.name
    })
  },

  onClaimCoupon(e) {
    wx.showToast({ title: `已领取「${e.currentTarget.dataset.title}」`, icon: 'success' })
  }
})
