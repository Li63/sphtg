<template>
  <div class="stack">
    <div class="page-header">
      <div>
        <h2>朋友圈广告投放系统</h2>
        <div class="page-subtitle">腾讯广告账户授权、人群包（自动剔除营销撤权用户）、营销单元、新版广告与预算超限复核审批（预览算力与媒体现金严格分账）</div>
      </div>
      <button class="btn btn-sm" @click="loadAll">刷新数据</button>
    </div>

    <div class="tabs-bar">
      <button class="tab-btn" :class="{ active: tab === 'ads' }" @click="tab = 'ads'">1. 新版广告与预算复核</button>
      <button class="tab-btn" :class="{ active: tab === 'setup' }" @click="tab = 'setup'">2. 广告账户、应用与人群</button>
      <button class="tab-btn" :class="{ active: tab === 'exec' }" @click="tab = 'exec'">3. 执行记录与投放数据</button>
    </div>

    <div v-if="tab === 'ads'" class="grid-2">
      <div class="card stack">
        <div class="card-title">创建新版广告（单日预算超过 ¥1000 自动进入负责人审批）</div>
        <div class="form-grid">
          <div class="form-field full"><label>广告名称</label><input v-model="adForm.title" class="input" placeholder="如：城东展厅隔音窗免费量尺预约" /></div>
          <div class="form-field"><label>广告预算（元，媒体现金）</label><input v-model="adBudgetYuan" class="input mono" /></div>
          <div class="form-field">
            <label>快捷选择自家团购店铺 / 套餐落地页</label>
            <select class="select" @change="pickLandingPage(($event.target as HTMLSelectElement).value)">
              <option value="">-- 手动填写或快捷选择 --</option>
              <option :value="`/c/group-buy/${currentMerchantId()}`">自家视频号团购小程序店铺首页</option>
              <option v-for="p in gbProducts" :key="p.id" :value="`/c/group-buy/${currentMerchantId()}?product_id=${p.id}`">
                团购套餐：{{ p.title }} (¥{{ (p.price_fen / 100).toFixed(2) }})
              </option>
            </select>
          </div>
          <div class="form-field full"><label>落地页路径</label><input v-model="adForm.landing_page" class="input mono" placeholder="/c/group-buy/1" /></div>
          <div class="form-field full"><label>广告文案（优惠承诺须与落地页一致）</label><textarea v-model="adForm.ad_copy" class="textarea" rows="2"></textarea></div>
        </div>
        <button class="btn btn-primary btn-sm" @click="createAd">提交广告计划</button>
      </div>

      <div class="card stack">
        <div class="card-title">广告列表与预算复核审批</div>
        <div class="table-wrap">
          <table class="data-table">
            <thead><tr><th>广告名称</th><th>媒体预算</th><th>状态</th><th>操作</th></tr></thead>
            <tbody>
              <tr v-for="ad in ads" :key="ad.id">
                <td><strong>{{ ad.title }}</strong><div class="field-hint">{{ ad.ad_copy }}</div></td>
                <td class="mono">¥{{ ((ad.budget_fen || 0) / 100).toFixed(2) }}</td>
                <td>
                  <span class="badge" :class="ad.status === 'approved' ? 'badge-green' : ad.status === 'pending_approval' ? 'badge-amber' : 'badge-red'">
                    {{ ad.status }}
                  </span>
                </td>
                <td>
                  <div class="row">
                    <button v-if="ad.status === 'pending_approval'" class="btn btn-sm btn-primary" @click="approveAd(ad.id)">批准预算</button>
                    <button v-if="ad.status === 'pending_approval'" class="btn btn-sm btn-soft" @click="rejectAd(ad.id)">退回</button>
                    <button class="btn btn-sm" @click="previewWechat(ad.id)">微信预览(扣算力)</button>
                  </div>
                </td>
              </tr>
              <tr v-if="!ads.length"><td colspan="4" class="empty-state">暂无广告计划</td></tr>
            </tbody>
          </table>
        </div>
      </div>
    </div>

    <div v-if="tab === 'setup'" class="grid-2">
      <div class="card stack">
        <div class="card-title">腾讯广告账户授权（微信 / QQ）</div>
        <div class="row">
          <select v-model="accForm.auth_type" class="select" style="width: 110px"><option value="wechat">微信</option><option value="qq">QQ</option></select>
          <input v-model="accForm.remark" class="input" style="flex: 1" placeholder="门店备注名，如：城东展厅主账户" />
          <button class="btn btn-primary btn-sm" @click="createAccount">新增授权账户</button>
        </div>
        <div class="table-wrap">
          <table class="data-table">
            <thead><tr><th>备注名</th><th>授权类型</th><th>状态</th></tr></thead>
            <tbody>
              <tr v-for="a in accounts" :key="a.id">
                <td><strong>{{ a.remark }}</strong></td>
                <td><span class="badge badge-blue">{{ a.auth_type }}</span></td>
                <td><span class="badge badge-green">{{ a.status }}</span></td>
              </tr>
            </tbody>
          </table>
        </div>
      </div>

      <div class="card stack">
        <div class="card-title">投放人群包（已自动剔除 CRM 营销撤权客户）</div>
        <div class="row">
          <input v-model="audForm.name" class="input" style="flex: 1" placeholder="人群包名称，如：同城3公里装修人群" />
          <input v-model="audForm.region" class="input" style="width: 140px" placeholder="覆盖城市" />
          <button class="btn btn-primary btn-sm" @click="createAudience">新建人群</button>
        </div>
        <div class="table-wrap">
          <table class="data-table">
            <thead><tr><th>人群名称</th><th>腾讯人群 ID / 加密类型</th><th>覆盖地域</th><th>有效号码 / 排撤权</th></tr></thead>
            <tbody>
              <tr v-for="u in audiences" :key="u.id">
                <td><strong>{{ u.name }}</strong></td>
                <td class="mono">{{ u.tencent_audience_id }}<div class="field-hint">{{ u.user_id_type || 'SHA256_MOBILE_PHONE' }}</div></td>
                <td>{{ u.region || '同城' }}</td>
                <td class="mono">{{ u.valid_mobile_count ? `${u.valid_mobile_count} 号` : '-' }} / 排 {{ u.excluded_opt_out_count ?? 0 }}</td>
              </tr>
            </tbody>
          </table>
        </div>
      </div>
    </div>

    <div v-if="tab === 'exec'" class="card">
      <div class="card-title">广告执行记录（媒体消耗与系统微信预览算力分开核对）</div>
      <div class="table-wrap">
        <table class="data-table">
          <thead><tr><th>广告计划</th><th>状态</th><th>曝光</th><th>点击</th><th>媒体消耗(元)</th></tr></thead>
          <tbody>
            <tr v-for="e in executions" :key="e.id">
              <td>{{ e.ad_title }}</td>
              <td><span class="badge badge-blue">{{ e.status }}</span></td>
              <td class="mono">{{ e.impressions }}</td>
              <td class="mono">{{ e.clicks }}</td>
              <td class="mono">¥{{ ((e.spend_fen || 0) / 100).toFixed(2) }}</td>
            </tr>
            <tr v-if="!executions.length"><td colspan="5" class="empty-state">暂无执行记录</td></tr>
          </tbody>
        </table>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { api, makeIdempotencyKey } from '@/api/client'
import { pushToast, refreshMerchantSummary, session } from '@/store/session'

const tab = ref<'ads' | 'setup' | 'exec'>('ads')
const ads = ref<any[]>([])
const accounts = ref<any[]>([])
const audiences = ref<any[]>([])
const executions = ref<any[]>([])
const gbProducts = ref<any[]>([])

const currentMerchantId = () => session.merchantSummary?.merchant?.id || session.user?.merchant_id || 1
const adForm = reactive({ title: '', landing_page: `/c/group-buy/${currentMerchantId()}`, ad_copy: '到店享免费测量与方案设计，预约即送遮阳好礼' })

function pickLandingPage(v: string) {
  if (v) adForm.landing_page = v
}
const adBudgetYuan = ref('1500.00')
const accForm = reactive({ auth_type: 'wechat', remark: '' })
const audForm = reactive({ name: '', region: '太原市' })

async function createAd() {
  if (!adForm.title.trim()) return
  const res = await api.post('/api/v1/merchant/moments-ad/ads', {
    ...adForm,
    budget_fen: Math.round(Number(adBudgetYuan.value) * 100),
  })
  pushToast(res.status === 'pending_approval' ? '预算超过 ¥1000，已进入负责人复核审批队列' : '广告已提交', 'info')
  adForm.title = ''
  await loadAll()
}

async function approveAd(id: number) {
  await api.post(`/api/v1/merchant/moments-ad/ads/${id}/approve`, { remark: '负责人已核准预算与落地页' })
  pushToast('预算审批已通过', 'success')
  await loadAll()
}

async function rejectAd(id: number) {
  await api.post(`/api/v1/merchant/moments-ad/ads/${id}/reject`, { remark: '请调整预算上限后重提' })
  pushToast('已退回修改', 'warn')
  await loadAll()
}

async function previewWechat(id: number) {
  try {
    const res = await api.post(`/api/v1/merchant/moments-ad/ads/${id}/preview-wechat`, {}, { idempotencyKey: makeIdempotencyKey('ad_prev') })
    pushToast(`微信预览已生成（扣除预览算力 ${res.charged_points} 点，不消耗广告媒体预算）`, 'success')
    await refreshMerchantSummary()
  } catch (e: any) { pushToast(e.message || '预览失败', 'error') }
}

async function createAccount() {
  if (!accForm.remark.trim()) return
  await api.post('/api/v1/merchant/moments-ad/accounts', accForm)
  pushToast('广告账户已保存', 'success')
  accForm.remark = ''
  await loadAll()
}

async function createAudience() {
  if (!audForm.name.trim()) return
  await api.post('/api/v1/merchant/moments-ad/audiences', audForm)
  pushToast('人群包已创建并自动过滤撤权客户', 'success')
  audForm.name = ''
  await loadAll()
}

async function loadAll() {
  try {
    const [adRes, acRes, auRes, exRes, prodRes] = await Promise.all([
      api.get('/api/v1/merchant/moments-ad/ads'),
      api.get('/api/v1/merchant/moments-ad/accounts'),
      api.get('/api/v1/merchant/moments-ad/audiences'),
      api.get('/api/v1/merchant/moments-ad/executions'),
      api.get('/api/v1/merchant/group-buy/products').catch(() => []),
    ])
    ads.value = Array.isArray(adRes) ? adRes : adRes?.items || []
    accounts.value = Array.isArray(acRes) ? acRes : acRes?.items || []
    audiences.value = Array.isArray(auRes) ? auRes : auRes?.items || []
    executions.value = Array.isArray(exRes) ? exRes : exRes?.items || []
    gbProducts.value = Array.isArray(prodRes) ? prodRes : prodRes?.items || []
  } catch (e: any) { pushToast(e.message || '加载朋友圈广告失败', 'error') }
}

onMounted(loadAll)
</script>
