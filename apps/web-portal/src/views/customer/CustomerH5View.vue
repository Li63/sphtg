<template>
  <div class="h5-wrap">
    <div class="phone-frame">
      <div class="phone-header">
        <strong>{{ headerTitle }}</strong>
        <span class="badge badge-red">顾客端 H5 演示</span>
      </div>

      <div v-if="pageError" class="phone-body">
        <div class="alert alert-red">{{ pageError }}</div>
      </div>

      <!-- 1. 视频号团购顾客端（按商家「店铺设计」实时动态渲染） -->
      <div v-else-if="mode === 'group-buy'" class="phone-body stack" :style="{ background: shopTheme.bg_color || 'var(--bg-page)' }">
        <div v-if="shopDesignBanner" class="card" :style="{ background: shopDesignBanner.bg || shopTheme.primary_color, color: '#fff', border: 'none' }">
          <span class="badge" style="background: rgba(255,255,255,0.22); color: #fff">{{ shopDesignBanner.tag || '视频号团购专享' }}</span>
          <div style="font-size: 18px; font-weight: 800; margin-top: 6px">{{ shopDesignBanner.title || shopDesignName || gbData?.merchant_name }}</div>
          <div style="font-size: 12px; opacity: 0.9; margin-top: 4px">{{ shopDesignBanner.subtitle || '小程序装修实时同步 · 随时退过期退' }}</div>
        </div>
        <div v-if="shopNoticeText" class="alert alert-info" style="margin: 0">📢 {{ shopNoticeText }}</div>
        <div v-if="gbData" class="stack">
          <div class="card stack">
            <div class="card-title">{{ shopDesignName || gbData.merchant_name }} · 在售团购套餐</div>
            <div class="row">
              <input v-model="gbBuyer.customer_name" class="input" style="flex: 1" placeholder="顾客姓名" />
              <input v-model="gbBuyer.customer_phone" class="input mono" style="flex: 1" placeholder="联系手机号" />
            </div>
            <div v-for="p in gbData.products || []" :key="p.id" class="stat-card" style="margin-bottom: 8px">
              <img v-if="p.cover_image_url" :src="p.cover_image_url" style="width: 100%; height: 140px; object-fit: cover; border-radius: 8px; margin-bottom: 8px" />
              <div class="row" style="justify-content: space-between">
                <strong>{{ p.title }}</strong>
                <span class="mono" :style="{ color: shopTheme.primary_color, fontWeight: 700 }">¥{{ (p.price_fen / 100).toFixed(2) }}</span>
              </div>
              <div class="field-hint">{{ p.content_desc }} · {{ p.usage_rules }}</div>
              <div v-if="(p.detail_images || []).length" class="stack" style="margin-top: 8px; gap: 6px">
                <div class="field-hint">商品详情图（来自 AI 电商详情页）：</div>
                <img v-for="(img, idx) in p.detail_images" :key="idx" :src="img" style="width: 100%; border-radius: 8px" />
              </div>
              <div class="row" style="margin-top: 8px">
                <input v-model="gbBuyer.promoter_code" class="input" style="flex: 1" placeholder="可选：达人推广码" />
                <button class="btn btn-primary btn-sm" :style="{ background: shopTheme.primary_color, borderColor: shopTheme.primary_color }" :disabled="submittingOrder" @click="buyPackage(p)">
                  {{ submittingOrder ? '下单中...' : '立即模拟支付抢购' }}
                </button>
              </div>
            </div>
          </div>

          <div v-if="createdOrder" class="card" style="border-left: 4px solid var(--success)">
            <div class="card-title">购买成功 · 电子核销凭证</div>
            <div class="mono">订单号：{{ createdOrder.order_no }}</div>
            <div class="mono" style="font-size: 16px; color: var(--brand-red); margin: 6px 0">
              团购券码：{{ createdOrder.voucher_code }}
            </div>
            <div class="field-hint">到店出示此券码给前台在「团购核销台」扫码核销；未使用可申请退款。</div>
            <div class="row" style="margin-top: 8px">
              <button class="btn btn-sm btn-soft" :disabled="submittingRefund" @click="applyRefund">申请未使用退款</button>
            </div>
          </div>

          <div class="card" v-if="(gbData.points_items || []).length">
            <div class="card-title">老客积分兑换专区</div>
            <div class="stack">
              <div class="row">
                <input v-model.number="redeemForm.member_id" type="number" min="1" class="input mono" style="width: 100px" placeholder="会员ID" />
                <input v-model="redeemForm.phone" class="input mono" style="flex: 1" placeholder="会员手机号" />
              </div>
              <input v-model="redeemForm.member_code" class="input mono" placeholder="会员完整兑换码（member_code）" />
              <div v-for="item in gbData.points_items" :key="item.id" class="stat-card">
                <div class="row" style="justify-content: space-between">
                  <strong>{{ item.title }}</strong>
                  <span class="badge badge-red mono">{{ item.points ?? item.config_json?.points ?? 50 }} 积分</span>
                </div>
                <div class="field-hint">剩余库存：{{ item.stock ?? item.config_json?.stock ?? 0 }}</div>
                <button class="btn btn-primary btn-sm" style="margin-top: 8px" :disabled="redeemingId === item.id" @click="redeemPointsItem(item)">
                  {{ redeemingId === item.id ? '兑换中...' : '立即积分兑换' }}
                </button>
              </div>
              <div v-if="redeemResult" class="alert alert-info">{{ redeemResult }}</div>
            </div>
          </div>

          <div class="card" v-if="(gbData.booking_forms || []).length">
            <div class="card-title">到店服务预约</div>
            <div class="stack">
              <select v-model.number="bookingSubmit.form_id" class="select" @change="syncBookingDefaults">
                <option v-for="f in gbData.booking_forms" :key="f.id" :value="f.id">{{ f.service_name }}</option>
              </select>
              <input v-model="bookingSubmit.customer_name" class="input" placeholder="您的称呼" />
              <input v-model="bookingSubmit.customer_phone" class="input mono" placeholder="联系手机号" />
              <input v-model="bookingSubmit.booking_date" class="input mono" placeholder="预约日期 YYYY-MM-DD" />
              <input v-model="bookingSubmit.time_slot" class="input mono" placeholder="预约时段 10:00-12:00" />
              <button class="btn btn-primary btn-sm" :disabled="submittingBooking" @click="submitBooking">
                {{ submittingBooking ? '提交中...' : '确认预约' }}
              </button>
              <div v-if="createdBooking" class="alert alert-info mono">
                预约成功！预约核销码：{{ createdBooking.booking_code }}（{{ createdBooking.booking_date }} {{ createdBooking.time_slot }}）
              </div>
            </div>
          </div>
        </div>
      </div>

      <!-- 2. 视频号爆店码扫码页 -->
      <div v-else-if="mode === 'store-qr'" class="phone-body stack">
        <div v-if="qrData" class="card stack">
          <div class="card-title">{{ qrData.shop?.name }} · 扫码优惠活动</div>
          <div class="field-hint">{{ qrData.shop?.address }}</div>
          <div v-for="c in qrData.coupons || []" :key="c.id" class="stat-card">
            <strong>{{ c.title }}</strong>
            <div class="field-hint">消费满 ¥{{ (c.min_spend_fen / 100).toFixed(2) }} 立减 ¥{{ (c.discount_fen / 100).toFixed(2) }}</div>
            <button class="btn btn-primary btn-sm" style="margin-top: 8px" :disabled="claimingCouponId === c.id" @click="claimQrCoupon(c.id)">
              {{ claimingCouponId === c.id ? '领券中...' : '参加活动并领券' }}
            </button>
          </div>
          <div v-if="claimedQr" class="alert alert-info mono">
            领券成功！收银台核验凭证码：{{ claimedQr.claim_code }}
          </div>
        </div>
      </div>

      <!-- 3. NFC 碰一碰门店页 -->
      <div v-else-if="mode === 'nfc'" class="phone-body stack">
        <div v-if="nfcData" class="stack">
          <div class="card">
            <div class="card-title">{{ nfcData.tag?.store_name }} · 碰一碰门店服务</div>
            <div class="field-hint">桌牌位置：{{ nfcData.tag?.location_label }} ｜ 访客 WiFi：{{ nfcData.tools?.wifi_ssid || '未配置' }}</div>
          </div>
          <div class="card stack">
            <div class="card-title">编辑您的真实体验分享</div>
            <textarea v-model="nfcShareText" class="textarea" rows="3"></textarea>
            <button class="btn btn-primary btn-sm" @click="submitNfcShare">确认分享记录（由本人确认）</button>
          </div>
          <div class="card stack">
            <div class="card-title">门店幸运抽奖</div>
            <button class="btn btn-soft btn-sm" :disabled="drawingLottery" @click="drawNfcLottery">
              {{ drawingLottery ? '抽奖中...' : '点击参加抽奖' }}
            </button>
            <div v-if="drawResult" class="alert alert-info">{{ drawResult }}</div>
          </div>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { useRoute } from 'vue-router'
import { api, makeIdempotencyKey } from '@/api/client'
import { pushToast } from '@/store/session'

const route = useRoute()
const mode = computed(() => String(route.meta.h5Mode || 'group-buy'))
const headerTitle = computed(() => mode.value === 'store-qr' ? '扫码门店优惠' : mode.value === 'nfc' ? '碰一碰门店服务' : '视频号团购商城')

function randomDemoPhone() {
  const tail = String(Math.floor(10000000 + Math.random() * 89999999))
  return `138${tail}`
}

function nextDateStr(offsetDays = 1) {
  const d = new Date(Date.now() + offsetDays * 86400000)
  return d.toISOString().slice(0, 10)
}

const pageError = ref('')
const shopDesign = ref<any>(null)
const shopTheme = computed(() => shopDesign.value?.theme || { primary_color: '#e11d48', bg_color: '#f6f7f9' })
const shopDesignName = computed(() => shopDesign.value?.shop_name || '')
const shopDesignBanner = computed(() => {
  const comps = shopDesign.value?.schema?.components || []
  const b = comps.find((c: any) => c.type === 'banner' && c.visible !== false)
  return b?.props?.items?.[0] || null
})
const shopNoticeText = computed(() => {
  const comps = shopDesign.value?.schema?.components || []
  const n = comps.find((c: any) => c.type === 'notice' && c.visible !== false)
  return n?.props?.text || ''
})

// Group-buy
const gbData = ref<any>(null)
const gbBuyer = reactive({ customer_name: '到店顾客', customer_phone: randomDemoPhone(), promoter_code: '' })
const createdOrder = ref<any>(null)
const submittingOrder = ref(false)
const submittingRefund = ref(false)
const pendingOrderKey = ref('')
const bookingSubmit = reactive({ form_id: 0, customer_name: '林小姐', customer_phone: randomDemoPhone(), booking_date: nextDateStr(1), time_slot: '10:00-12:00' })
const createdBooking = ref<any>(null)
const submittingBooking = ref(false)
const redeemForm = reactive({ member_id: 1, phone: '', member_code: '' })
const redeemingId = ref<number | null>(null)
const redeemResult = ref('')

// Store-QR
const qrData = ref<any>(null)
const claimedQr = ref<any>(null)
const claimingCouponId = ref<number | null>(null)

// NFC
const nfcData = ref<any>(null)
const nfcShareText = ref('今天到店体验很棒，环境干净服务热情！')
const drawResult = ref('')
const drawingLottery = ref(false)

function syncBookingDefaults() {
  const form = (gbData.value?.booking_forms || []).find((f: any) => f.id === bookingSubmit.form_id)
  if (form?.available_dates?.[0]) bookingSubmit.booking_date = form.available_dates[0]
  if (form?.time_slots?.[0]?.slot) bookingSubmit.time_slot = form.time_slots[0].slot
}

async function buyPackage(p: any) {
  if (submittingOrder.value) return
  if (!gbBuyer.customer_phone.trim()) return pushToast('请填写联系手机号', 'warn')
  submittingOrder.value = true
  const idemKey = pendingOrderKey.value || makeIdempotencyKey('cust_ord')
  pendingOrderKey.value = idemKey
  try {
    const res = await api.post('/api/v1/customer/group-buy/orders', {
      merchant_id: Number(route.params.merchantId),
      product_id: p.id,
      quantity: 1,
      ...gbBuyer,
    }, { idempotencyKey: idemKey })
    createdOrder.value = res
    pendingOrderKey.value = ''
    pushToast('模拟支付成功，已生成电子核销券码', 'success')
  } catch (e: any) {
    pendingOrderKey.value = ''
    pushToast(e.message || '下单失败', 'error')
  } finally {
    submittingOrder.value = false
  }
}

async function applyRefund() {
  if (!createdOrder.value || submittingRefund.value) return
  submittingRefund.value = true
  try {
    await api.post(`/api/v1/customer/group-buy/orders/${createdOrder.value.order_no}/refund-apply`, { reason: '买错门店申请退单' })
    pushToast('售后退款申请已提交，该券已冻结不可核销', 'info')
  } catch (e: any) { pushToast(e.message || '申请失败', 'error') } finally { submittingRefund.value = false }
}

async function redeemPointsItem(item: any) {
  if (redeemingId.value !== null) return
  const phone = redeemForm.phone.trim() || gbBuyer.customer_phone.trim()
  if (!redeemForm.member_id || !phone || !redeemForm.member_code.trim()) {
    return pushToast('请填写会员 ID、手机号及完整会员兑换码', 'warn')
  }
  redeemingId.value = item.id
  try {
    const res = await api.post('/api/v1/customer/group-buy/points/redeem', {
      merchant_id: Number(route.params.merchantId),
      campaign_id: item.campaign_id || item.id,
      member_id: Number(redeemForm.member_id),
      member_code: redeemForm.member_code.trim(),
      phone,
      quantity: 1,
    }, { idempotencyKey: makeIdempotencyKey('cust_pts') })
    redeemResult.value = `兑换成功！「${item.title}」，剩余积分：${res.remaining_points ?? '-'}`
    pushToast('积分兑换成功', 'success')
  } catch (e: any) {
    pushToast(e.message || '积分兑换失败', 'error')
  } finally {
    redeemingId.value = null
  }
}

async function submitBooking() {
  if (submittingBooking.value) return
  submittingBooking.value = true
  try {
    createdBooking.value = await api.post('/api/v1/customer/group-buy/bookings', bookingSubmit, { idempotencyKey: makeIdempotencyKey('cust_bk') })
    pushToast('到店预约提交成功', 'success')
  } catch (e: any) { pushToast(e.message || '预约失败', 'error') } finally { submittingBooking.value = false }
}

async function claimQrCoupon(couponId: number) {
  if (claimingCouponId.value !== null) return
  claimingCouponId.value = couponId
  try {
    claimedQr.value = await api.post(`/api/v1/customer/store-qr/${route.params.qrCode}/claim`, {
      coupon_id: couponId,
      customer_name: '扫码顾客',
    }, { idempotencyKey: makeIdempotencyKey('cust_qr') })
    pushToast('优惠券领取成功', 'success')
  } catch (e: any) { pushToast(e.message || '领券失败', 'error') } finally { claimingCouponId.value = null }
}

async function submitNfcShare() {
  try {
    await api.post(`/api/v1/customer/nfc/${route.params.tagCode}/share`, { platform: 'xiaohongshu', content: nfcShareText.value })
    pushToast('已记录您的分享，谢谢支持！', 'success')
  } catch (e: any) { pushToast(e.message || '分享失败', 'error') }
}

async function drawNfcLottery() {
  if (drawingLottery.value) return
  drawingLottery.value = true
  try {
    const res = await api.post(`/api/v1/customer/nfc/${route.params.tagCode}/draw`, { customer_name: '碰一碰顾客' }, { idempotencyKey: makeIdempotencyKey('cust_draw') })
    drawResult.value = res.won ? `恭喜抽中「${res.prize_name}」！领奖码：${res.claim_code}` : '谢谢参与，欢迎下次光临！'
  } catch (e: any) { drawResult.value = e.message || '抽奖暂不可用' } finally { drawingLottery.value = false }
}

onMounted(async () => {
  try {
    if (mode.value === 'group-buy') {
      const [gb, shop] = await Promise.all([
        api.get(`/api/v1/customer/group-buy/store/${route.params.merchantId}`),
        api.get(`/api/v1/customer/shop/${route.params.merchantId}`).catch(() => null),
      ])
      shopDesign.value = shop
      gbData.value = shop?.products?.length ? { ...gb, products: shop.products } : gb
      if (gbData.value?.booking_forms?.[0]) {
        bookingSubmit.form_id = gbData.value.booking_forms[0].id
        syncBookingDefaults()
      }
    } else if (mode.value === 'store-qr') {
      qrData.value = await api.get(`/api/v1/customer/store-qr/${route.params.qrCode}`)
    } else if (mode.value === 'nfc') {
      nfcData.value = await api.get(`/api/v1/customer/nfc/${route.params.tagCode}`)
      if (nfcData.value?.copywritings?.[0]?.content) nfcShareText.value = nfcData.value.copywritings[0].content
    }
  } catch (e: any) {
    pageError.value = e.message || '该入口已失效或不存在'
  }
})
</script>

<style scoped>
.h5-wrap {
  min-height: 100vh;
  background: #e5e7eb;
  display: flex;
  justify-content: center;
  padding: 20px 12px;
}
.phone-frame {
  width: 100%;
  max-width: 430px;
  background: var(--bg-page);
  border-radius: 20px;
  box-shadow: var(--shadow-md);
  overflow: hidden;
  border: 1px solid var(--border-color);
  align-self: flex-start;
}
.phone-header {
  background: var(--bg-card);
  padding: 14px 16px;
  border-bottom: 1px solid var(--border-color);
  display: flex;
  align-items: center;
  justify-content: space-between;
}
.phone-body {
  padding: 14px;
}
</style>
