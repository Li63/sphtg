const api = require('../../utils/api')

Page({
  data: {
    pointsItems: [],
    memberId: '',
    phone: '',
    memberCode: ''
  },

  async onShow() {
    try {
      const data = await api.get(`/api/v1/customer/group-buy/store/${api.config.MERCHANT_ID}`)
      this.setData({ pointsItems: data.points_items || [] })
    } catch (e) {}
  },

  onMemberId(e) { this.setData({ memberId: e.detail.value }) },
  onPhone(e) { this.setData({ phone: e.detail.value }) },
  onCode(e) { this.setData({ memberCode: e.detail.value }) },

  async onRedeem(e) {
    const campaignId = e.currentTarget.dataset.id
    if (!this.data.memberId || !this.data.phone || !this.data.memberCode) {
      return wx.showToast({ title: '请填全会员ID/手机/兑换码', icon: 'none' })
    }
    try {
      const res = await api.post('/api/v1/customer/group-buy/points/redeem', {
        merchant_id: api.config.MERCHANT_ID,
        campaign_id: campaignId,
        member_id: Number(this.data.memberId),
        member_code: this.data.memberCode.trim(),
        phone: this.data.phone.trim(),
        quantity: 1
      }, { idempotencyKey: api.makeIdempotencyKey('wx_pts') })
      wx.showModal({ title: '兑换成功', content: `剩余积分：${res.remaining_points}`, showCancel: false })
      this.onShow()
    } catch (err) {}
  }
})
