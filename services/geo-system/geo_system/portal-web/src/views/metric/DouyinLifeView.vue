<template>
  <div class="page-wrap life-page">
    <PageHeader
      eyebrow="06 效果监测"
      title="抖音来客统计"
      subtitle="查看已绑定商家在抖音来客的概览数据"
    >
      <template #actions>
        <a-space>
          <a-button v-if="canManage" @click="openBind">{{ binding ? '更新登录态' : '绑定商家' }}</a-button>
          <a-button :loading="overviewLoading" :disabled="!binding" @click="loadOverview">刷新数据</a-button>
        </a-space>
      </template>
    </PageHeader>

    <a-spin v-if="bindingLoading" class="life-loading" tip="正在读取商家绑定…" />
    <a-alert v-else-if="bindingError" type="error" show-icon :message="bindingError">
      <template #action><a-button size="small" @click="loadBinding">重试</a-button></template>
    </a-alert>
    <a-result
      v-else-if="!binding"
      status="info"
      title="尚未绑定抖音来客商家"
      :sub-title="canManage ? '请使用抖音来客官方页面登录，或导入已登录页面的 Cookie。' : '请联系企业管理员绑定抖音来客商家。'"
    >
      <template v-if="canManage" #extra><a-button type="primary" @click="openBind">绑定商家</a-button></template>
    </a-result>

    <template v-else>
      <a-alert
        v-if="binding.status === 'expired'"
        class="life-alert"
        type="warning"
        show-icon
        message="来客登录态已过期"
        description="请由企业管理员重新登录或导入有效 Cookie。过期期间不会展示旧数据。"
      >
        <template v-if="canManage" #action><a-button size="small" @click="openBind">重新登录</a-button></template>
      </a-alert>

      <section class="life-filters" aria-label="统计时间">
        <div class="life-merchant">
          <span class="life-merchant__label">商家主体</span>
          <strong>{{ binding.group_name || binding.group_id }}</strong>
          <span class="life-merchant__id">ID {{ binding.group_id }}</span>
        </div>
        <div class="life-filter-row">
          <a-space wrap>
            <a-radio-group v-model:value="preset" button-style="solid" @change="applyPreset">
              <a-radio-button value="yesterday">昨天</a-radio-button>
              <a-radio-button value="7d">近7天</a-radio-button>
              <a-radio-button value="30d">近30天</a-radio-button>
            </a-radio-group>
          </a-space>
          <span v-if="overview?.source_at" class="life-source">查询于 {{ formatSourceTime(overview.source_at) }}</span>
        </div>
      </section>

      <a-alert v-if="overviewError" class="life-alert" type="error" show-icon :message="overviewError">
        <template #action><a-button size="small" @click="loadOverview">重试</a-button></template>
      </a-alert>
      <div v-if="overviewLoading && !overview" class="life-loading"><a-spin tip="正在读取来客统计…" /></div>
      <template v-else-if="overview && binding.status !== 'expired'">
        <section v-for="section in metricSections" :key="section.key" class="life-card">
          <div class="life-card__head"><h2>{{ section.title }}</h2><span>{{ section.caption }}</span></div>
          <a-alert v-if="sectionData(section.key)?.status === 'error'" type="error" show-icon :message="sectionData(section.key)?.error || '此区块暂时无法读取'" />
          <a-empty v-else-if="sectionData(section.key)?.status === 'empty'" description="当前筛选范围暂无数据" />
          <div v-else-if="sectionData(section.key)?.status === 'ok'" class="life-group-grid" :class="`life-group-grid--${section.key}`">
            <div v-for="group in metricGroups(section.key)" :key="group.title" class="life-group">
              <h3>{{ group.title }}</h3>
              <div class="life-group__metrics">
                <div v-for="metric in group.metrics" :key="metric.key" class="life-metric">
                  <span class="life-metric__label">{{ metric.label }}</span>
                  <strong>{{ metric.value }}<small v-if="displayUnit(metric.value, metric.unit)">{{ displayUnit(metric.value, metric.unit) }}</small></strong>
                </div>
              </div>
            </div>
            <a-empty v-if="!sectionData(section.key)?.metrics?.length" description="此区块没有可展示的指标" />
          </div>
          <a-alert v-else type="warning" show-icon message="此区块未返回可验证的数据" />
        </section>

        <section v-for="section in tableSections" :key="section.key" class="life-card">
          <div class="life-card__head"><h2>{{ section.title }}</h2><span>按所选时间统计</span></div>
          <a-alert v-if="sectionData(section.key)?.status === 'error'" type="error" show-icon :message="sectionData(section.key)?.error || '此区块暂时无法读取'" />
          <a-empty v-else-if="sectionData(section.key)?.status === 'empty'" description="当前筛选范围暂无数据" />
          <a-table
            v-else-if="sectionData(section.key)?.status === 'ok'"
            :columns="tableColumns(section.key)"
            :data-source="tableRows(section.key)"
            :pagination="{ pageSize: 10, hideOnSinglePage: true }"
            :scroll="{ x: 'max-content' }"
            size="middle"
            row-key="_rowKey"
            :locale="{ emptyText: '暂无数据' }"
          />
          <a-alert v-else type="warning" show-icon message="此区块未返回可验证的数据" />
        </section>
      </template>
    </template>

    <a-modal
      v-model:open="bindOpen"
      title="绑定抖音来客商家"
      :footer="null"
      :width="bindMode === 'browser' && session ? 'min(96vw, 1500px)' : '640px'"
      :style="bindMode === 'browser' && session ? { top: '12px' } : {}"
      :body-style="bindMode === 'browser' && session ? { maxHeight: 'calc(100vh - 100px)', overflowY: 'auto' } : {}"
      :destroy-on-close="true"
      @cancel="closeBind"
    >
      <a-alert type="info" show-icon message="仅用于读取已授权商家统计" description="请使用 life.douyin.com 的来客登录态。现有抖音创作者账号的 Cookie 不能用于此处。" />
      <a-tabs v-model:active-key="bindMode" class="life-bind-tabs">
        <a-tab-pane key="browser" tab="官方页面登录">
          <p>在下方远程浏览器中打开抖音来客，由官方页面发送并验证短信验证码。登录后请确认官方页面所选公司。</p>
          <p v-if="!session && binding" class="life-bound-merchant">当前商家主体：{{ binding.group_id }}</p>
          <p v-else-if="!session" class="life-bound-merchant">首次绑定将在官方页面选择公司，无需填写地址或商家 ID。</p>
          <a-button v-if="!session" type="primary" class="life-bind-action" :loading="bindBusy" @click="startLogin">打开登录页面</a-button>
          <template v-else>
            <a-alert v-if="sessionError" type="error" show-icon :message="sessionError" />
            <div class="life-official-url">
              <span>当前官方地址</span>
              <code>{{ officialLoginUrl }}</code>
            </div>
            <MetricInteractiveBrowser
              v-if="viewerPath"
              :session-id="session.id"
              :network-route="session.network_route || directRoute"
              :viewer-path="viewerPath"
              class="life-browser"
            />
            <a-alert v-else type="warning" show-icon message="服务端尚未提供远程浏览器画面" />
            <div class="life-bind-actions">
              <span>登录状态：{{ loginStatusText }}</span>
              <a-button :loading="bindBusy" @click="confirmLogin">我已在官方页面完成登录</a-button>
              <a-button @click="closeBind">取消</a-button>
            </div>
          </template>
        </a-tab-pane>
        <a-tab-pane key="cookie" tab="粘贴 Cookie">
          <p>从已登录且已选择公司的抖音来客页面导出完整 Cookie。推荐使用能包含 HttpOnly 项的浏览器扩展导出 JSON。</p>
          <p v-if="binding" class="life-bound-merchant">当前商家主体：{{ binding.group_id }}</p>
          <a-textarea v-model:value="cookieText" class="life-cookie" :rows="7" placeholder="粘贴 Cookie-Editor JSON、cookies.txt 或 Cookie 字符串" />
          <div class="life-bind-actions">
            <a-button type="primary" :loading="bindBusy" :disabled="!cookieText.trim()" @click="importCookie">验证并绑定</a-button>
          </div>
        </a-tab-pane>
      </a-tabs>
      <a-alert v-if="bindError" class="life-alert" type="error" show-icon :message="bindError" />
    </a-modal>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { message } from 'ant-design-vue'
import PageHeader from '@/components/PageHeader.vue'
import MetricInteractiveBrowser from './MetricInteractiveBrowser.vue'
import { useAuthStore } from '@/stores/auth'
import { douyinLifeApi, type DouyinLifeBinding, type DouyinLifeLoginSession, type DouyinLifeOverview, type DouyinLifeSection } from '@/api/douyinLife'
import type { NetworkRoute } from '@/api/metric'
import { shanghaiDateRange } from '@/utils/douyinLifeDate'

type SectionKey = keyof DouyinLifeOverview['sections']
const metricSections: Array<{ key: SectionKey; title: string; caption: string }> = [
  { key: 'outcome', title: '投入产出', caption: '消费、成交、订单与线索' },
  { key: 'traffic', title: '流量概况', caption: '曝光、停留与转化' },
]
const tableSections: Array<{ key: SectionKey; title: string }> = [
  { key: 'channels', title: '渠道透视' },
  { key: 'products', title: '团品透视' },
  { key: 'stores', title: '门店透视' },
]
type LifeMetric = NonNullable<DouyinLifeSection['metrics']>[number]
const outcomeGroups = [
  { title: '总消耗', keys: ['total_cost', 'transaction_cost', 'lead_cost'] },
  { title: '成交金额', keys: ['deal_amount', 'verification_amount', 'refund_amount'] },
  { title: '订单数', keys: ['order_count', 'order_people', 'price_zone_orders'] },
  { title: '线索次数', keys: ['lead_count', 'lead_people', 'marketing_leads', 'valid_leads', 'natural_leads'] },
]
const trafficGroups = [
  { title: '曝光', keys: ['live_exposure', 'video_plays', 'search_exposure'] },
  { title: '停留', keys: ['live_viewers', 'live_exposure_view_rate', 'video_complete_viewers', 'video_complete_rate', 'video_5s_viewers', 'poi_clickers', 'video_5s_rate', 'message_openers'] },
  { title: '转化', keys: ['live_deal_amount', 'live_order_count', 'video_deal_amount', 'video_order_count', 'marketing_deal_amount', 'marketing_order_count', 'live_lead_people', 'video_lead_people', 'private_message_lead_people', 'order_lead_people', 'marketing_lead_people', 'private_message_retention_rate'] },
]

const auth = useAuthStore()
const canManage = computed(() => auth.canManage)
const binding = ref<DouyinLifeBinding | null>(null)
const bindingLoading = ref(true)
const bindingError = ref('')
const overview = ref<DouyinLifeOverview | null>(null)
const overviewLoading = ref(false)
const overviewError = ref('')
const preset = ref('7d')
const startDate = ref('')
const endDate = ref('')
const bindOpen = ref(false)
const bindMode = ref('browser')
const bindBusy = ref(false)
const bindError = ref('')
const cookieText = ref('')
const session = ref<DouyinLifeLoginSession | null>(null)
const sessionError = ref('')
const directRoute: NetworkRoute = { mode: 'direct', proxy: null }
let pollTimer: ReturnType<typeof setInterval> | null = null
let requestSeq = 0

function applyPreset() {
  const days = preset.value === '30d' ? 30 : preset.value === '7d' ? 7 : 1
  const range = shanghaiDateRange(days)
  startDate.value = range.start
  endDate.value = range.end
  if (binding.value) void loadOverview()
}
function formatSourceTime(raw: string): string {
  const date = new Date(raw)
  return Number.isNaN(date.valueOf()) ? raw : date.toLocaleString('zh-CN')
}
function errorText(error: unknown, fallback: string): string {
  const response = error as { response?: { data?: { error?: string; message?: string; code?: string } } }
  const code = response?.response?.data?.code
  if (code === 'login_expired') return '抖音来客登录态已过期，请重新登录。'
  return response?.response?.data?.error || response?.response?.data?.message || fallback
}
async function loadBinding() {
  bindingLoading.value = true
  bindingError.value = ''
  try {
    binding.value = (await douyinLifeApi.binding()).data.binding
    if (binding.value?.status === 'active') void loadOverview()
    else overview.value = null
  } catch (error) {
    bindingError.value = errorText(error, '商家绑定读取失败')
  } finally {
    bindingLoading.value = false
  }
}
async function loadOverview() {
  if (!binding.value || binding.value.status === 'expired' || !startDate.value || !endDate.value) return
  const seq = ++requestSeq
  overviewLoading.value = true
  overviewError.value = ''
  overview.value = null
  try {
    const data = (await douyinLifeApi.overview(startDate.value, endDate.value, '')).data
    if (seq === requestSeq) overview.value = data
  } catch (error) {
    if (seq === requestSeq) {
      const response = error as { response?: { data?: { code?: string } } }
      if (response.response?.data?.code === 'login_expired' && binding.value) binding.value.status = 'expired'
      overviewError.value = errorText(error, '来客统计读取失败')
    }
  } finally {
    if (seq === requestSeq) overviewLoading.value = false
  }
}
function sectionData(key: SectionKey) { return overview.value?.sections?.[key] }
function metricGroups(key: SectionKey): Array<{ title: string; metrics: LifeMetric[] }> {
  const metrics = sectionData(key)?.metrics || []
  const specs = key === 'outcome' ? outcomeGroups : key === 'traffic' ? trafficGroups : []
  const grouped = specs.map((spec) => ({
    title: spec.title,
    metrics: spec.keys.map((metricKey) => metrics.find((metric) => metric.key === metricKey)).filter((metric): metric is LifeMetric => !!metric),
  })).filter((group) => group.metrics.length > 0)
  const known = new Set(specs.flatMap((spec) => spec.keys))
  const other = metrics.filter((metric) => !known.has(metric.key))
  if (other.length) grouped.push({ title: '其他指标', metrics: other })
  return grouped
}
function displayUnit(value: string, unit?: string): string {
  return unit === '元' && /[¥￥元]/.test(value) ? '' : unit || ''
}
function tableColumns(key: SectionKey) {
  return (sectionData(key)?.columns || []).map((column) => ({ title: column.label, dataIndex: column.key, key: column.key }))
}
function tableRows(key: SectionKey) {
  return (sectionData(key)?.rows || []).map((row, index) => ({ ...row, _rowKey: `${key}-${index}` }))
}
function openBind() {
  if (!canManage.value) return
  bindError.value = ''
  bindOpen.value = true
}
async function importCookie() {
  if (!canManage.value || !cookieText.value.trim()) return
  bindBusy.value = true
  bindError.value = ''
  try {
    binding.value = (await douyinLifeApi.importCookie(cookieText.value.trim())).data.binding
    cookieText.value = ''
    bindOpen.value = false
    message.success('来客商家已绑定')
    await loadBinding()
  } catch (error) {
    bindError.value = errorText(error, 'Cookie 验证失败，请检查 Cookie 和登录状态')
  } finally { bindBusy.value = false }
}
const viewerPath = computed(() => {
  if (!session.value) return ''
  const path = session.value.viewer_url || `/api/v1/portal/douyin-life/login-sessions/${session.value.id}/viewer`
  // 浏览器画面只能连接本站服务端，避免会话凭据被送往外部 WebSocket。
  return path.startsWith('/api/v1/portal/douyin-life/login-sessions/') ? path : ''
})
const officialLoginUrl = computed(() => {
  const groupId = binding.value?.group_id
  if (!groupId) return 'https://life.douyin.com/'
  return `https://life.douyin.com/p/liteapp/leads_analysis/home?groupid=${encodeURIComponent(groupId)}&life_biz_view_id=10&life_account_biz_ids=`
})
const loginStatusText = computed(() => {
  const status = session.value?.status
  if (status === 'success') return '已完成'
  if (status === 'expired') return '已过期'
  if (status === 'failed') return '失败'
  return '等待在官方页面登录'
})
async function startLogin() {
  if (!canManage.value) return
  bindBusy.value = true
  bindError.value = ''
  try {
    session.value = (await douyinLifeApi.startLogin()).data
    beginPolling()
  } catch (error) {
    bindError.value = errorText(error, '官方登录浏览器暂时无法打开')
  } finally { bindBusy.value = false }
}
function stopPolling() {
  if (pollTimer) clearInterval(pollTimer)
  pollTimer = null
}
function beginPolling() {
  stopPolling()
  pollTimer = setInterval(() => { void pollSession() }, 2500)
}
async function pollSession() {
  if (!session.value) return
  try {
    const next = (await douyinLifeApi.loginSession(session.value.id)).data
    session.value = next
    if (next.status === 'success') {
      stopPolling()
      session.value = null
      bindOpen.value = false
      message.success('来客商家已绑定')
      await loadBinding()
    } else if (['expired', 'failed', 'cancelled'].includes(next.status)) {
      stopPolling()
      sessionError.value = next.note || '登录会话未完成，请重新打开登录页面。'
    }
  } catch (error) {
    stopPolling()
    sessionError.value = errorText(error, '无法读取登录状态')
  }
}
async function confirmLogin() {
  if (!session.value) return
  bindBusy.value = true
  sessionError.value = ''
  try {
    session.value = (await douyinLifeApi.confirmLogin(session.value.id)).data
    await pollSession()
  } catch (error) {
    sessionError.value = errorText(error, '登录态验证失败，请确认官方页面已经登录')
  } finally { bindBusy.value = false }
}
function closeBind() {
  stopPolling()
  if (session.value && !['success', 'expired', 'failed', 'cancelled'].includes(session.value.status)) {
    void douyinLifeApi.cancelLogin(session.value.id).catch(() => undefined)
  }
  session.value = null
  sessionError.value = ''
  bindOpen.value = false
}
onMounted(() => {
  applyPreset()
  void loadBinding()
})
onBeforeUnmount(() => {
  ++requestSeq
  closeBind()
})
</script>

<style scoped>
.life-page { max-width: 1440px; margin: 0 auto; }
.life-loading { display: block; text-align: center; padding: 64px 0; }
.life-alert { margin: 16px 0; }
.life-filters, .life-card { background: var(--g-bg-card, #fff); border: 1px solid var(--g-border-light, #e8ebf0); border-radius: 12px; box-shadow: 0 4px 20px rgba(28, 45, 75, .035); }
.life-filters { margin: 20px 0; padding: 18px 22px; }
.life-merchant { display: flex; flex-wrap: wrap; align-items: baseline; gap: 10px; margin-bottom: 18px; }
.life-merchant__label, .life-merchant__id, .life-source { color: var(--g-text-3, #8c94a3); font-size: 12px; }
.life-merchant strong { font-size: 17px; color: var(--g-text, #1f2937); }
.life-filter-row { display: flex; align-items: center; justify-content: space-between; gap: 12px; flex-wrap: wrap; }
.life-card { margin: 18px 0; padding: 20px 22px; }
.life-card__head { display: flex; flex-wrap: wrap; align-items: baseline; gap: 12px; margin-bottom: 20px; }
.life-card__head h2 { margin: 0; font-size: 18px; font-weight: 650; }
.life-card__head span { font-size: 12px; color: var(--g-text-3, #8c94a3); }
.life-group-grid { display: grid; gap: 12px; }
.life-group-grid--outcome { grid-template-columns: repeat(4, minmax(0, 1fr)); }
.life-group-grid--traffic { grid-template-columns: repeat(3, minmax(0, 1fr)); }
.life-group { min-width: 0; padding: 16px; border-radius: 10px; background: var(--g-bg-2, #eef4fc); }
.life-group h3 { margin: 0 0 13px; font-size: 15px; font-weight: 650; color: var(--g-text, #1f2937); }
.life-group__metrics { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 13px 16px; }
.life-metric { min-width: 0; display: flex; flex-direction: column; gap: 4px; }
.life-metric:first-child { grid-column: 1 / -1; }
.life-metric__label { color: var(--g-text-2, #5b6472); font-size: 12px; }
.life-metric strong { font-size: 17px; color: var(--g-text, #1f2937); font-variant-numeric: tabular-nums; overflow-wrap: anywhere; }
.life-metric:first-child strong { font-size: 23px; }
.life-metric small { margin-left: 2px; font-size: 12px; font-weight: 400; }
.life-bind-tabs { margin-top: 16px; }
.life-bind-tabs p { color: var(--g-text-2, #5b6472); line-height: 1.6; }
.life-bound-merchant { margin: 10px 0 0; font-weight: 600; }
.life-bind-action, .life-cookie { margin-top: 14px; }
.life-browser { margin: 16px 0; }
.life-official-url { display: flex; flex-wrap: wrap; gap: 8px 12px; align-items: center; margin-top: 12px; color: var(--g-text-2, #5b6472); font-size: 12px; }
.life-official-url code { flex: 1; min-width: 0; overflow-wrap: anywhere; padding: 6px 10px; border-radius: 6px; background: var(--g-bg-2, #eef4fc); color: var(--g-text, #1f2937); }
.life-bind-actions { display: flex; justify-content: flex-end; align-items: center; flex-wrap: wrap; gap: 10px; margin-top: 16px; }
.life-bind-actions span { margin-right: auto; color: var(--g-text-2, #5b6472); }
@media (max-width: 1100px) { .life-group-grid--outcome, .life-group-grid--traffic { grid-template-columns: repeat(2, minmax(0, 1fr)); } }
@media (max-width: 640px) { .life-filters, .life-card { padding: 16px; } .life-group-grid--outcome, .life-group-grid--traffic { grid-template-columns: 1fr; } }
</style>
