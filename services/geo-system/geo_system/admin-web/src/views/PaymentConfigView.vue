<template>
  <div class="pay-config page-wrap">
    <PageHeader eyebrow="PAYMENT OPERATIONS" title="支付配置">
      <template #subtitle>
        配置收款通道(易支付 / 微信 / 支付宝 / 银联)与「微信/支付宝/银联」三种支付方式各走哪个通道。
        所有真实充值统一进这些通道,回调成功后入对应企业余额。密钥加密存储,保存后不回显;留空表示不修改已有密钥。
      </template>
    </PageHeader>

    <a-spin :spinning="loading">
      <!-- 概览 -->
      <div class="stats">
        <StatCard tone="sky" label="收款通道" :value="channels.length" :caption="`已配置 ${configuredCount}`" />
        <StatCard tone="mint" label="已启用通道" :value="enabledCount" caption="可对外收款" />
        <StatCard tone="sky" label="可用支付方式" :value="liveMethodCount" :caption="`共 ${methods.length} 种`" />
        <StatCard tone="amber" label="充值订单" :value="ordersTotal" caption="累计入库" />
      </div>

      <SectionCard class="payment-workspace" featured>
      <a-tabs v-model:activeKey="tab">
        <!-- 收款通道 -->
        <a-tab-pane key="channels" tab="收款通道">
          <a-collapse v-model:activeKey="activeKeys" :bordered="false">
            <a-collapse-panel v-for="ch in channels" :key="ch.code">
              <template #header>
                <span class="ch-title">{{ defaultName(ch.code) }}</span>
                <a-tag :color="ch.configured ? 'green' : 'default'" class="ml-2">{{ ch.configured ? '已配置' : '未配置' }}</a-tag>
                <a-tag v-if="ch.enabled" color="blue" class="ml-1">已启用</a-tag>
              </template>

              <a-form layout="vertical">
                <div class="form-grid">
                  <a-form-item label="显示名称">
                    <a-input v-model:value="forms[ch.code].display_name" :placeholder="defaultName(ch.code)" />
                  </a-form-item>
                  <a-form-item label="启用">
                    <a-switch v-model:checked="forms[ch.code].enabled" />
                    <span class="switch-hint">启用且密钥配置完整后,该通道才可被支付方式选用</span>
                  </a-form-item>
                </div>
                <a-form-item v-for="f in fields(ch.code)" :key="f.key" :label="f.label">
                  <a-textarea
                    v-if="f.textarea"
                    v-model:value="forms[ch.code].config[f.key]"
                    :rows="3"
                    :placeholder="ch.configured ? '已配置,留空则不修改' : ''"
                  />
                  <a-input
                    v-else
                    v-model:value="forms[ch.code].config[f.key]"
                    :placeholder="ch.configured ? '已配置,留空则不修改' : ''"
                  />
                </a-form-item>
                <a-button type="primary" :loading="saving === ch.code" @click="save(ch)">保存{{ defaultName(ch.code) }}</a-button>
              </a-form>
            </a-collapse-panel>
          </a-collapse>
        </a-tab-pane>

        <!-- 支付方式路由 -->
        <a-tab-pane key="methods" tab="支付方式路由">
          <a-alert
            class="mb-3"
            type="info"
            show-icon
            message="配置「微信 / 支付宝 / 银联」各走哪个收款通道。只有「启用」且其通道已配置并启用时,企业端才会出现该支付方式。"
          />
          <a-table :data-source="methods" :columns="methodColumns" :pagination="false" row-key="method" size="middle">
            <template #bodyCell="{ column, record }">
              <template v-if="column.key === 'method'">
                <span class="m-name">{{ methodName(record.method) }}</span>
              </template>
              <template v-else-if="column.key === 'enabled'">
                <a-switch v-model:checked="methodForms[record.method].enabled" />
              </template>
              <template v-else-if="column.key === 'channel'">
                <a-select
                  v-model:value="methodForms[record.method].channel"
                  style="width: 240px"
                  placeholder="选择收款通道"
                  allow-clear
                >
                  <a-select-option v-for="ch in channels" :key="ch.code" :value="ch.code">
                    {{ defaultName(ch.code) }}
                    <span v-if="!ch.configured || !ch.enabled" class="opt-warn">(未就绪)</span>
                  </a-select-option>
                </a-select>
              </template>
              <template v-else-if="column.key === 'state'">
                <a-tag :color="methodLive(record.method) ? 'green' : 'default'">
                  {{ methodLive(record.method) ? '可用' : '不可用' }}
                </a-tag>
              </template>
              <template v-else-if="column.key === 'action'">
                <a-button type="link" :loading="savingMethod === record.method" @click="saveMethod(record.method)">
                  保存
                </a-button>
              </template>
            </template>
          </a-table>
        </a-tab-pane>

        <!-- 充值订单 -->
        <a-tab-pane key="orders" tab="充值订单">
          <div class="orders-head">
            <a-button :loading="ordersLoading" size="small" @click="loadOrders">刷新</a-button>
          </div>
          <a-table
            :data-source="orders"
            :columns="orderColumns"
            :loading="ordersLoading"
            row-key="id"
            size="small"
            :pagination="{
              current: ordersPage,
              pageSize: ordersPageSize,
              total: ordersTotal,
              showSizeChanger: true,
              onChange: (p: number, ps: number) => { ordersPage = p; ordersPageSize = ps; loadOrders() },
            }"
          >
            <template #bodyCell="{ column, record }">
              <template v-if="column.key === 'amount'">¥{{ (record.amount_cents / 100).toFixed(2) }}</template>
              <template v-else-if="column.key === 'channel'">{{ defaultName(record.channel) }}</template>
              <template v-else-if="column.key === 'status'">
                <a-tag :color="orderColor(record.status)">{{ orderLabel(record.status) }}</a-tag>
              </template>
              <template v-else-if="column.key === 'paid_at'">{{ formatDateTime(record.paid_at, '-') }}</template>
              <template v-else-if="column.key === 'created_at'">{{ formatDateTime(record.created_at) }}</template>
            </template>
          </a-table>
        </a-tab-pane>
      </a-tabs>
      </SectionCard>
    </a-spin>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { message } from 'ant-design-vue'
import StatCard from '@/components/StatCard.vue'
import PageHeader from '@/components/PageHeader.vue'
import SectionCard from '@/components/SectionCard.vue'
import { paymentApi, type PaymentChannelView, type MethodRouteRow, type RechargeOrderRow } from '@/api/payment'
import { formatDateTime } from '@/utils/dateTime'

interface Field {
  key: string
  label: string
  textarea?: boolean
}

const CHANNEL_FIELDS: Record<string, Field[]> = {
  yipay: [
    { key: 'gateway_url', label: '网关地址(如 https://pay.example.com)' },
    { key: 'pid', label: '商户 PID' },
    { key: 'key', label: '通信密钥' },
  ],
  alipay: [
    { key: 'app_id', label: '应用 APPID' },
    { key: 'private_key', label: '应用私钥(PKCS8)', textarea: true },
    { key: 'alipay_public_key', label: '支付宝公钥', textarea: true },
    { key: 'gateway_url', label: '网关地址(可选,默认正式环境)' },
  ],
  wechat: [
    { key: 'mch_id', label: '商户号 mchid' },
    { key: 'app_id', label: 'AppID' },
    { key: 'mch_cert_serial', label: '商户证书序列号' },
    { key: 'mch_private_key', label: '商户 API 私钥(apiclient_key.pem)', textarea: true },
    { key: 'api_v3_key', label: 'APIv3 密钥(32 字符)' },
    { key: 'platform_public_key', label: '微信支付平台证书公钥(回调验签)', textarea: true },
  ],
  unionpay: [
    { key: 'mer_id', label: '商户号' },
    { key: 'sign_cert_pfx', label: '签名证书 .pfx(base64)', textarea: true },
    { key: 'sign_cert_pwd', label: '证书密码' },
    { key: 'verify_public_key', label: '银联验签公钥/证书', textarea: true },
    { key: 'gateway_url', label: '前置网关地址(可选,默认正式环境)' },
  ],
}

const NAMES: Record<string, string> = {
  yipay: '易支付',
  wechat: '微信支付',
  alipay: '支付宝',
  unionpay: '银联',
}

const tab = ref('channels')
const loading = ref(false)
const saving = ref<string>('')
const channels = ref<PaymentChannelView[]>([])
const activeKeys = ref<string[]>([])
const forms = reactive<Record<string, { display_name: string; enabled: boolean; config: Record<string, string> }>>({})

const configuredCount = computed(() => channels.value.filter((c) => c.configured).length)
const enabledCount = computed(() => channels.value.filter((c) => c.enabled).length)
const liveMethodCount = computed(() => methods.value.filter((m) => methodLive(m.method)).length)

function defaultName(code: string): string {
  return NAMES[code] || code
}
function fields(code: string): Field[] {
  return CHANNEL_FIELDS[code] || []
}
function ensureForm(ch: PaymentChannelView) {
  if (!forms[ch.code]) {
    const cfg: Record<string, string> = {}
    fields(ch.code).forEach((f) => (cfg[f.key] = ''))
    forms[ch.code] = { display_name: ch.display_name, enabled: ch.enabled, config: cfg }
  }
}

async function load() {
  loading.value = true
  try {
    const { data } = await paymentApi.listChannels()
    channels.value = data.items
    data.items.forEach(ensureForm)
    if (data.items.length && activeKeys.value.length === 0) {
      activeKeys.value = [data.items[0].code]
    }
  } finally {
    loading.value = false
  }
}

// ── 支付方式路由 ──
const METHOD_NAMES: Record<string, string> = { wechat: '微信支付', alipay: '支付宝', unionpay: '银联' }
function methodName(m: string): string {
  return METHOD_NAMES[m] || m
}

const methods = ref<MethodRouteRow[]>([])
const methodForms = reactive<Record<string, { enabled: boolean; channel: string }>>({})
const savingMethod = ref<string>('')
const methodColumns = [
  { title: '支付方式', key: 'method' },
  { title: '启用', key: 'enabled', width: 90 },
  { title: '收款通道', key: 'channel', width: 280 },
  { title: '状态', key: 'state', width: 90 },
  { title: '操作', key: 'action', width: 90 },
]

// 某支付方式是否真正可用:已启用 + 选了通道 + 该通道已配置且启用。
function methodLive(method: string): boolean {
  const f = methodForms[method]
  if (!f || !f.enabled || !f.channel) return false
  const ch = channels.value.find((c) => c.code === f.channel)
  return !!ch && ch.configured && ch.enabled
}

async function loadMethods() {
  const { data } = await paymentApi.listMethods()
  methods.value = data.items
  data.items.forEach((m) => {
    methodForms[m.method] = { enabled: m.enabled === 1, channel: m.channel || '' }
  })
}

async function saveMethod(method: string) {
  const f = methodForms[method]
  savingMethod.value = method
  try {
    await paymentApi.saveMethod(method, { enabled: f.enabled, channel: f.channel || '' })
    message.success('已保存')
    await loadMethods()
  } catch (e) {
    const err = e as { response?: { data?: { error?: string } } }
    message.error(err.response?.data?.error || '保存失败')
  } finally {
    savingMethod.value = ''
  }
}

async function save(ch: PaymentChannelView) {
  const form = forms[ch.code]
  const config: Record<string, string> = {}
  Object.entries(form.config).forEach(([k, v]) => {
    if (v && v.trim()) config[k] = v.trim()
  })
  saving.value = ch.code
  try {
    await paymentApi.saveChannel(ch.code, {
      display_name: form.display_name || defaultName(ch.code),
      enabled: form.enabled,
      config: Object.keys(config).length ? config : undefined,
    })
    message.success('已保存')
    fields(ch.code).forEach((f) => (form.config[f.key] = ''))
    await load()
    await loadMethods()
  } catch (e) {
    const err = e as { response?: { data?: { error?: string } } }
    message.error(err.response?.data?.error || '保存失败')
  } finally {
    saving.value = ''
  }
}

// ── 充值订单 ──
const orders = ref<RechargeOrderRow[]>([])
const ordersLoading = ref(false)
const ordersTotal = ref(0)
const ordersPage = ref(1)
const ordersPageSize = ref(20)
const orderColumns = [
  { title: '订单号', dataIndex: 'order_no', key: 'order_no', width: 200 },
  { title: '企业', dataIndex: 'tenant_id', key: 'tenant_id', width: 80 },
  { title: '金额', key: 'amount', width: 110 },
  { title: '通道', key: 'channel', width: 110 },
  { title: '状态', key: 'status', width: 100 },
  { title: '外部单号', dataIndex: 'provider_order_no', key: 'provider_order_no' },
  { title: '支付时间', key: 'paid_at', width: 170 },
  { title: '创建时间', key: 'created_at', width: 170 },
]
const ORDER_COLOR: Record<string, string> = { paid: 'green', success: 'green', pending: 'orange', failed: 'red', closed: 'default' }
const ORDER_LABEL: Record<string, string> = { paid: '已支付', success: '已支付', pending: '待支付', failed: '失败', closed: '已关闭' }
function orderColor(s: string): string {
  return ORDER_COLOR[s] || 'default'
}
function orderLabel(s: string): string {
  return ORDER_LABEL[s] || s
}
async function loadOrders() {
  ordersLoading.value = true
  try {
    const { data } = await paymentApi.listOrders({ page: ordersPage.value, page_size: ordersPageSize.value })
    orders.value = data.items
    ordersTotal.value = data.total
  } finally {
    ordersLoading.value = false
  }
}

onMounted(() => {
  load()
  loadMethods()
  loadOrders()
})
</script>

<style scoped>
.pay-config {
  min-width: 0;
}
.stats {
  display: grid;
  grid-template-columns: repeat(4, 1fr);
  gap: 12px;
  margin-bottom: 8px;
}
@media (max-width: 900px) {
  .stats {
    grid-template-columns: repeat(2, 1fr);
  }
}
.ch-title {
  font-weight: 600;
}
.ml-1 {
  margin-left: 4px;
}
.ml-2 {
  margin-left: 8px;
}
.form-grid {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 0 24px;
}
@media (max-width: 720px) {
  .form-grid {
    grid-template-columns: 1fr;
  }
}
.switch-hint {
  color: var(--g-text-4);
  font-size: 12px;
  margin-left: 10px;
}
.mb-3 {
  margin-bottom: 12px;
}
.m-name {
  font-weight: 600;
}
.opt-warn {
  color: #faad14;
  font-size: 12px;
}
.orders-head {
  display: flex;
  justify-content: flex-end;
  margin-bottom: 10px;
}
.payment-workspace { margin-top: var(--g-space-4); }
</style>
