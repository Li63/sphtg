const api = require('../../utils/api')
const { navigateToStore } = require('../../utils/navigation')

Page({
  data: {
    forms: [],
    stores: [],
    formNames: [],
    formIdx: 0,
    dates: [],
    dateIdx: 0,
    slots: [],
    slotIdx: 0,
    customerName: '预约顾客',
    customerPhone: '',
    submitting: false,
    result: null,
    bookings: [],
    pendingKey: '',
    pendingSig: ''
  },

  async onShow() {
    try {
      const data = await api.get(`/api/v1/customer/shop/${api.getMerchantId()}`)
      const forms = data.booking_forms || []
      this.setData({
        customerPhone: api.getMerchantStorage('customer_phone', ''),
        forms,
        stores: data.stores || [],
        formNames: forms.map((f) => f.service_name)
      })
      this.syncOptions(0)
      const saved = api.getMerchantStorage('bookings', [])
      const bookings = await Promise.all(saved.map(async booking => {
        try { return await api.get(`/api/v1/customer/group-buy/bookings/${booking.booking_no}`, { merchant_id: api.getMerchantId() }) }
        catch { return booking }
      }))
      this.setData({ bookings })
    } catch (e) {}
  },

  syncOptions(idx) {
    const f = this.data.forms[idx]
    if (!f) return
    this.setData({
      formIdx: idx,
      dates: f.available_dates || [],
      dateIdx: 0,
      slots: ((f.slots_by_date || {})[(f.available_dates || [])[0]] || f.time_slots || []).filter(s => (s.remaining === undefined ? s.capacity : s.remaining) > 0).map((s) => s.slot),
      slotIdx: 0
    })
  },

  onPickForm(e) { this.syncOptions(Number(e.detail.value)) },
  onPickDate(e) {
    const dateIdx = Number(e.detail.value), form = this.data.forms[this.data.formIdx]
    const slots = ((form.slots_by_date || {})[this.data.dates[dateIdx]] || form.time_slots || []).filter(s => (s.remaining === undefined ? s.capacity : s.remaining) > 0).map(s => s.slot)
    this.setData({ dateIdx, slots, slotIdx: 0 })
  },
  onPickSlot(e) { this.setData({ slotIdx: Number(e.detail.value) }) },
  onName(e) { this.setData({ customerName: e.detail.value }) },
  onPhone(e) { this.setData({ customerPhone: e.detail.value }) },

  onNavStore(e) {
    const id = Number(e.currentTarget.dataset.storeId) || (this.data.forms[this.data.formIdx] || {}).store_id
    navigateToStore(this.data.stores.find(s => s.id === id))
  },

  async onSubmit() {
    const f = this.data.forms[this.data.formIdx]
    if (!f || this.data.submitting) return
    if (!/^1\d{10}$/.test(this.data.customerPhone.trim())) return wx.showToast({ title: '请填写11位手机号', icon: 'none' })
    if (!this.data.slots.length) return wx.showToast({ title: '该日期暂无可约时段', icon: 'none' })
    const sig = JSON.stringify([f.id, this.data.dates[this.data.dateIdx], this.data.slots[this.data.slotIdx], this.data.customerPhone.trim()])
    const key = sig === this.data.pendingSig && this.data.pendingKey || api.makeIdempotencyKey('wx_bk')
    this.setData({ submitting: true, pendingSig: sig, pendingKey: key })
    try {
      const res = await api.post('/api/v1/customer/group-buy/bookings', {
        merchant_id: api.getMerchantId(),
        form_id: f.id,
        customer_name: this.data.customerName || '预约顾客',
        customer_phone: this.data.customerPhone.trim(),
        booking_date: this.data.dates[this.data.dateIdx],
        time_slot: this.data.slots[this.data.slotIdx]
      }, { idempotencyKey: key })
      const bookings = [res, ...this.data.bookings.filter(b => b.booking_no !== res.booking_no)]
      api.setMerchantStorage('bookings', bookings)
      this.setData({ result: res, bookings, pendingKey: '', pendingSig: '' })
      wx.showToast({ title: '预约成功', icon: 'success' })
    } catch (e) {
      if (e.statusCode >= 400 && e.statusCode < 500) this.setData({ pendingKey: '', pendingSig: '' })
    } finally {
      this.setData({ submitting: false })
    }
  }
})
