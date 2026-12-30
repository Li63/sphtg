<template>
  <div class="stack">
    <div class="page-header">
      <div>
        <h2>视频号爆店码工作台</h2>
        <div class="page-subtitle">门店桌贴码、满减优惠券、收银防重核验、收款订单与参与记录（仅授权使用，无算力计价行，支付通道由商家自主维护）</div>
      </div>
      <button class="btn btn-sm" @click="loadAll">刷新数据</button>
    </div>

    <div class="grid-4" v-if="overview">
      <div class="stat-card"><div class="stat-label">扫码参与人次</div><div class="stat-value mono">{{ overview.participant_count ?? 0 }}</div></div>
      <div class="stat-card"><div class="stat-label">已领优惠券</div><div class="stat-value mono">{{ overview.claimed_count ?? 0 }}</div></div>
      <div class="stat-card"><div class="stat-label">已核销笔数</div><div class="stat-value mono">{{ overview.verified_count ?? 0 }}</div></div>
      <div class="stat-card"><div class="stat-label">收款订单实收</div><div class="stat-value mono" style="color: var(--brand-red)">¥{{ ((overview.total_revenue_fen || 0) / 100).toFixed(2) }}</div></div>
    </div>

    <div class="tabs-bar">
      <button class="tab-btn" :class="{ active: tab === 'shops' }" @click="tab = 'shops'">1. 门店与爆店码</button>
      <button class="tab-btn" :class="{ active: tab === 'coupons' }" @click="tab = 'coupons'">2. 优惠券与活动弹窗</button>
      <button class="tab-btn" :class="{ active: tab === 'verify' }" @click="tab = 'verify'">3. 收银核验与参与记录</button>
      <button class="tab-btn" :class="{ active: tab === 'channel' }" @click="tab = 'channel'">4. 小程序/服务商/短信配置</button>
    </div>

    <div v-if="tab === 'shops'" class="grid-2">
      <div class="card stack">
        <div class="card-title">新增门店爆店码</div>
        <div class="form-grid">
          <div class="form-field"><label>门店名称</label><input v-model="shopForm.name" class="input" placeholder="如：拾光咖啡·朝阳店" /></div>
          <div class="form-field"><label>经营主体</label><input v-model="shopForm.entity_name" class="input" placeholder="营业执照名称" /></div>
          <div class="form-field full"><label>门店地址</label><input v-model="shopForm.address" class="input" /></div>
        </div>
        <button class="btn btn-primary btn-sm" @click="createShop">生成门店爆店码</button>
      </div>
      <div class="card stack">
        <div class="card-title">已开通门店爆店码</div>
        <div class="table-wrap">
          <table class="data-table">
            <thead><tr><th>门店</th><th>入驻状态</th><th>爆店码</th><th>顾客试扫</th></tr></thead>
            <tbody>
              <tr v-for="s in shops" :key="s.id">
                <td><strong>{{ s.name }}</strong><div class="field-hint">{{ s.address }}</div></td>
                <td><span class="badge badge-green">{{ s.audit_status || 'approved' }}</span></td>
                <td class="mono">{{ s.qr_code }}</td>
                <td><a class="btn btn-sm btn-soft" :href="`/#/c/store-qr/${s.qr_code}`" target="_blank">模拟顾客扫码</a></td>
              </tr>
              <tr v-if="!shops.length"><td colspan="4" class="empty-state">暂无爆店码门店</td></tr>
            </tbody>
          </table>
        </div>
      </div>
    </div>

    <div v-if="tab === 'coupons'" class="grid-2">
      <div class="card stack">
        <div class="card-title">配置扫码满减优惠券</div>
        <div class="form-grid">
          <div class="form-field full"><label>优惠券名称</label><input v-model="couponForm.title" class="input" placeholder="如：扫码满50立减10元晚餐券" /></div>
          <div class="form-field"><label>消费满（元）</label><input v-model="couponMinYuan" class="input mono" /></div>
          <div class="form-field"><label>立减（元）</label><input v-model="couponOffYuan" class="input mono" /></div>
          <div class="form-field"><label>有效天数</label><input v-model.number="couponForm.valid_days" type="number" class="input mono" /></div>
        </div>
        <button class="btn btn-primary btn-sm" @click="createCoupon">保存优惠券</button>
      </div>
      <div class="card stack">
        <div class="card-title">活动优惠券清单</div>
        <div class="table-wrap">
          <table class="data-table">
            <thead><tr><th>名称</th><th>门槛 / 立减</th><th>有效天数</th></tr></thead>
            <tbody>
              <tr v-for="c in coupons" :key="c.id">
                <td><strong>{{ c.title }}</strong></td>
                <td class="mono">满 ¥{{ (c.min_spend_fen / 100).toFixed(2) }} 减 ¥{{ (c.discount_fen / 100).toFixed(2) }}</td>
                <td class="mono">{{ c.valid_days }} 天</td>
              </tr>
            </tbody>
          </table>
        </div>
      </div>
    </div>

    <div v-if="tab === 'verify'" class="stack">
      <div class="card stack">
        <div class="card-title">收银台优惠资格核验（支持先查资格不扣减，确认抵扣防重）</div>
        <div class="row">
          <select v-model.number="verifyForm.store_id" class="select" style="width: 180px">
            <option v-for="s in shops" :key="s.id" :value="s.id">{{ s.name }}</option>
          </select>
          <input v-model="verifyForm.claim_code" class="input mono" style="width: 240px" placeholder="顾客出示的领券凭证码" />
          <input v-model="verifyOrderYuan" class="input mono" style="width: 140px" placeholder="本单消费元" />
          <button class="btn" @click="runVerify(true)">检查资格（不扣减）</button>
          <button class="btn btn-primary" @click="runVerify(false)">确认抵扣核销</button>
        </div>
        <div v-if="verifyResult" class="alert alert-info">{{ verifyResult }}</div>
      </div>

      <div class="card">
        <div class="card-title">扫码参与用户记录</div>
        <div class="table-wrap">
          <table class="data-table">
            <thead><tr><th>顾客</th><th>凭证码</th><th>状态</th><th>参与时间</th></tr></thead>
            <tbody>
              <tr v-for="p in participants" :key="p.id">
                <td>{{ p.customer_name || '到店顾客' }}</td>
                <td class="mono">{{ p.claim_code }}</td>
                <td><span class="badge" :class="p.status === 'verified' ? 'badge-green' : 'badge-blue'">{{ p.status }}</span></td>
                <td class="mono">{{ String(p.created_at || '').slice(0, 19).replace('T', ' ') }}</td>
              </tr>
              <tr v-if="!participants.length"><td colspan="4" class="empty-state">暂无参与记录</td></tr>
            </tbody>
          </table>
        </div>
      </div>
    </div>

    <div v-if="tab === 'channel'" class="card stack">
      <div class="card-title">
        <span>小程序、微信服务商与短信渠道配置（密钥脱敏）</span>
        <button class="btn btn-primary btn-sm" @click="saveChannel">保存渠道配置</button>
      </div>
      <div class="form-grid">
        <div class="form-field"><label>小程序 AppID</label><input v-model="channel.miniapp_appid" class="input mono" /></div>
        <div class="form-field"><label>微信服务商商户号</label><input v-model="channel.sp_mchid" class="input mono" /></div>
        <div class="form-field"><label>门店收款商户号</label><input v-model="channel.sub_mchid" class="input mono" /></div>
        <div class="form-field"><label>短信签名与模板</label><input v-model="channel.sms_sign" class="input" /></div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { api, makeIdempotencyKey } from '@/api/client'
import { pushToast } from '@/store/session'

const tab = ref<'shops' | 'coupons' | 'verify' | 'channel'>('shops')
const overview = ref<any>(null)
const shops = ref<any[]>([])
const coupons = ref<any[]>([])
const participants = ref<any[]>([])
const channel = reactive<any>({ miniapp_appid: '', sp_mchid: '', sub_mchid: '', sms_sign: '' })

const shopForm = reactive({ name: '', entity_name: '', address: '' })
const couponForm = reactive({ title: '', valid_days: 7 })
const couponMinYuan = ref('50.00')
const couponOffYuan = ref('10.00')
const verifyForm = reactive({ claim_code: '', store_id: 0 })
const verifyOrderYuan = ref('68.00')
const verifyResult = ref('')

async function createShop() {
  if (!shopForm.name.trim()) return
  await api.post('/api/v1/merchant/store-qr/shops', shopForm)
  pushToast('门店爆店码已生成', 'success')
  shopForm.name = ''
  await loadAll()
}

async function createCoupon() {
  if (!couponForm.title.trim()) return
  await api.post('/api/v1/merchant/store-qr/coupons', {
    title: couponForm.title,
    min_spend_fen: Math.round(Number(couponMinYuan.value) * 100),
    discount_fen: Math.round(Number(couponOffYuan.value) * 100),
    valid_days: couponForm.valid_days,
  })
  pushToast('满减优惠券已保存', 'success')
  couponForm.title = ''
  await loadAll()
}

async function runVerify(dryRun: boolean) {
  try {
    const res = await api.post('/api/v1/merchant/store-qr/verify-discount', {
      claim_code: verifyForm.claim_code.trim(),
      order_amount_fen: Math.round(Number(verifyOrderYuan.value) * 100),
      store_id: verifyForm.store_id || shops.value[0]?.id || 1,
      dry_run: dryRun,
    }, { idempotencyKey: makeIdempotencyKey('sqr_v') })
    verifyResult.value = dryRun
      ? `资格检查通过：可抵扣 ¥${((res.discount_fen || 0) / 100).toFixed(2)}，实付 ¥${((res.payable_fen || 0) / 100).toFixed(2)}（尚未扣减）`
      : `核销抵扣成功：已抵扣 ¥${((res.discount_fen || 0) / 100).toFixed(2)}，重复出示将被拦截`
    if (!dryRun) await loadAll()
  } catch (e: any) {
    verifyResult.value = `核验未通过：${e.message}`
  }
}

async function saveChannel() {
  await api.put('/api/v1/merchant/store-qr/channel-config', channel)
  pushToast('渠道配置已保存', 'success')
}

async function loadAll() {
  try {
    const [ov, sh, cp, pt, ch] = await Promise.all([
      api.get('/api/v1/merchant/store-qr/overview'),
      api.get('/api/v1/merchant/store-qr/shops'),
      api.get('/api/v1/merchant/store-qr/coupons'),
      api.get('/api/v1/merchant/store-qr/participants'),
      api.get('/api/v1/merchant/store-qr/channel-config'),
    ])
    overview.value = ov
    shops.value = Array.isArray(sh) ? sh : sh?.items || []
    coupons.value = Array.isArray(cp) ? cp : cp?.items || []
    participants.value = Array.isArray(pt) ? pt : pt?.items || []
    Object.assign(channel, ch || {})
  } catch (e: any) {
    pushToast(e.message || '加载视频号爆店码失败', 'error')
  }
}

onMounted(loadAll)
</script>
