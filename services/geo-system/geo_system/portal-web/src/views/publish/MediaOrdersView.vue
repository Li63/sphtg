<template>
  <div class="page-wrap">
    <PageHeader
      eyebrow="04 内容发布"
      title="发布记录"
      :subtitle="auth.readOnly
        ? '查看媒体发布结果与审核状态'
        : '查看在媒体广场提交的投放订单、审核与发布状态,可发起退稿/改稿沟通'"
    />

    <a-card>
      <FilterToolbar>
        <a-space wrap>
          <a-select v-if="auth.canViewMediaSquare" v-model:value="filter.provider_id" allow-clear placeholder="媒体平台" style="width: 150px">
            <a-select-option v-for="p in providers" :key="p.id" :value="p.id">{{ p.name }}</a-select-option>
          </a-select>
          <a-select v-model:value="filter.model_id" allow-clear placeholder="媒体类型" style="width: 140px">
            <a-select-option v-for="m in MODEL_TYPES" :key="m.id" :value="m.id">{{ m.label }}</a-select-option>
          </a-select>
          <a-select v-model:value="filter.review_status" allow-clear placeholder="审核状态" style="width: 140px">
            <a-select-option value="pending">待审核</a-select-option>
            <a-select-option value="approved">审核通过</a-select-option>
            <a-select-option value="rejected">审核拒绝</a-select-option>
          </a-select>
          <a-select v-model:value="filter.external_status" allow-clear placeholder="订单状态" style="width: 150px">
            <a-select-option v-for="opt in EXTERNAL_STATUS_OPTIONS" :key="opt.value" :value="opt.value">
              {{ opt.label }}
            </a-select-option>
          </a-select>
          <a-button type="primary" @click="onQuery">查询</a-button>
          <a-button v-if="auth.canManage" :loading="loading" @click="reload">刷新</a-button>
        </a-space>
        <template #actions>
          <a-button
            type="primary"
            :disabled="selectedRowKeys.length === 0"
            :loading="exportLoading"
            @click="exportSelected"
          >
            导出已选（{{ selectedRowKeys.length }}）
          </a-button>
        </template>
      </FilterToolbar>

      <a-table
        :columns="columns"
        :data-source="rows"
        :loading="loading"
        row-key="id"
        :row-selection="rowSelection"
        :pagination="{
          current: page,
          pageSize,
          total,
          showSizeChanger: true,
          onChange: (p: number, ps: number) => { page = p; pageSize = ps; reload() },
        }"
      >
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'article'">
            <a class="cell-article" :title="record.article_title || `文章 #${record.article_id}`" @click="goArticle(record)">
              {{ record.article_title || `文章 #${record.article_id}` }}
            </a>
          </template>

          <template v-else-if="column.key === 'url'">
            <a v-if="safeUrl(record.published_url)" :href="safeUrl(record.published_url)" target="_blank" rel="noopener">打开</a>
            <span v-else class="text-gray-400">—</span>
          </template>

          <template v-else-if="column.key === 'media'">
            <div class="cell-media">
              <strong>{{ record.extra?.resource_name || '—' }}</strong>
              <div class="cell-media__sub">{{ modelLabel(record.extra?.model_id) }}</div>
            </div>
          </template>

          <template v-else-if="column.key === 'provider'">
            <a-tag color="purple" :bordered="false">{{ record.extra?.provider_name || '—' }}</a-tag>
          </template>

          <template v-else-if="column.key === 'price'">
            <span class="cell-price">{{ record.extra?.price ? Number(record.extra.price).toFixed(2) : '—' }}</span>
          </template>

          <template v-else-if="column.key === 'time'">
            <div class="cell-time">
              <div>{{ fmtShort(record.created_at) }}</div>
              <div v-if="record.published_at" class="cell-time__done">{{ fmtShort(record.published_at) }}</div>
            </div>
          </template>

          <template v-else-if="column.key === 'status'">
            <a-tag :color="resolveOrderStatus(record).color" :bordered="false">
              {{ resolveOrderStatus(record).label }}
            </a-tag>
            <a-tooltip v-if="record.extra?.reject_reason" :title="record.extra.reject_reason">
              <i class="i-mdi-information-outline ml-1 text-gray-400" />
            </a-tooltip>
            <a-badge
              v-if="record.extra?.rewrite_status && record.extra.rewrite_status !== 'none'"
              status="processing"
              text="改稿"
              class="ml-1"
            />
          </template>

          <template v-else-if="column.key === 'actions'">
            <a-space :size="4" wrap>
              <a-button type="link" size="small" @click="openDetail(record)">详情</a-button>
              <!-- 终态订单显示"重发",其余显示"复制";二者互斥,避免语义重叠造成困惑 -->
              <template v-if="auth.canManage">
                <a-button v-if="!canResendOrder(record)" type="link" size="small" @click="onCopyOrder(record)">复制</a-button>
                <a-button v-else type="link" size="small" @click="onResendOrder(record)">重发</a-button>
                <a-button v-if="canRewriteOrder(record)" type="link" size="small" @click="openDetail(record, true)">改稿</a-button>
                <a-button v-if="canRefundOrder(record)" type="link" danger size="small" @click="openRefund(record)">退稿</a-button>
              </template>
            </a-space>
          </template>
        </template>
      </a-table>
    </a-card>

    <a-modal
      v-if="auth.canManage"
      v-model:open="refundOpen"
      title="退稿申请"
      :confirm-loading="refundLoading"
      @ok="onConfirmRefund"
    >
      <a-alert type="warning" show-icon class="mb-3"
        message="退稿申请将提交平台审核;通过后将退回稿件并退款。" />
      <a-form layout="vertical">
        <a-form-item label="退稿原因" required>
          <a-textarea v-model:value="refundText" :rows="3" maxlength="200" placeholder="请说明退稿原因" />
        </a-form-item>
      </a-form>
    </a-modal>

    <MediaOrderDetailModal
      :open="detailOpen"
      :record="detailRecord"
      :refreshing="refreshing"
      :acting="acting"
      :focus-rewrite="focusRewrite"
      :read-only="auth.readOnly"
      @update:open="onDetailOpenChange"
      @refresh="onRefreshDetail"
      @refund="openRefund"
      @copy="onCopyOrder"
      @resend="onResendOrder"
      @changed="onRefreshDetail"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { message, Modal } from 'ant-design-vue'
import { useRouter } from 'vue-router'
import PageHeader from '@/components/PageHeader.vue'
import FilterToolbar from '@/components/FilterToolbar.vue'
import MediaOrderDetailModal from './MediaOrderDetailModal.vue'
import { useAuthStore } from '@/stores/auth'
import { formatDateTime } from '@/utils/dateTime'
import {
  mediaSquareApi,
  MODEL_TYPES,
  modelLabel,
  safeUrl,
  type MediaOrder,
  type MediaProvider,
  type PlaceOrderBody,
  EXTERNAL_STATUS_OPTIONS,
  resolveOrderStatus,
  canRefundOrder,
  canRewriteOrder,
  canResendOrder,
  effectiveExternalStatus,
} from '@/api/mediaSquare'

const router = useRouter()
const auth = useAuthStore()

const filter = reactive<{
  provider_id?: number
  model_id?: number
  review_status?: string
  external_status?: number
}>({})

const providers = ref<MediaProvider[]>([])
const defaultProviderId = computed(() => providers.value.reduce((min, p) => min === 0 || p.id < min ? p.id : min, 0))
const rows = ref<MediaOrder[]>([])
const total = ref(0)
const page = ref(1)
const pageSize = ref(20)
const loading = ref(false)
const exportLoading = ref(false)
const selectedRowKeys = ref<number[]>([])

function isPublishedForExport(r: MediaOrder): boolean {
  return r.status === 'success' && effectiveExternalStatus(r) === 1002
}

const rowSelection = computed(() => ({
  selectedRowKeys: selectedRowKeys.value,
  preserveSelectedRowKeys: true,
  onChange: (keys: Array<string | number>) => {
    selectedRowKeys.value = keys.map(Number)
  },
  getCheckboxProps: (record: MediaOrder) => ({
    disabled: !isPublishedForExport(record),
  }),
}))

const refundOpen = ref(false)
const refundText = ref('')
const refundLoading = ref(false)
const targetOrder = ref<MediaOrder | null>(null)

const detailOpen = ref(false)
const detailRecord = ref<MediaOrder | null>(null)
const refreshing = ref(false)
const acting = ref(false)
const focusRewrite = ref(false)

const columns = computed(() => [
  { title: '文章', key: 'article', ellipsis: true },
  { title: '发布网址', key: 'url', width: 80 },
  { title: '媒体名称', key: 'media', width: 160 },
  { title: '发布平台', key: 'provider', width: 120 },
  ...(auth.canViewFinance ? [{ title: '文章费用', key: 'price', width: 100, align: 'right' as const }] : []),
  { title: '提交/完成时间', key: 'time', width: 160 },
  { title: '状态', key: 'status', width: 130 },
  { title: '操作', key: 'actions', width: auth.canManage ? 220 : 80 },
])

// 按当前订单参数(含类型专属字段)重新构建 place 请求。
function buildResubmitBody(r: MediaOrder): PlaceOrderBody | null {
  const e = r.extra
  if (!r.article_id || !e?.resource_id || !e?.model_id) return null
  return {
    provider_id: e.provider_id || defaultProviderId.value,
    article_id: r.article_id,
    model_id: e.model_id,
    resource_ids: [e.resource_id],
    owner: e.owner || undefined,
    remark: e.remark || undefined,
    price_type: e.price_type,
    keyword: e.keyword || undefined,
    news_links: e.news_links || undefined,
    business_license: e.business_license || undefined,
    company_logo: e.company_logo || undefined,
    baike_site_url: e.baike_site_url || undefined,
    wx_original_url: e.wx_original_url || undefined,
    wx_cover: e.wx_cover || undefined,
  }
}

function onCopyOrder(r: MediaOrder) {
  Modal.confirm({
    title: '复制订单',
    content: `按相同参数将《${r.article_title || '文章 #' + r.article_id}》再投放到「${r.extra?.resource_name || '该媒体'}」一次?`,
    okText: '确认下单',
    onOk: () => doResubmit(r),
  })
}

function onResendOrder(r: MediaOrder) {
  Modal.confirm({
    title: '重发订单',
    content: `上次订单已${resolveOrderStatus(r).label};按相同参数重新投放到「${r.extra?.resource_name || '该媒体'}」?`,
    okText: '确认重发',
    onOk: () => doResubmit(r),
  })
}

async function doResubmit(r: MediaOrder) {
  const body = buildResubmitBody(r)
  if (!body) {
    message.error('订单关键参数缺失,无法重新下单')
    return
  }
  acting.value = true
  try {
    const { data } = await mediaSquareApi.place(body)
    if (data.skipped && data.skipped.length > 0) {
      message.warning(`提交失败:${data.skipped[0].reason}`)
    } else {
      message.success('已提交,等待平台审核')
      reload()
    }
  } catch (e: unknown) {
    message.error((e as { response?: { data?: { error?: string } } })?.response?.data?.error || '提交失败')
  } finally {
    acting.value = false
  }
}

function openRefund(r: MediaOrder) {
  const providerId = r.extra?.provider_id || defaultProviderId.value
  const provider = providers.value.find((item) => item.id === providerId)
  if (provider && !provider.supports_refund) {
    message.warning('本媒体源需人工退稿，请联系上游')
    return
  }
  targetOrder.value = r
  refundText.value = ''
  refundOpen.value = true
}

async function onConfirmRefund() {
  if (!targetOrder.value || !refundText.value.trim()) {
    message.error('请填写退稿原因')
    return
  }
  refundLoading.value = true
  try {
    await mediaSquareApi.refund(targetOrder.value.id, refundText.value)
    message.success('退稿申请已提交')
    refundOpen.value = false
    reload()
    if (detailOpen.value && detailRecord.value?.id === targetOrder.value.id) {
      await onRefreshDetail()
    }
  } catch (e: unknown) {
    message.error((e as { response?: { data?: { error?: string } } })?.response?.data?.error || '操作失败')
  } finally {
    refundLoading.value = false
  }
}

function openDetail(r: MediaOrder, rewrite = false) {
  detailRecord.value = r
  focusRewrite.value = rewrite
  detailOpen.value = true
}

function onDetailOpenChange(v: boolean) {
  detailOpen.value = v
  if (!v) {
    setTimeout(() => {
      if (!detailOpen.value) {
        detailRecord.value = null
        focusRewrite.value = false
      }
    }, 240)
  }
}

async function onRefreshDetail() {
  if (!detailRecord.value) return
  refreshing.value = true
  try {
    const { data } = await mediaSquareApi.refresh(detailRecord.value.id)
    const fresh = normalizeExtra(data)
    detailRecord.value = fresh
    const idx = rows.value.findIndex((x) => x.id === fresh.id)
    if (idx >= 0) rows.value[idx] = fresh
  } catch (e: unknown) {
    message.error((e as { response?: { data?: { error?: string } } })?.response?.data?.error || '刷新失败')
  } finally {
    refreshing.value = false
  }
}

const fmtShort = (value?: string) => formatDateTime(value)

function goArticle(r: MediaOrder) {
  if (!r.article_id) return
  router.push({ name: 'article-detail', params: { id: r.article_id } })
}

function onQuery() {
  page.value = 1
  selectedRowKeys.value = []
  reload()
}

function responseFilename(disposition?: string): string {
  if (!disposition) return '媒体发布记录.xlsx'
  const encoded = disposition.match(/filename\*=UTF-8''([^;]+)/i)?.[1]
  if (encoded) {
    try {
      return decodeURIComponent(encoded)
    } catch {
      // 继续尝试兼容 filename。
    }
  }
  return disposition.match(/filename="?([^";]+)"?/i)?.[1] || '媒体发布记录.xlsx'
}

async function exportErrorMessage(error: unknown): Promise<string> {
  const data = (error as { response?: { data?: unknown } })?.response?.data
  if (data instanceof Blob) {
    try {
      const parsed = JSON.parse(await data.text()) as { error?: string }
      if (parsed.error) return parsed.error
    } catch {
      // 非 JSON 错误响应使用统一文案。
    }
  }
  if (data && typeof data === 'object' && 'error' in data) {
    return String((data as { error?: unknown }).error || '导出失败')
  }
  return '导出失败，请稍后重试'
}

async function exportSelected() {
  if (selectedRowKeys.value.length === 0) return
  exportLoading.value = true
  try {
    const response = await mediaSquareApi.exportOrders(selectedRowKeys.value)
    const href = URL.createObjectURL(response.data)
    const link = document.createElement('a')
    link.href = href
    link.download = responseFilename(response.headers['content-disposition'])
    document.body.appendChild(link)
    link.click()
    link.remove()
    URL.revokeObjectURL(href)
    selectedRowKeys.value = []
    message.success('导出成功')
  } catch (error: unknown) {
    message.error(await exportErrorMessage(error))
  } finally {
    exportLoading.value = false
  }
}

async function reload() {
  loading.value = true
  try {
    const { data } = await mediaSquareApi.listOrders({
      provider_id: filter.provider_id,
      model_id: filter.model_id,
      review_status: filter.review_status,
      external_status: filter.external_status,
      page: page.value,
      page_size: pageSize.value,
    })
    rows.value = data.items.map((it) => normalizeExtra(it))
    total.value = data.total
  } finally {
    loading.value = false
  }
}

function normalizeExtra(it: MediaOrder): MediaOrder {
  const raw = it.extra as unknown
  if (typeof raw === 'string' && raw.length > 0) {
    try {
      it.extra = JSON.parse(raw)
    } catch {
      // 忽略
    }
  }
  return it
}

onMounted(async () => {
  if (auth.canViewMediaSquare) {
    try {
      const { data } = await mediaSquareApi.listProviders(true)
      providers.value = data.items || []
    } finally {
      reload()
    }
  } else {
    reload()
  }
})
</script>

<style scoped>
.cell-article {
  display: inline-block;
  max-width: 100%;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  vertical-align: middle;
  color: var(--g-text-1, #1f1f1f);
  font-weight: 500;
  cursor: pointer;
}
.cell-article:hover { color: var(--g-primary); }
.cell-media { line-height: 1.4; }
.cell-media__sub {
  font-size: 11px;
  color: var(--g-text-4, #8c8c8c);
  margin-top: 2px;
}
.cell-price {
  font-weight: 600;
  color: #e63946;
}
.cell-time {
  font-size: 12px;
  line-height: 1.5;
  color: var(--g-text-3, #595959);
}
.cell-time__done { color: var(--g-text-4, #8c8c8c); }
@media (max-width: 480px) {
  .cell-article { max-width: 220px; white-space: normal; word-break: break-word; }
  .cell-time { min-width: 112px; }
}
</style>
