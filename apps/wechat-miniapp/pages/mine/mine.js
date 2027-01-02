const { navigateToStore } = require('../../utils/navigation')
const api = require('../../utils/api')

Page({
  data: {
    primaryColor: '#c62d33',
    shopName: api.config.SHOP_NAME,
    primaryStore: null,
    member: null,
    phoneInput: '',
    nicknameInput: '',
    memberCodeInput: '',
    loggingIn: false,
    rechargePackages: [],
    pointsItems: [],
    coupons: [],
    orderCount: 0,
    showCodeModal: false,
    showRechargeModal: false,
    showPointsModal: false,
    showCouponsModal: false,
    actionLoading: false,
    pendingRechargeSig: '',
    pendingRechargeKey: '',
    pendingRedeemSig: '',
    pendingRedeemKey: ''
  },

  onShow() {
    const savedOrders = api.getMerchantStorage('orders', [])
    const savedPhone = api.getMerchantStorage('customer_phone', '')
    const savedCode = api.getMerchantStorage('member_code', '')
    this.setData({
      orderCount: savedOrders.length,
      phoneInput: savedPhone,
      memberCodeInput: savedCode
    })
    this.loadShopAndMember()
  },

  onPullDownRefresh() {
    this.loadShopAndMember().finally(() => wx.stopPullDownRefresh())
  },

  async loadShopAndMember() {
    try {
      const data = await api.get(`/api/v1/customer/shop/${api.getMerchantId()}`)
      this.setData({
        shopName: data.shop_name || api.config.SHOP_NAME,
        primaryColor: (data.theme && data.theme.primary_color) || '#c62d33',
        primaryStore: (data.stores && data.stores[0]) || null,
        rechargePackages: data.recharge_packages || [],
        pointsItems: data.points_items || [],
        coupons: []
      })
      const coupons = await api.get('/api/v1/customer/group-buy/coupons', { merchant_id: api.getMerchantId() })
      this.setData({ coupons: coupons.items || [] })
      const savedPhone = api.getMerchantStorage('customer_phone', '')
      const savedCode = api.getMerchantStorage('member_code', '')
      if (savedPhone) {
        await this.identifyMember(savedPhone, api.getMerchantStorage('customer_name', ''), savedCode, true)
      } else {
        this.setData({ member: null })
      }
    } catch (e) {}
  },

  onPhoneInput(e) { this.setData({ phoneInput: e.detail.value }) },
  onNicknameInput(e) { this.setData({ nicknameInput: e.detail.value }) },
  onMemberCodeInput(e) { this.setData({ memberCodeInput: e.detail.value }) },

  async onBindMember() {
    if (this.data.loggingIn) return
    const phone = (this.data.phoneInput || '').trim()
    if (!/^1\d{10}$/.test(phone)) {
      return wx.showToast({ title: '请输入 11 位手机号', icon: 'none' })
    }
    await this.identifyMember(phone, (this.data.nicknameInput || '').trim(), (this.data.memberCodeInput || '').trim(), false)
  },

  async identifyMember(phone, nickname, memberCode, silent) {
    this.setData({ loggingIn: true })
    try {
      const res = await api.post('/api/v1/customer/group-buy/member/identify', {
        merchant_id: api.getMerchantId(),
        phone,
        nickname: nickname || undefined,
        member_code: memberCode || undefined
      })
      api.setMerchantStorage('customer_phone', phone)
      if (nickname) api.setMerchantStorage('customer_name', nickname)
      if (res.member_code) api.setMerchantStorage('member_code', res.member_code)
      const nextGrowth = Number(res.next_level_growth || 500)
      const curGrowth = Number(res.growth_value || 0)
      const progressPct = Math.min(100, Math.round((curGrowth / Math.max(nextGrowth, 1)) * 100))
      this.setData({
        loggingIn: false,
        member: {
          ...res,
          phone_raw: phone,
          balance_yuan: ((res.balance_fen || 0) / 100).toFixed(2),
          progress_pct: progressPct
        },
        rechargePackages: res.recharge_packages || this.data.rechargePackages,
        pointsItems: res.points_items || this.data.pointsItems
      })
      const coupons = await api.get('/api/v1/customer/group-buy/coupons', { merchant_id: api.getMerchantId() })
      this.setData({ coupons: coupons.items || [] })
      if (!silent) wx.showToast({ title: '会员身份已绑定', icon: 'success' })
    } catch (e) {
      this.setData({ loggingIn: false })
    }
  },

  async onLogoutMember() {
    try {
      await api.post('/api/v1/customer/group-buy/member/logout', { merchant_id: api.getMerchantId() })
    } catch (e) {}
    api.removeMerchantStorage('customer_phone')
    api.removeMerchantStorage('customer_name')
    api.removeMerchantStorage('member_code')
    for (const key of ['orders', 'bookings', 'cart', 'coupons']) api.removeMerchantStorage(key)
    this.setData({ member: null, phoneInput: '', nicknameInput: '', memberCodeInput: '', coupons: [], orderCount: 0, showCodeModal: false, showRechargeModal: false, showPointsModal: false, showCouponsModal: false })
    wx.showToast({ title: '已安全退出', icon: 'none' })
  },

  onOpenCode() {
    if (!this.data.member) return wx.showToast({ title: '请先绑定手机号', icon: 'none' })
    this.setData({ showCodeModal: true })
  },
  onCloseCode() { this.setData({ showCodeModal: false }) },

  onOpenRecharge() {
    if (!this.data.member) return wx.showToast({ title: '请先绑定会员手机号', icon: 'none' })
    this.setData({ showRechargeModal: true })
  },
  onCloseRecharge() { this.setData({ showRechargeModal: false }) },

  onOpenPoints() {
    if (!this.data.member) return wx.showToast({ title: '请先绑定会员手机号', icon: 'none' })
    this.setData({ showPointsModal: true })
  },
  onClosePoints() { this.setData({ showPointsModal: false }) },
  noop() {},
  onOpenCoupons() { this.setData({ showCouponsModal: true }) },
  onCloseCoupons() { this.setData({ showCouponsModal: false }) },
  onUseCoupon() { this.setData({ showCouponsModal: false }); api.navigateSmart('/pages/menu/menu') },

  async onDoRecharge(e) {
    if (this.data.actionLoading || !this.data.member) return
    const pkgId = Number(e.currentTarget.dataset.id)
    const m = this.data.member
    const sig = `${api.getMerchantId()}_${m.member_id}_${pkgId}`
    const idemKey = (this.data.pendingRechargeSig === sig && this.data.pendingRechargeKey)
      ? this.data.pendingRechargeKey
      : api.makeIdempotencyKey('recharge')
    this.setData({ actionLoading: true, pendingRechargeSig: sig, pendingRechargeKey: idemKey })
    try {
      await api.post(
        '/api/v1/customer/group-buy/recharge',
        {
          merchant_id: api.getMerchantId(),
          member_id: m.member_id,
          member_code: m.member_code,
          phone: m.phone_raw,
          package_id: pkgId
        },
        { idempotencyKey: idemKey }
      )
      wx.showToast({ title: '储值成功', icon: 'success' })
      this.setData({ showRechargeModal: false, actionLoading: false, pendingRechargeSig: '', pendingRechargeKey: '' })
      await this.identifyMember(m.phone_raw, m.nickname, m.member_code, true)
    } catch (err) {
      const resetKey = err && err.statusCode && err.statusCode >= 400 && err.statusCode < 500
      this.setData({
        actionLoading: false,
        pendingRechargeSig: resetKey ? '' : this.data.pendingRechargeSig,
        pendingRechargeKey: resetKey ? '' : this.data.pendingRechargeKey
      })
    }
  },

  async onRedeemItem(e) {
    if (this.data.actionLoading || !this.data.member) return
    const itemId = Number(e.currentTarget.dataset.id)
    const m = this.data.member
    const sig = `${api.getMerchantId()}_${m.member_id}_${itemId}`
    const idemKey = (this.data.pendingRedeemSig === sig && this.data.pendingRedeemKey)
      ? this.data.pendingRedeemKey
      : api.makeIdempotencyKey('redeem')
    this.setData({ actionLoading: true, pendingRedeemSig: sig, pendingRedeemKey: idemKey })
    try {
      await api.post(
        '/api/v1/customer/group-buy/points/redeem',
        {
          merchant_id: api.getMerchantId(),
          member_id: m.member_id,
          member_code: m.member_code,
          phone: m.phone_raw,
          campaign_id: itemId,
          quantity: 1
        },
        { idempotencyKey: idemKey }
      )
      wx.showToast({ title: '兑换成功', icon: 'success' })
      this.setData({ showPointsModal: false, actionLoading: false, pendingRedeemSig: '', pendingRedeemKey: '' })
      await this.identifyMember(m.phone_raw, m.nickname, m.member_code, true)
    } catch (err) {
      const resetKey = err && err.statusCode && err.statusCode >= 400 && err.statusCode < 500
      this.setData({
        actionLoading: false,
        pendingRedeemSig: resetKey ? '' : this.data.pendingRedeemSig,
        pendingRedeemKey: resetKey ? '' : this.data.pendingRedeemKey
      })
    }
  },

  onGoOrders() { api.navigateSmart('/pages/orders/orders') },
  onGoMenu() { api.navigateSmart('/pages/menu/menu') },
  onGoBooking() { api.navigateSmart('/pages/booking/booking') },

  onCallStore() {
    const phone = this.data.primaryStore && this.data.primaryStore.phone
    if (!phone) return wx.showToast({ title: '门店暂未设置电话', icon: 'none' })
    wx.makePhoneCall({ phoneNumber: phone })
  },

  onNavStore() { navigateToStore(this.data.primaryStore) }
})
