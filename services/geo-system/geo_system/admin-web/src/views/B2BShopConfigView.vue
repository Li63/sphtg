<template>
  <div class="page page-wrap">
    <PageHeader
      eyebrow="B2B COMMERCE"
      title="B2B 店铺管理"
      subtitle="配置黄页88渠道凭证、全局与直属用户端显隐开关、代理端进货价及直属客户价；查看渠道账务与全平台 B2B 订单。"
    />

    <SectionCard featured>
      <a-tabs v-model:activeKey="activeTab">
        <!-- Tab 1: 渠道与价格配置 -->
        <a-tab-pane key="config" tab="渠道与价格配置">
          <a-spin :spinning="loadingConfig">
            <a-form layout="vertical" style="max-width: 780px">
              <a-divider orientation="left">功能总开关与直属用户端显隐</a-divider>
              <a-row :gutter="24">
                <a-col :xs="24" :sm="12">
                  <a-form-item label="全平台 B2B 店铺总开关">
                    <a-switch
                      :checked="form.global_enabled === 1"
                      checked-children="开启"
                      un-checked-children="关闭"
                      @change="(v: boolean) => (form.global_enabled = v ? 1 : 0)"
                    />
                    <div class="field-hint">关闭后全平台所有企业端均隐藏「B2B 店铺」菜单并拦截接口。</div>
                  </a-form-item>
                </a-col>
                <a-col :xs="24" :sm="12">
                  <a-form-item label="直属用户端是否显示 B2B 店铺">
                    <a-switch
                      :checked="form.direct_portal_visible === 1"
                      checked-children="显示"
                      un-checked-children="隐藏"
                      @change="(v: boolean) => (form.direct_portal_visible = v ? 1 : 0)"
                    />
                    <div class="field-hint">控制平台直属企业客户菜单显隐（代理旗下企业由代理端独立控制）。</div>
                  </a-form-item>
                </a-col>
              </a-row>

              <a-divider orientation="left">默认价格配置（元）</a-divider>
              <a-alert
                class="mb-3"
                type="info"
                show-icon
                message="默认配置为 20 元开店、3 元/篇发文。代理端售价不得低于平台设定的代理进货价；差价自动分账进代理钱包。"
              />
              <a-row :gutter="16">
                <a-col :xs="24" :sm="8">
                  <a-form-item label="平台开店成本（元）">
                    <a-input-number v-model:value="form.cost_open_yuan" :min="0" :precision="2" style="width: 100%" />
                  </a-form-item>
                </a-col>
                <a-col :xs="24" :sm="8">
                  <a-form-item label="代理默认开店进货价（元）">
                    <a-input-number v-model:value="form.agent_open_yuan" :min="0" :precision="2" style="width: 100%" />
                  </a-form-item>
                </a-col>
                <a-col :xs="24" :sm="8">
                  <a-form-item label="直属用户端开店价（元）">
                    <a-input-number v-model:value="form.direct_open_yuan" :min="0" :precision="2" style="width: 100%" />
                  </a-form-item>
                </a-col>
              </a-row>
              <a-row :gutter="16">
                <a-col :xs="24" :sm="8">
                  <a-form-item label="平台发文成本（元/篇）">
                    <a-input-number v-model:value="form.cost_news_yuan" :min="0" :precision="2" style="width: 100%" />
                  </a-form-item>
                </a-col>
                <a-col :xs="24" :sm="8">
                  <a-form-item label="代理默认发文进货价（元/篇）">
                    <a-input-number v-model:value="form.agent_news_yuan" :min="0" :precision="2" style="width: 100%" />
                  </a-form-item>
                </a-col>
                <a-col :xs="24" :sm="8">
                  <a-form-item label="直属用户端发文价（元/篇）">
                    <a-input-number v-model:value="form.direct_news_yuan" :min="0" :precision="2" style="width: 100%" />
                  </a-form-item>
                </a-col>
              </a-row>

              <a-divider orientation="left">黄页88 API 渠道凭证（加密存储）</a-divider>
              <a-row :gutter="16">
                <a-col :xs="24" :sm="12">
                  <a-form-item label="API 地址 (Base URL)">
                    <a-input v-model:value="form.base_url" placeholder="https://api.huangye88.com" />
                  </a-form-item>
                </a-col>
                <a-col :xs="24" :sm="12">
                  <a-form-item label="渠道 ID ($id)">
                    <a-input v-model:value="form.channel_id" placeholder="例如 10155" />
                  </a-form-item>
                </a-col>
              </a-row>
              <a-row :gutter="16">
                <a-col :xs="24" :sm="12">
                  <a-form-item label="渠道用户名 ($username)">
                    <a-input v-model:value="form.username" placeholder="渠道登录名" />
                  </a-form-item>
                </a-col>
                <a-col :xs="24" :sm="12">
                  <a-form-item :label="hasPassword ? '渠道密码（已配置，留空保持不变）' : '渠道密码 ($password)'">
                    <a-input-password
                      v-model:value="form.password"
                      :placeholder="hasPassword ? '留空不修改原密码' : '输入渠道 API 密码'"
                      autocomplete="new-password"
                    />
                  </a-form-item>
                </a-col>
              </a-row>

              <a-space>
                <a-button type="primary" :loading="savingConfig" @click="saveConfig">保存配置</a-button>
                <a-button :loading="testingChannel" @click="testChannel">测试黄页88连通性</a-button>
              </a-space>

              <a-alert
                v-if="testResult"
                class="mt-3"
                :type="testResult.ok ? 'success' : 'error'"
                show-icon
                :message="testResult.ok ? '黄页88认证成功' : '黄页88连通测试失败'"
                :description="testResult.message"
              />
            </a-form>
          </a-spin>
        </a-tab-pane>

        <!-- Tab 2: 代理定价与授权 -->
        <a-tab-pane key="agents" tab="代理定价与授权">
          <div class="mb-3">
            <a-space>
              <a-button :loading="loadingAgents" @click="loadAgents">刷新列表</a-button>
              <span class="field-hint">留空专属进货价表示沿用平台默认代理进货价。</span>
            </a-space>
          </div>
          <a-table
            :columns="agentCols"
            :data-source="agents"
            :loading="loadingAgents"
            row-key="agent_tenant_id"
            size="middle"
            :pagination="{ pageSize: 20 }"
          >
            <template #bodyCell="{ column, record }">
              <template v-if="column.key === 'platform_agent_enabled'">
                <a-tag :color="record.platform_agent_enabled === 1 ? 'green' : 'default'">
                  {{ record.platform_agent_enabled === 1 ? '已允许' : '已停用' }}
                </a-tag>
              </template>
              <template v-else-if="column.key === 'effective_agent_price'">
                开店 ¥{{ yuan(record.effective_agent_open_cents) }} / 发文 ¥{{ yuan(record.effective_agent_news_cents) }}
                <a-tag v-if="record.override_agent_open_cents !== null || record.override_agent_news_cents !== null" color="blue" style="margin-left: 6px">专属价</a-tag>
              </template>
              <template v-else-if="column.key === 'portal_visible'">
                <a-tag :color="record.portal_visible === 1 ? 'green' : 'orange'">
                  {{ record.portal_visible === 1 ? '显示' : '隐藏' }}
                </a-tag>
              </template>
              <template v-else-if="column.key === 'customer_price'">
                开店 ¥{{ yuan(record.customer_open_cents) }} / 发文 ¥{{ yuan(record.customer_news_cents) }}
              </template>
              <template v-else-if="column.key === 'action'">
                <a-button type="link" size="small" @click="openEditAgent(record)">调价/授权</a-button>
              </template>
            </template>
          </a-table>
        </a-tab-pane>

        <!-- Tab 3: 渠道账务 -->
        <a-tab-pane key="channel" tab="黄页88渠道账务">
          <a-space class="mb-3" wrap>
            <a-radio-group v-model:value="channelRecordType" button-style="solid" @change="loadChannelRecords">
              <a-radio-button value="channel">渠道基本资料</a-radio-button>
              <a-radio-button value="charge">渠道充值记录</a-radio-button>
              <a-radio-button value="record">渠道消费记录</a-radio-button>
            </a-radio-group>
            <a-button :loading="loadingChannelData" @click="loadChannelRecords">查询</a-button>
            <a-divider type="vertical" />
            <a-input-number v-model:value="chargeUid" :min="1" placeholder="黄页88 UID" style="width: 150px" />
            <a-popconfirm title="确认调用渠道接口为该 UID 充值信息数？将消耗上游渠道余额" @confirm="onChargeItem">
              <a-button :loading="chargingItem">为店铺充信息数</a-button>
            </a-popconfirm>
          </a-space>
          <a-spin :spinning="loadingChannelData">
            <pre class="json-viewer">{{ channelDataText }}</pre>
          </a-spin>
        </a-tab-pane>

        <!-- Tab 4: 订单流水 -->
        <a-tab-pane key="orders" tab="订单与分账流水">
          <a-space class="mb-3" wrap>
            <a-select v-model:value="orderFilter.biz_type" allow-clear placeholder="业务类型" style="width: 140px" @change="loadOrders(1)">
              <a-select-option value="shop_open">B2B 开店</a-select-option>
              <a-select-option value="news_publish">B2B 发文</a-select-option>
            </a-select>
            <a-select v-model:value="orderFilter.status" allow-clear placeholder="订单状态" style="width: 140px" @change="loadOrders(1)">
              <a-select-option value="succeeded">成功</a-select-option>
              <a-select-option value="refunded">已退款</a-select-option>
              <a-select-option value="paid">处理中</a-select-option>
              <a-select-option value="unknown">状态未知</a-select-option>
            </a-select>
            <a-button :loading="loadingOrders" @click="loadOrders(orderPage)">刷新</a-button>
          </a-space>
          <a-table
            :columns="orderCols"
            :data-source="orders"
            :loading="loadingOrders"
            :pagination="orderPagination"
            row-key="id"
            size="small"
            @change="onOrderTableChange"
          >
            <template #bodyCell="{ column, record }">
              <template v-if="column.key === 'biz_type'">
                {{ record.biz_type === 'shop_open' ? 'B2B 开店' : 'B2B 发文' }}
              </template>
              <template v-else-if="column.key === 'gross'">¥{{ yuan(record.gross_cents) }}</template>
              <template v-else-if="column.key === 'super'">¥{{ yuan(record.super_profit_cents) }}</template>
              <template v-else-if="column.key === 'agent'">¥{{ yuan(record.agent_profit_cents) }}</template>
              <template v-else-if="column.key === 'status'">
                <a-tag :color="statusColor(record.status)">{{ statusLabel(record.status) }}</a-tag>
              </template>
              <template v-else-if="column.key === 'created_at'">{{ formatDateTime(record.created_at) }}</template>
            </template>
          </a-table>
        </a-tab-pane>
      </a-tabs>
    </SectionCard>

    <a-modal
      v-model:open="agentModalOpen"
      :title="`调整代理 B2B 店铺配置：${editingAgent?.agent_name || ''}`"
      :confirm-loading="savingAgent"
      @ok="saveAgentOverride"
    >
      <a-form layout="vertical">
        <a-form-item label="允许该代理使用 B2B 店铺功能">
          <a-switch
            :checked="agentForm.platform_agent_enabled === 1"
            checked-children="允许"
            un-checked-children="停用"
            @change="(v: boolean) => (agentForm.platform_agent_enabled = v ? 1 : 0)"
          />
        </a-form-item>
        <a-form-item label="专属开店进货价（元，留空沿用全局默认）">
          <a-input-number v-model:value="agentForm.override_open_yuan" :min="0" :precision="2" style="width: 100%" placeholder="留空则沿用平台默认代理开店价" />
        </a-form-item>
        <a-form-item label="专属发文进货价（元/篇，留空沿用全局默认）">
          <a-input-number v-model:value="agentForm.override_news_yuan" :min="0" :precision="2" style="width: 100%" placeholder="留空则沿用平台默认代理发文价" />
        </a-form-item>
      </a-form>
    </a-modal>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { message } from 'ant-design-vue'
import PageHeader from '@/components/PageHeader.vue'
import SectionCard from '@/components/SectionCard.vue'
import { formatDateTime } from '@/utils/dateTime'
import { b2bShopApi, type B2BAgentConfigItem, type B2BOrder } from '@/api/b2bShop'

const activeTab = ref('config')
const loadingConfig = ref(false)
const savingConfig = ref(false)
const testingChannel = ref(false)
const hasPassword = ref(false)
const testResult = ref<{ ok: boolean; message: string } | null>(null)

const form = reactive({
  channel_id: '',
  username: '',
  password: '',
  base_url: 'https://api.huangye88.com',
  global_enabled: 1,
  direct_portal_visible: 1,
  cost_open_yuan: 0,
  cost_news_yuan: 0,
  agent_open_yuan: 20,
  agent_news_yuan: 3,
  direct_open_yuan: 20,
  direct_news_yuan: 3,
})

function yuan(cents: number | null | undefined): string {
  return ((cents || 0) / 100).toFixed(2)
}

function toCents(v: number | null | undefined): number {
  return Math.round(Number(v || 0) * 100)
}

async function loadConfig() {
  loadingConfig.value = true
  try {
    const { data } = await b2bShopApi.getConfig()
    form.channel_id = data.channel_id || ''
    form.username = data.username || ''
    form.password = ''
    form.base_url = data.base_url || 'https://api.huangye88.com'
    form.global_enabled = data.global_enabled
    form.direct_portal_visible = data.direct_portal_visible
    form.cost_open_yuan = (data.cost_open_cents || 0) / 100
    form.cost_news_yuan = (data.cost_news_cents || 0) / 100
    form.agent_open_yuan = (data.agent_open_cents || 0) / 100
    form.agent_news_yuan = (data.agent_news_cents || 0) / 100
    form.direct_open_yuan = (data.direct_open_cents || 0) / 100
    form.direct_news_yuan = (data.direct_news_cents || 0) / 100
    hasPassword.value = !!data.has_password
  } finally {
    loadingConfig.value = false
  }
}

async function saveConfig() {
  savingConfig.value = true
  try {
    const payload = {
      channel_id: form.channel_id.trim(),
      username: form.username.trim(),
      password: form.password ? form.password : undefined,
      base_url: form.base_url.trim() || 'https://api.huangye88.com',
      global_enabled: form.global_enabled,
      direct_portal_visible: form.direct_portal_visible,
      cost_open_cents: toCents(form.cost_open_yuan),
      cost_news_cents: toCents(form.cost_news_yuan),
      agent_open_cents: toCents(form.agent_open_yuan),
      agent_news_cents: toCents(form.agent_news_yuan),
      direct_open_cents: toCents(form.direct_open_yuan),
      direct_news_cents: toCents(form.direct_news_yuan),
    }
    const { data } = await b2bShopApi.saveConfig(payload)
    hasPassword.value = !!data.has_password
    form.password = ''
    message.success('B2B 店铺配置已保存')
  } finally {
    savingConfig.value = false
  }
}

async function testChannel() {
  testingChannel.value = true
  testResult.value = null
  try {
    const { data } = await b2bShopApi.testChannel()
    testResult.value = { ok: !!data.ok, message: data.message || (data.ok ? '连接正常' : '连接异常') }
  } catch (err: any) {
    testResult.value = { ok: false, message: err?.response?.data?.error || err?.message || '请求失败' }
  } finally {
    testingChannel.value = false
  }
}

// ── 代理定价与授权 ──
const loadingAgents = ref(false)
const agents = ref<B2BAgentConfigItem[]>([])
const agentModalOpen = ref(false)
const savingAgent = ref(false)
const editingAgent = ref<B2BAgentConfigItem | null>(null)
const agentForm = reactive<{
  platform_agent_enabled: number
  override_open_yuan: number | null
  override_news_yuan: number | null
}>({
  platform_agent_enabled: 1,
  override_open_yuan: null,
  override_news_yuan: null,
})

const agentCols = [
  { title: '代理 ID', dataIndex: 'agent_tenant_id', width: 90 },
  { title: '代理名称', dataIndex: 'agent_name' },
  { title: '平台授权', key: 'platform_agent_enabled', width: 100 },
  { title: '代理进货价', key: 'effective_agent_price', width: 250 },
  { title: '代理设用户端显隐', key: 'portal_visible', width: 140 },
  { title: '代理设用户端售价', key: 'customer_price', width: 220 },
  { title: '操作', key: 'action', width: 110 },
]

async function loadAgents() {
  loadingAgents.value = true
  try {
    const { data } = await b2bShopApi.listAgents()
    agents.value = data.items || []
  } finally {
    loadingAgents.value = false
  }
}

function openEditAgent(row: B2BAgentConfigItem) {
  editingAgent.value = row
  agentForm.platform_agent_enabled = row.platform_agent_enabled
  agentForm.override_open_yuan = row.override_agent_open_cents !== null ? row.override_agent_open_cents / 100 : null
  agentForm.override_news_yuan = row.override_agent_news_cents !== null ? row.override_agent_news_cents / 100 : null
  agentModalOpen.value = true
}

async function saveAgentOverride() {
  if (!editingAgent.value) return
  savingAgent.value = true
  try {
    await b2bShopApi.updateAgent(editingAgent.value.agent_tenant_id, {
      platform_agent_enabled: agentForm.platform_agent_enabled,
      override_agent_open_cents: agentForm.override_open_yuan !== null ? toCents(agentForm.override_open_yuan) : null,
      override_agent_news_cents: agentForm.override_news_yuan !== null ? toCents(agentForm.override_news_yuan) : null,
    })
    message.success('代理配置已更新')
    agentModalOpen.value = false
    loadAgents()
  } finally {
    savingAgent.value = false
  }
}

// ── 渠道账务 ──
const channelRecordType = ref<'channel' | 'charge' | 'record'>('channel')
const loadingChannelData = ref(false)
const channelData = ref<unknown>(null)
const chargeUid = ref<number | undefined>(undefined)
const chargingItem = ref(false)

const channelDataText = computed(() =>
  channelData.value ? JSON.stringify(channelData.value, null, 2) : '点击「查询」拉取黄页88渠道数据',
)

async function loadChannelRecords() {
  loadingChannelData.value = true
  try {
    const { data } = await b2bShopApi.getChannelRecords(channelRecordType.value)
    channelData.value = data.data
  } finally {
    loadingChannelData.value = false
  }
}

async function onChargeItem() {
  if (!chargeUid.value) {
    message.warning('请输入黄页88用户 UID')
    return
  }
  chargingItem.value = true
  try {
    const { data } = await b2bShopApi.chargeItem(chargeUid.value)
    message.success('充值信息数调用成功')
    channelData.value = data.data
  } finally {
    chargingItem.value = false
  }
}

// ── 订单流水 ──
const loadingOrders = ref(false)
const orders = ref<B2BOrder[]>([])
const orderTotal = ref(0)
const orderPage = ref(1)
const orderFilter = reactive<{ biz_type?: string; status?: string }>({})

const orderCols = [
  { title: 'ID', dataIndex: 'id', width: 70 },
  { title: '企业 ID', dataIndex: 'tenant_id', width: 90 },
  { title: '代理 ID', dataIndex: 'agent_tenant_id', width: 90 },
  { title: '业务', key: 'biz_type', width: 100 },
  { title: '客户实付', key: 'gross', width: 100 },
  { title: '超管收益', key: 'super', width: 100 },
  { title: '代理收益', key: 'agent', width: 100 },
  { title: '状态', key: 'status', width: 100 },
  { title: '错误信息', dataIndex: 'error_msg', ellipsis: true },
  { title: '时间', key: 'created_at', width: 170 },
]

const orderPagination = computed(() => ({
  current: orderPage.value,
  pageSize: 20,
  total: orderTotal.value,
  showTotal: (t: number) => `共 ${t} 条`,
}))

function statusColor(s: string) {
  return ({ succeeded: 'green', refunded: 'orange', paid: 'blue', unknown: 'red' } as Record<string, string>)[s] || 'default'
}
function statusLabel(s: string) {
  return ({ succeeded: '成功', refunded: '已退款', paid: '处理中', unknown: '状态未知' } as Record<string, string>)[s] || s
}

async function loadOrders(page = 1) {
  orderPage.value = page
  loadingOrders.value = true
  try {
    const { data } = await b2bShopApi.listOrders({
      page,
      page_size: 20,
      biz_type: orderFilter.biz_type || undefined,
      status: orderFilter.status || undefined,
    })
    orders.value = data.items || []
    orderTotal.value = data.total || 0
  } finally {
    loadingOrders.value = false
  }
}

function onOrderTableChange(pag: { current?: number }) {
  loadOrders(pag.current || 1)
}

watch(activeTab, (k) => {
  if (k === 'agents' && !agents.value.length) loadAgents()
  if (k === 'orders' && !orders.value.length) loadOrders(1)
})

onMounted(() => {
  loadConfig()
})
</script>

<style scoped>
.field-hint {
  margin-top: 4px;
  font-size: 12px;
  color: var(--ink-3, #64748b);
}
.json-viewer {
  max-height: 460px;
  overflow: auto;
  padding: 14px;
  border-radius: 8px;
  background: var(--surface-2, #f8fafc);
  border: 1px solid var(--line, #e2e8f0);
  font-size: 12px;
  line-height: 1.5;
}
.mb-3 { margin-bottom: 12px; }
.mt-3 { margin-top: 12px; }
</style>
