<template>
  <div class="h5-wrap">
    <div class="phone-frame">
      <div class="phone-header">
        <strong>{{ headerTitle }}</strong>
        <span class="badge badge-red">顾客端 H5 演示</span>
      </div>

      <!-- 1. 视频号团购顾客端 -->
      <div v-if="mode === 'group-buy'" class="phone-body stack">
        <div v-if="gbData" class="stack">
          <div class="card">
            <div class="card-title">{{ gbData.merchant_name }} · 在售团购套餐</div>
            <div v-for="p in gbData.products || []" :key="p.id" class="stat-card" style="margin-bottom: 8px">
              <div class="row" style="justify-content: space-between">
                <strong>{{ p.title }}</strong>
                <span class="mono" style="color: var(--brand-red); font-weight: 700">¥{{ (p.price_fen / 100).toFixed(2) }}</span>
              </div>
              <div class="field-hint">{{ p.content_desc }} · {{ p.usage_rules }}</div>
              <div class="row" style="margin-top: 8px">
                <input v-model="gbBuyer.promoter_code" class="input" style="flex: 1" placeholder="可选：达人推广码" />
                <button class="btn btn-primary btn-sm" @click="buyPackage(p)">立即模拟支付抢购</button>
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
              <button class="btn btn-sm btn-soft" @click="applyRefund">申请未使用退款</button>
            </div>
          </div>

          <div class="card" v-if="(gbData.booking_forms || []).length">
            <div class="card-title">到店服务预约</div>
            <div class="stack">
              <select v-model.number="bookingSubmit.form_id" class="select">
                <option v-for="f in gbData.booking_forms" :key="f.id" :value="f.id">{{ f.service_name }}</option>
              </select>
              <input v-model="bookingSubmit.customer_name" class="input" placeholder="您的称呼" />
              <input v-model="bookingSubmit.customer_phone" class="input" placeholder="联系手机号" />
              <input v-model="bookingSubmit.booking_date" class="input mono" placeholder="预约日期 YYYY-MM-DD" />
              <input v-model="bookingSubmit.time_slot" class="input mono" placeholder="预约时段 10:00-12:00" />
              <button class="btn btn-primary btn-sm" @click="submitBooking">确认预约</button>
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
            <button class="btn btn-primary btn-sm" style="margin-top: 8px" @click="claimQrCoupon(c.id)">参加活动并领券</button>
          </div>
          <div v-if="claimedQr" class="alert alert-info mono">
            领券成功！收银台核验凭证码：{{ claimedQr.claim_code }}
          </div>
        </div>
      </div>

      <!-- 3. NFC 碰一碰门店页 -->
      <div v-else-if="mode === 'nfc'" class="phone-body stack">
        <div v-if="nfcError" class="alert alert-red">{{ nfcError }}</div>
        <div v-else-if="nfcData" class="stack">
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
            <button class="btn btn-soft btn-sm" @click="drawNfcLottery">点击参加抽奖</button>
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

// Group-buy
const gbData = ref<any>(null)
const gbBuyer = reactive({ customer_name: '到店顾客', customer_phone: '13800138000', promoter_code: '' })
const createdOrder = ref<any>(null)
const bookingSubmit = reactive({ form_id: 0, customer_name: '林小姐', customer_phone: '13900139000', booking_date: '2027-01-01', time_slot: '10:00-12:00' })
const createdBooking = ref<any>(null)

// Store-QR
const qrData = ref<any>(null)
const claimedQr = ref<any>(null)

// NFC
const nfcData = ref<any>(null)
const nfcError = ref('')
const nfcShareText = ref('今天到店体验很棒，环境干净服务热情！')
const drawResult = ref('')

async function buyPackage(p: any) {
  try {
    const res = await api.post('/api/v1/customer/group-buy/orders', {
      merchant_id: Number(route.params.merchantId),
      product_id: p.id,
      quantity: 1,
      ...gbBuyer,
    }, { idempotencyKey: makeIdempotencyKey('cust_ord') })
    createdOrder.value = res
    pushToast('模拟支付成功，已生成电子核销券码', 'success')
  } catch (e: any) { pushToast(e.message || '下单失败', 'error') }
}

async function applyRefund() {
  if (!createdOrder.value) return
  try {
    await api.post(`/api/v1/customer/group-buy/orders/${createdOrder.value.order_no}/refund-apply`, { reason: '买错门店申请退单' })
    pushToast('售后退款申请已提交，该券已冻结不可核销', 'info')
  } catch (e: any) { pushToast(e.message || '申请失败', 'error') }
}

async function submitBooking() {
  try {
    createdBooking.value = await api.post('/api/v1/customer/group-buy/bookings', bookingSubmit, { idempotencyKey: makeIdempotencyKey('cust_bk') })
    pushToast('到店预约提交成功', 'success')
  } catch (e: any) { pushToast(e.message || '预约失败', 'error') }
}

async function claimQrCoupon(couponId: number) {
  try {
    claimedQr.value = await api.post(`/api/v1/customer/store-qr/${route.params.qrCode}/claim`, {
      coupon_id: couponId,
      customer_name: '扫码顾客',
    }, { idempotencyKey: makeIdempotencyKey('cust_qr') })
    pushToast('优惠券领取成功', 'success')
  } catch (e: any) { pushToast(e.message || '领券失败', 'error') }
}

async function submitNfcShare() {
  try {
    await api.post(`/api/v1/customer/nfc/${route.params.tagCode}/share`, { platform: 'xiaohongshu', content: nfcShareText.value })
    pushToast('已记录您的分享，谢谢支持！', 'success')
  } catch (e: any) { pushToast(e.message || '分享失败', 'error') }
}

async function drawNfcLottery() {
  try {
    const res = await api.post(`/api/v1/customer/nfc/${route.params.tagCode}/draw`, { customer_name: '碰一碰顾客' }, { idempotencyKey: makeIdempotencyKey('cust_draw') })
    drawResult.value = res.won ? `恭喜抽中「${res.prize_name}」！领奖码：${res.claim_code}` : '谢谢参与，欢迎下次光临！'
  } catch (e: any) { drawResult.value = e.message || '抽奖暂不可用' }
}

onMounted(async () => {
  try {
    if (mode.value === 'group-buy') {
      gbData.value = await api.get(`/api/v1/customer/group-buy/store/${route.params.merchantId}`)
      if (gbData.value?.booking_forms?.[0]) bookingSubmit.form_id = gbData.value.booking_forms[0].id
    } else if (mode.value === 'store-qr') {
      qrData.value = await api.get(`/api/v1/customer/store-qr/${route.params.qrCode}`)
    } else if (mode.value === 'nfc') {
      nfcData.value = await api.get(`/api/v1/customer/nfc/${route.params.tagCode}`)
      if (nfcData.value?.copywritings?.[0]?.content) nfcShareText.value = nfcData.value.copywritings[0].content
    }
  } catch (e: any) {
    nfcError.value = e.message || '该入口已失效或不存在'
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
