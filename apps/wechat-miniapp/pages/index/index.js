const { navigateToStore } = require('../../utils/navigation')
const api = require('../../utils/api')

Page({
  data: {
    loading: true,
    shopName: api.config.SHOP_NAME,
    theme: { primary_color: '#c62d33', bg_color: '#f6f7f9' },
    components: [],
    products: [],
    filteredProducts: [],
    coupons: [],
    reviews: [],
    primaryStore: null,
    keyword: ''
  },

  onLoad(options) {
    if (options && options.merchant_id) {
      api.setActiveMerchantId(options.merchant_id)
    }
  },

  onShow() { return this.loadShop() },

  onPullDownRefresh() {
    this.loadShop().finally(() => wx.stopPullDownRefresh())
  },

  async loadShop() {
    this.setData({ loading: true })
    try {
      const data = await api.get(`/api/v1/customer/shop/${api.getMerchantId()}`)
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
    api.navigateSmart(`/pages/product/product?id=${id}`)
  },

  onQuickNav(e) {
    const target = e.currentTarget.dataset.target
    if (target === 'menu' || target === 'products') api.navigateSmart('/pages/menu/menu')
    else if (target === 'booking') api.navigateSmart('/pages/booking/booking')
    else if (target === 'member' || target === 'mine') api.navigateSmart('/pages/mine/mine')
    else if (target === 'orders') api.navigateSmart('/pages/orders/orders')
    else api.navigateSmart('/pages/menu/menu')
  },

  onGoTab(e) {
    api.navigateSmart(e.currentTarget.dataset.url)
  },

  onBannerTap() {
    api.navigateSmart('/pages/menu/menu')
  },

  onCallStore() {
    const phone = this.data.primaryStore && this.data.primaryStore.phone
    if (!phone) return wx.showToast({ title: '门店暂未设置电话', icon: 'none' })
    wx.makePhoneCall({ phoneNumber: phone })
  },

  onNavStore() { navigateToStore(this.data.primaryStore) },

  async onClaimCoupon(e) {
    if (this.claimingCoupon) return
    this.claimingCoupon = true
    try {
      const coupon = await api.post(`/api/v1/customer/group-buy/coupons/${e.currentTarget.dataset.id}/claim`, { merchant_id: api.getMerchantId() })
      const saved = api.getMerchantStorage('coupons', [])
      api.setMerchantStorage('coupons', [coupon, ...saved.filter(c => c.id !== coupon.id)])
      wx.showToast({ title: '领取成功，请到我的优惠券查看', icon: 'none' })
    } catch (e) {} finally { this.claimingCoupon = false }
  }
})
