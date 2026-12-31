const api = require('../../utils/api')

Page({
  data: {
    forms: [],
    formNames: [],
    formIdx: 0,
    dates: [],
    dateIdx: 0,
    slots: [],
    slotIdx: 0,
    customerName: '预约顾客',
    customerPhone: '',
    submitting: false,
    result: null
  },

  async onShow() {
    try {
      const data = await api.get(`/api/v1/customer/shop/${api.config.MERCHANT_ID}`)
      const forms = data.booking_forms || []
      this.setData({
        forms,
        formNames: forms.map((f) => f.service_name)
      })
      this.syncOptions(0)
    } catch (e) {}
  },

  syncOptions(idx) {
    const f = this.data.forms[idx]
    if (!f) return
    this.setData({
      formIdx: idx,
      dates: f.available_dates || [],
      dateIdx: 0,
      slots: (f.time_slots || []).map((s) => s.slot),
      slotIdx: 0
    })
  },

  onPickForm(e) { this.syncOptions(Number(e.detail.value)) },
  onPickDate(e) { this.setData({ dateIdx: Number(e.detail.value) }) },
  onPickSlot(e) { this.setData({ slotIdx: Number(e.detail.value) }) },
  onName(e) { this.setData({ customerName: e.detail.value }) },
  onPhone(e) { this.setData({ customerPhone: e.detail.value }) },

  async onSubmit() {
    const f = this.data.forms[this.data.formIdx]
    if (!f || this.data.submitting) return
    if (!this.data.customerPhone.trim()) return wx.showToast({ title: '请填写手机号', icon: 'none' })
    this.setData({ submitting: true })
    try {
      const res = await api.post('/api/v1/customer/group-buy/bookings', {
        form_id: f.id,
        customer_name: this.data.customerName || '预约顾客',
        customer_phone: this.data.customerPhone.trim(),
        booking_date: this.data.dates[this.data.dateIdx],
        time_slot: this.data.slots[this.data.slotIdx]
      }, { idempotencyKey: api.makeIdempotencyKey('wx_bk') })
      this.setData({ result: res })
      wx.showToast({ title: '预约成功', icon: 'success' })
    } finally {
      this.setData({ submitting: false })
    }
  }
})
