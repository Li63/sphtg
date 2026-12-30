<template>
  <div class="page">
    <PageHeader
      eyebrow="B2B COMMERCE"
      title="B2B 店铺设置"
      description="设置名下企业用户端是否显示「B2B 店铺」功能及售价；客户开店/发文产生的差价自动结算进您的钱包。"
    />

    <SectionCard flush>
      <a-tabs v-model:activeKey="activeTab" class="b2b-tabs">
        <a-tab-pane key="config" tab="显隐与售价设置">
          <a-spin :spinning="loading">
            <a-alert
              v-if="cfg && (cfg.global_enabled !== 1 || cfg.platform_agent_enabled !== 1)"
              type="warning"
              show-icon
              class="mb-4"
              message="平台当前未开放您的 B2B 店铺权限，名下企业端暂无法看到该功能，请联系平台管理员。"
            />

            <a-form layout="vertical" style="max-width: 680px">
              <a-form-item label="名下用户端是否显示「B2B 店铺」主菜单">
                <a-switch
                  :checked="form.portal_visible === 1"
                  checked-children="显示"
                  un-checked-children="隐藏"
                  @change="(v: boolean) => (form.portal_visible = v ? 1 : 0)"
                />
                <div class="hint">关闭后，您名下所有企业端都将隐藏「B2B 店铺」菜单并禁止访问接口。</div>
              </a-form-item>

              <a-row :gutter="20">
                <a-col :xs="24" :sm="12">
                  <a-card size="small" title="开店价格（元/次）">
                    <div class="cost-row">
                      <span>平台进货价：</span>
                      <strong>¥{{ yuan(cfg?.agent_open_cents) }}</strong>
                    </div>
                    <a-form-item label="卖给名下用户端的价格（元）" style="margin-bottom: 8px">
                      <a-input-number
                        v-model:value="form.customer_open_yuan"
                        :min="(cfg?.agent_open_cents || 0) / 100"
                        :precision="2"
                        style="width: 100%"
                      />
                    </a-form-item>
                    <div class="profit-row">
                      每单预计差价收益：<strong>¥{{ openProfitYuan }}</strong>
                    </div>
                  </a-card>
                </a-col>

                <a-col :xs="24" :sm="12">
                  <a-card size="small" title="发文价格（元/篇）">
                    <div class="cost-row">
                      <span>平台进货价：</span>
                      <strong>¥{{ yuan(cfg?.agent_news_cents) }}</strong>
                    </div>
                    <a-form-item label="卖给名下用户端的价格（元）" style="margin-bottom: 8px">
                      <a-input-number
                        v-model:value="form.customer_news_yuan"
                        :min="(cfg?.agent_news_cents || 0) / 100"
                        :precision="2"
                        style="width: 100%"
                      />
                    </a-form-item>
                    <div class="profit-row">
                      每篇预计差价收益：<strong>¥{{ newsProfitYuan }}</strong>
                    </div>
                  </a-card>
                </a-col>
              </a-row>

              <div class="mt-4">
                <a-button type="primary" :loading="saving" @click="save">保存设置</a-button>
              </div>
            </a-form>
          </a-spin>
        </a-tab-pane>

        <a-tab-pane key="orders" tab="名下客户消费与收益">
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
            @change="onOrderChange"
          >
            <template #emptyText>
              <a-empty description="暂无名下客户 B2B 订单" />
            </template>
            <template #bodyCell="{ column, record }">
              <template v-if="column.key === 'biz_type'">
                {{ record.biz_type === 'shop_open' ? 'B2B 开店' : 'B2B 发文' }}
              </template>
              <template v-else-if="column.key === 'gross'">¥{{ yuan(record.gross_cents) }}</template>
              <template v-else-if="column.key === 'profit'">¥{{ yuan(record.agent_profit_cents) }}</template>
              <template v-else-if="column.key === 'status'">
                <a-tag :color="statusColor(record.status)">{{ statusLabel(record.status) }}</a-tag>
              </template>
              <template v-else-if="column.key === 'created_at'">{{ formatDateTime(record.created_at) }}</template>
            </template>
          </a-table>
        </a-tab-pane>
      </a-tabs>
    </SectionCard>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { message } from 'ant-design-vue'
import PageHeader from '@/components/ui/PageHeader.vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import { formatDateTime } from '@/utils/dateTime'
import { agentB2bShopApi, type AgentB2BConfig, type AgentB2BOrder } from '@/api/b2bShop'

const activeTab = ref('config')
const loading = ref(false)
const saving = ref(false)
const cfg = ref<AgentB2BConfig | null>(null)

const form = reactive({
  portal_visible: 1,
  customer_open_yuan: 20,
  customer_news_yuan: 3,
})

function yuan(cents: number | null | undefined): string {
  return ((cents || 0) / 100).toFixed(2)
}

const openProfitYuan = computed(() => {
  const cost = (cfg.value?.agent_open_cents || 0) / 100
  return Math.max(0, (form.customer_open_yuan || 0) - cost).toFixed(2)
})

const newsProfitYuan = computed(() => {
  const cost = (cfg.value?.agent_news_cents || 0) / 100
  return Math.max(0, (form.customer_news_yuan || 0) - cost).toFixed(2)
})

async function loadConfig() {
  loading.value = true
  try {
    const { data } = await agentB2bShopApi.getConfig()
    cfg.value = data
    form.portal_visible = data.portal_visible
    form.customer_open_yuan = (data.customer_open_cents || 0) / 100
    form.customer_news_yuan = (data.customer_news_cents || 0) / 100
  } finally {
    loading.value = false
  }
}

async function save() {
  const openCents = Math.round(Number(form.customer_open_yuan || 0) * 100)
  const newsCents = Math.round(Number(form.customer_news_yuan || 0) * 100)
  if (cfg.value && openCents < cfg.value.agent_open_cents) {
    message.warning(`开店售价不能低于进货价 ¥${yuan(cfg.value.agent_open_cents)}`)
    return
  }
  if (cfg.value && newsCents < cfg.value.agent_news_cents) {
    message.warning(`发文售价不能低于进货价 ¥${yuan(cfg.value.agent_news_cents)}`)
    return
  }
  saving.value = true
  try {
    const { data } = await agentB2bShopApi.saveConfig({
      portal_visible: form.portal_visible,
      customer_open_cents: openCents,
      customer_news_cents: newsCents,
    })
    cfg.value = data
    message.success('B2B 店铺设置已保存')
  } finally {
    saving.value = false
  }
}

const loadingOrders = ref(false)
const orders = ref<AgentB2BOrder[]>([])
const orderTotal = ref(0)
const orderPage = ref(1)
const orderFilter = reactive<{ biz_type?: string; status?: string }>({})

const orderCols = [
  { title: '订单 ID', dataIndex: 'id', width: 80 },
  { title: '企业 ID', dataIndex: 'tenant_id', width: 90 },
  { title: '业务', key: 'biz_type', width: 100 },
  { title: '客户实付', key: 'gross', width: 110 },
  { title: '我的收益', key: 'profit', width: 110 },
  { title: '状态', key: 'status', width: 100 },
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
    const { data } = await agentB2bShopApi.listOrders({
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

function onOrderChange(pag: { current?: number }) {
  loadOrders(pag.current || 1)
}

watch(activeTab, (k) => {
  if (k === 'orders' && !orders.value.length) loadOrders(1)
})

onMounted(() => {
  loadConfig()
})
</script>

<style scoped>
.b2b-tabs {
  padding: 0 20px 20px;
}
.hint {
  margin-top: 4px;
  font-size: 12px;
  color: var(--ink-3, #64748b);
}
.cost-row {
  margin-bottom: 12px;
  color: var(--ink-2, #475569);
}
.profit-row {
  font-size: 13px;
  color: #15803d;
}
.mb-3 { margin-bottom: 12px; }
.mb-4 { margin-bottom: 16px; }
.mt-4 { margin-top: 16px; }
</style>
