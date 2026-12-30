<template>
  <div class="page-wrap">
    <PageHeader
      eyebrow="REVIEW QUEUE"
      title="媒体广场审核"
      subtitle="企业提交的外部媒体投放订单,通过后才会真正下单扣费"
    />

    <!-- 多上游平台管理:仅中心可见;独立节点从中心读取平台与资源。 -->
    <SectionCard v-if="!srv.isNode" class="mb-3" title="媒体平台管理">
      <div class="flex-between mb-3">
        <span class="text-xs text-gray-400">平台停用后不再展示和接收新订单，历史订单仍可继续履约。</span>
        <a-button type="primary" @click="openProviderEditor()">新增平台</a-button>
      </div>
      <a-table
        :columns="providerColumns"
        :data-source="providers"
        :loading="providersLoading"
        row-key="id"
        :pagination="false"
        :scroll="{ x: 1050 }"
      >
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'provider'">
            <a-space>
              <a-avatar :src="safeUrl(record.logo_url) || undefined">{{ record.name.slice(0, 1) }}</a-avatar>
              <div>
                <strong>{{ record.name }}</strong>
                <div class="text-xs text-gray-400">排序 {{ record.sort_order }} · {{ protocolLabel(record.protocol) }}</div>
              </div>
            </a-space>
          </template>
          <template v-else-if="column.key === 'environment'">
            <a-tag :color="record.is_test ? 'orange' : 'blue'">{{ record.is_test ? '测试' : '正式' }}</a-tag>
          </template>
          <template v-else-if="column.key === 'credentials'">
            <a-badge :status="isCredentialsComplete(record) ? 'success' : 'error'" :text="isCredentialsComplete(record) ? '完整' : '未完整配置'" />
          </template>
          <template v-else-if="column.key === 'wallet'">
            <span v-if="providerWallets[record.id]">¥{{ Number(providerWallets[record.id].remaining).toFixed(2) }}</span>
            <span v-else class="text-gray-400">—</span>
            <a-button type="link" size="small" :loading="providerWalletLoading[record.id]" @click="loadProviderWallet(record.id)">查询</a-button>
          </template>
          <template v-else-if="column.key === 'sync'">
            <a-tag :color="syncColor(providerProgress[record.id])">{{ syncLabel(providerProgress[record.id]) }}</a-tag>
            <div v-if="providerProgress[record.id]" class="text-xs text-gray-400">
              {{ providerProgress[record.id]?.affected }} 条 · {{ providerProgress[record.id]?.pages_done }}/{{ providerProgress[record.id]?.total_pages }} 页
            </div>
          </template>
          <template v-else-if="column.key === 'enabled'">
            <a-switch :checked="record.enabled" :loading="providerToggling[record.id]" @change="(v: boolean) => toggleProvider(record, v)" />
          </template>
          <template v-else-if="column.key === 'actions'">
            <a-space :size="4">
              <a-button type="link" size="small" @click="openProviderEditor(record)">编辑</a-button>
              <a-button type="link" size="small" :loading="providerSyncing[record.id]" @click="syncProvider(record.id)">同步</a-button>
            </a-space>
          </template>
        </template>
      </a-table>
    </SectionCard>

    <a-modal
      v-model:open="providerEditorOpen"
      :title="editingProviderId ? '编辑媒体平台' : '新增媒体平台'"
      width="720px"
      :confirm-loading="providerSaving"
      ok-text="保存"
      @ok="saveProvider"
    >
      <a-form layout="vertical">
        <a-row :gutter="16">
          <a-col :span="16"><a-form-item label="平台名称" required><a-input v-model:value="providerForm.name" maxlength="80" /></a-form-item></a-col>
          <a-col :span="8"><a-form-item label="排序"><a-input-number v-model:value="providerForm.sort_order" :min="0" style="width:100%" /></a-form-item></a-col>
        </a-row>
        <a-form-item label="平台 Logo">
          <a-space>
            <a-avatar :src="safeUrl(providerForm.logo_url) || undefined">{{ providerForm.name.slice(0, 1) }}</a-avatar>
            <a-upload :show-upload-list="false" accept="image/png,image/jpeg" :before-upload="beforeProviderLogoUpload">
              <a-button :loading="providerLogoUploading">上传 Logo</a-button>
            </a-upload>
            <a-input v-model:value="providerForm.logo_url" placeholder="也可填写安全图片 URL" style="width:360px" />
          </a-space>
        </a-form-item>
        <a-form-item label="对接协议" required>
          <a-select v-model:value="providerForm.protocol" @change="onProviderProtocolChange">
            <a-select-option v-for="opt in PROVIDER_PROTOCOL_OPTIONS" :key="opt.value" :value="opt.value">
              {{ opt.label }}
            </a-select-option>
          </a-select>
        </a-form-item>
        <a-form-item v-if="providerForm.protocol === 'legacy'" label="对接环境">
          <a-radio-group v-model:value="providerEnv" button-style="solid" @change="onProviderEnvChange">
            <a-radio-button value="prod">正式</a-radio-button><a-radio-button value="test">测试</a-radio-button>
          </a-radio-group>
        </a-form-item>
        <a-form-item label="接口地址(base_url)">
          <a-input
            v-model:value="providerForm.base_url"
            :readonly="providerForm.protocol === 'legacy' && providerEnv === 'test'"
            :placeholder="providerBaseUrlPlaceholder"
          />
        </a-form-item>
        <template v-if="providerForm.protocol === 'chaojimeijie_v2'">
          <a-form-item label="AppID">
            <a-input-password
              v-model:value="providerForm.app_key"
              :placeholder="editingProvider?.app_key_set ? '已设置，留空不修改' : '填写代理商 AppID，可留空后续配置'"
            />
          </a-form-item>
          <a-form-item label="AppSecret">
            <a-input-password
              v-model:value="providerForm.app_secret"
              :placeholder="editingProvider?.app_secret_set ? '已设置，留空不修改' : '填写代理商 Secret，可留空后续配置'"
            />
            <div class="text-xs text-gray-400 mt-1">超级媒介新版使用 AppID + Secret 签名鉴权，两项凭证与接口地址完整后才允许启用。</div>
          </a-form-item>
        </template>
        <a-form-item v-else :label="providerForm.protocol === 'kuaiyibo' ? 'API 凭证（Token）' : 'API 凭证（app_key）'">
          <a-input-password
            v-model:value="providerForm.app_key"
            :placeholder="editingProvider?.app_key_set ? '已设置，留空不修改' : '未设置，可留空后续配置'"
          />
          <div class="text-xs text-gray-400 mt-1">
            {{ providerForm.protocol === 'kuaiyibo' ? '快易播请填写 Token。凭证与接口地址完整后才允许启用。' : '请填写平台提供的 app_key。凭证与接口地址完整后才允许启用。' }}
          </div>
        </a-form-item>
        <a-form-item label="同步排除关键词">
          <a-input v-model:value="providerForm.exclude_keywords" placeholder="多个用英文逗号分隔" allow-clear />
        </a-form-item>
        <a-divider orientation="left" plain>共享账号回调转发</a-divider>
        <a-form-item label="启用同步转发">
          <a-switch v-model:checked="providerForm.callback_relay_enabled" />
          <span class="text-xs text-gray-400 ml-2">仅转发 MT/O 订单回调；资源变更由两套系统共同处理。</span>
        </a-form-item>
        <a-form-item label="转发基址" :required="providerForm.callback_relay_enabled">
          <a-input
            v-model:value="providerForm.callback_relay_base_url"
            placeholder="https://mt.shanxiqilaike.com"
          />
          <div class="text-xs text-gray-400 mt-1">仅允许 HTTPS 公网域名和可选端口，请勿填写路径、参数或账号密码。</div>
        </a-form-item>
      </a-form>
      <template v-if="editingProvider && Object.keys(visibleNotifyEndpoints).length > 0">
        <a-divider orientation="left" plain>事件回调 URL</a-divider>
        <div v-for="(url, key) in visibleNotifyEndpoints" :key="key" class="notify-row">
          <span class="notify-row__label">{{ NOTIFY_LABELS[key] || key }}</span>
          <a-input-group compact class="notify-row__group"><a-input :value="url" readonly /><a-button @click="onCopy(url)">复制</a-button></a-input-group>
        </div>
      </template>
    </a-modal>

    <!-- 独立节点:供应商对接由中心统一管理,本节点只做投放审核 -->
    <a-alert
      v-if="srv.isNode"
      class="mb-3"
      type="info"
      show-icon
      message="媒体资源与供应商对接由中心统一管理,本节点只做投放审核。"
    />

    <SectionCard>
      <a-tabs v-model:active-key="tab" @change="onTabChange">
        <a-tab-pane key="pending" tab="待审核" />
        <a-tab-pane key="approved" tab="已通过" />
        <a-tab-pane key="rejected" tab="已拒绝" />
      </a-tabs>

      <!-- 用 block 级 div 包裹工具条:a-space 是 inline-flex,直接给它 margin-bottom 不会把下方表格推开。 -->
      <FilterToolbar>
        <a-space wrap>
          <span class="text-xs text-gray-400">审核范围</span>
          <ReviewScopeSelect v-model="owner" @change="onScopeChange" />
          <a-select v-if="!srv.isNode" v-model:value="filter.provider_id" allow-clear placeholder="媒体平台" style="width: 150px">
            <a-select-option v-for="p in providers" :key="p.id" :value="p.id">{{ p.name }}</a-select-option>
          </a-select>
          <a-input
            v-model:value="filter.keyword"
            placeholder="企业名称"
            allow-clear
            style="width: 160px"
            @press-enter="reload"
          />
          <a-input-number v-model:value="filter.tenant_id" placeholder="企业 ID" style="width: 120px" />
          <a-select v-model:value="filter.model_id" allow-clear placeholder="媒体类型" style="width: 140px">
            <a-select-option v-for="m in MODEL_OPTIONS" :key="m.id" :value="m.id">{{ m.label }}</a-select-option>
          </a-select>
          <a-button type="primary" @click="reload">查询</a-button>
        </a-space>
      </FilterToolbar>

      <!-- 批量操作条:仅在「待审核」tab 且有勾选时出现 -->
      <div v-if="tab === 'pending' && selectedRowKeys.length > 0" class="batch-bar mb-3">
        <span class="mr-3">已选 <strong>{{ selectedRowKeys.length }}</strong> 项</span>
        <a-space>
          <a-button type="primary" :loading="batching" @click="confirmBatchApprove">批量通过</a-button>
          <a-button danger :loading="batching" @click="openBatchReject">批量驳回</a-button>
          <a-button type="text" :disabled="batching" @click="clearSelection">清空选择</a-button>
        </a-space>
      </div>

      <a-table
        :columns="columns"
        :data-source="rows"
        :loading="loading"
        row-key="id"
        :row-selection="rowSelection"
        :scroll="{ x: 1100 }"
        :pagination="{
          current: page,
          pageSize,
          total,
          showSizeChanger: true,
          onChange: (p: number, ps: number) => { page = p; pageSize = ps; clearSelection(); reload() },
        }"
      >
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'tenant'">
            <span class="tenant-name">{{ tenantName(record.tenant_id) }}</span>
            <span class="text-xs text-gray-400"> (#{{ record.tenant_id }})</span>
          </template>
          <template v-else-if="column.key === 'article'">
            <a v-if="record.article_id" @click="openPreview(record)">
              {{ record.article_title || '查看正文' }}
            </a>
            <span v-else class="text-gray-400">—</span>
            <div v-if="record.article_id" class="text-xs text-gray-400">稿件 #{{ record.article_id }}</div>
          </template>
          <template v-else-if="column.key === 'media'">
            <strong>{{ record.extra?.resource_name || '—' }}</strong>
            <div class="text-xs text-gray-500">
              {{ record.extra?.provider_name || '默认平台' }} · {{ modelLabel(record.extra?.model_id) }} · 资源 ID {{ record.extra?.resource_id }}
            </div>
          </template>
          <template v-else-if="column.key === 'owner'">
            <a-tag v-if="owners[record.tenant_id]" color="blue">{{ owners[record.tenant_id].agent_name }}</a-tag>
            <span v-else class="text-gray-400">直客</span>
          </template>
          <template v-else-if="column.key === 'price'">
            <span class="text-red-500">¥{{ Number(record.extra?.price || 0).toFixed(2) }}</span>
          </template>
          <template v-else-if="column.key === 'review'">
            <a-tag :color="reviewColor(record.review_status)">
              {{ REVIEW_STATUS_LABELS[record.review_status] || record.review_status }}
            </a-tag>
            <a-tooltip v-if="record.review_note" :title="record.review_note">
              <i class="i-mdi-information-outline ml-1 text-gray-400" />
            </a-tooltip>
          </template>
          <template v-else-if="column.key === 'status'">
            <a-tag :color="statusColor(record.status)">
              {{ ORDER_STATUS_LABELS[record.status] || record.status }}
            </a-tag>
            <div v-if="record.extra?.external_status" class="text-xs text-gray-500">
              {{ EXTERNAL_STATUS_LABELS[record.extra.external_status] || '' }}
            </div>
          </template>
          <template v-else-if="column.key === 'actions'">
            <a-button v-if="record.review_status === 'pending'" type="link" @click="openReview(record)">审核</a-button>
          </template>
        </template>
      </a-table>
    </SectionCard>

    <a-modal v-model:open="reviewOpen" title="审核投放订单" width="640px" :footer="null">
      <template v-if="reviewTarget">
        <a-descriptions :column="2" size="small" bordered class="mb-3">
          <a-descriptions-item label="订单 ID">{{ reviewTarget.id }}</a-descriptions-item>
          <a-descriptions-item label="企业">{{ tenantName(reviewTarget.tenant_id) }} (#{{ reviewTarget.tenant_id }})</a-descriptions-item>
          <a-descriptions-item :span="2" label="稿件标题">
            {{ reviewTarget.article_title || ('文章 #' + reviewTarget.article_id) }}
          </a-descriptions-item>
          <a-descriptions-item label="目标媒体">{{ reviewTarget.extra?.resource_name }}</a-descriptions-item>
          <a-descriptions-item label="媒体平台">{{ reviewTarget.extra?.provider_name || '默认平台' }}</a-descriptions-item>
          <a-descriptions-item label="媒体类型">{{ modelLabel(reviewTarget.extra?.model_id) }}</a-descriptions-item>
          <a-descriptions-item label="单价">
            <span class="text-red-500">¥{{ Number(reviewTarget.extra?.price || 0).toFixed(2) }}</span>
          </a-descriptions-item>
          <a-descriptions-item label="客户备注">{{ reviewTarget.extra?.owner || '-' }}</a-descriptions-item>
          <a-descriptions-item :span="2" label="附加备注">{{ reviewTarget.extra?.remark || '-' }}</a-descriptions-item>
        </a-descriptions>

        <!-- 审核核心:看正文。一键拉取将外发的正文(只读),避免盲审。 -->
        <div class="mb-3">
          <a-button :loading="previewLoading" @click="openPreview(reviewTarget)">
            <template #icon><i class="i-mdi-file-eye-outline" /></template>
            预览将外发正文
          </a-button>
        </div>
        <a-form layout="vertical">
          <a-form-item label="审核备注(拒绝时必填)">
            <a-textarea v-model:value="reviewNote" :rows="3" maxlength="500" />
          </a-form-item>
        </a-form>
        <div class="text-right">
          <a-space>
            <a-button danger :loading="reviewing" @click="doReview('rejected')">拒绝</a-button>
            <a-button type="primary" :loading="reviewing" @click="doReview('approved')">通过并下单</a-button>
          </a-space>
        </div>
      </template>
    </a-modal>

    <!-- 批量驳回弹窗:驳回理由必填(媒体广场后端要求 note 非空) -->
    <a-modal
      v-model:open="batchRejectOpen"
      :title="`批量驳回(${selectedRowKeys.length} 项)`"
      :confirm-loading="batching"
      ok-text="确认驳回"
      :ok-button-props="{ danger: true }"
      @ok="confirmBatchReject"
    >
      <a-form layout="vertical">
        <a-form-item label="驳回理由(必填,展示给企业)">
          <a-textarea v-model:value="batchNote" :rows="3" maxlength="500" placeholder="请填写统一的驳回理由" />
        </a-form-item>
      </a-form>
    </a-modal>

    <!-- 正文预览抽屉:只读展示将外发的稿件正文,供审核员判断内容是否合规。 -->
    <a-drawer
      v-model:open="previewOpen"
      :title="preview?.title || '稿件预览'"
      width="720"
      placement="right"
    >
      <a-spin :spinning="previewLoading">
        <div v-if="preview" class="preview-meta">
          字数约 <strong>{{ preview.word_count }}</strong> 字 · 稿件 #{{ preview.article_id }}
        </div>
        <!--
          正文用 sandbox iframe 隔离渲染:即便企业手工在文章里塞了 <script>/onerror 等,
          也无法在超管已登录的会话里执行(sandbox="" = 不允许脚本/表单/同源),杜绝存量 XSS。
        -->
        <iframe v-if="preview" class="preview-frame" sandbox="" :srcdoc="previewSrcdoc"></iframe>
        <a-empty v-else-if="!previewLoading" description="暂无内容" />
      </a-spin>
    </a-drawer>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import { message, Modal } from 'ant-design-vue'
import PageHeader from '@/components/PageHeader.vue'
import SectionCard from '@/components/SectionCard.vue'
import FilterToolbar from '@/components/FilterToolbar.vue'
import ReviewScopeSelect from '@/components/ReviewScopeSelect.vue'
import { settingsApi } from '@/api/settings'
import { useServerStore } from '@/stores/server'
import { useReviewStore } from '@/stores/review'
import {
  mediaSquareAdminApi,
  safeUrl,
  MODEL_OPTIONS,
  modelLabel,
  ORDER_STATUS_LABELS,
  REVIEW_STATUS_LABELS,
  EXTERNAL_STATUS_LABELS,
  NOTIFY_LABELS,
  PROVIDER_PROTOCOL_OPTIONS,
  TEST_BASE_URL,
  type MediaSquareOrder,
  type MediaSquareCredentials,
  type MediaSquareProtocol,
  type OwnerInfo,
  type SyncProgress,
  type WalletBalance,
} from '@/api/mediaSquare'

// 独立节点(node)模式:隐藏供应商对接设置,只保留投放审核与资源价目(只读)
const srv = useServerStore()

// 审核待办 store:批量/单条审核成功后刷新侧栏角标
const reviewStore = useReviewStore()

const providers = ref<MediaSquareCredentials[]>([])
const providersLoading = ref(false)
const providerWallets = reactive<Record<number, WalletBalance>>({})
const providerWalletLoading = reactive<Record<number, boolean>>({})
const providerProgress = reactive<Record<number, SyncProgress | null>>({})
const providerSyncing = reactive<Record<number, boolean>>({})
const providerToggling = reactive<Record<number, boolean>>({})
const providerEditorOpen = ref(false)
const providerSaving = ref(false)
const providerLogoUploading = ref(false)
const editingProviderId = ref(0)
const providerEnv = ref<'prod' | 'test'>('prod')
const providerForm = reactive<{
  name: string
  logo_url: string
  sort_order: number
  protocol: MediaSquareProtocol
  app_key: string
  app_secret: string
  base_url: string
  exclude_keywords: string
  callback_relay_enabled: boolean
  callback_relay_base_url: string
}>({
  name: '', logo_url: '', sort_order: 0, protocol: 'legacy', app_key: '', app_secret: '', base_url: '', exclude_keywords: '',
  callback_relay_enabled: false, callback_relay_base_url: '',
})
const editingProvider = computed(() => providers.value.find((p) => p.id === editingProviderId.value))
const providerBaseUrlPlaceholder = computed(() => {
  if (providerForm.protocol === 'chaojimeijie_v2') return 'https://vip.chaojimeijie.com/api'
  if (providerForm.protocol === 'kuaiyibo') return 'https://api.kuaiyibo.cn'
  return 'https://api.example.com'
})
const visibleNotifyEndpoints = computed<Record<string, string>>(() => {
  const all = editingProvider.value?.notify_endpoints || {}
  const proto = providerForm.protocol
  if (proto === 'chaojimeijie_v2') {
    return all.event ? { event: all.event } : {}
  }
  if (proto === 'kuaiyibo') {
    return all.order ? { order: all.order } : {}
  }
  const out: Record<string, string> = {}
  for (const [k, v] of Object.entries(all)) {
    if (k !== 'event' && k !== 'order') out[k] = v
  }
  return out
})

function isCredentialsComplete(p: MediaSquareCredentials): boolean {
  if (!p.base_url || !p.app_key_set) return false
  if (p.protocol === 'chaojimeijie_v2') return !!p.app_secret_set
  return true
}

function protocolLabel(protocol?: string): string {
  switch (protocol) {
    case 'chaojimeijie_v2': return '超级媒介新版'
    case 'kuaiyibo': return '快易播 3.0'
    default: return '默认采购协议'
  }
}
const providerColumns = [
  { title: '平台', key: 'provider', width: 190 },
  { title: '环境', key: 'environment', width: 90 },
  { title: '凭证', key: 'credentials', width: 130 },
  { title: '余额', key: 'wallet', width: 150 },
  { title: '同步状态', key: 'sync', width: 190 },
  { title: '启用', key: 'enabled', width: 90 },
  { title: '操作', key: 'actions', width: 150 },
]
let providerPollTimer: ReturnType<typeof setInterval> | null = null

async function loadProviders() {
  providersLoading.value = true
  try {
    const { data } = await mediaSquareAdminApi.listProviders()
    providers.value = data.items || []
    await Promise.all(providers.value.flatMap((p) => [refreshProviderProgress(p.id), loadProviderWallet(p.id, true)]))
  } finally {
    providersLoading.value = false
  }
}

async function refreshProviderProgress(id: number) {
  try {
    const { data } = await mediaSquareAdminApi.providerSyncStatus(id)
    providerProgress[id] = data.progress || null
    providerSyncing[id] = !!data.progress && !data.progress.finished
  } catch {
    providerProgress[id] = null
  }
}

function syncLabel(p?: SyncProgress | null) {
  if (!p) return '未同步'
  if (!p.finished) return `同步中：${p.stage || '准备中'}`
  if (p.result === 'success') return '同步完成'
  if (p.result === 'partial') return '部分完成'
  return '同步失败'
}

function syncColor(p?: SyncProgress | null) {
  if (!p) return 'default'
  if (!p.finished) return 'processing'
  if (p.result === 'success') return 'success'
  if (p.result === 'partial') return 'warning'
  return 'error'
}

async function loadProviderWallet(id: number, silent = false) {
  providerWalletLoading[id] = true
  try {
    const { data } = await mediaSquareAdminApi.providerWallet(id)
    providerWallets[id] = data
  } catch (e: unknown) {
    if (!silent) message.error((e as { response?: { data?: { error?: string } } })?.response?.data?.error || '余额查询失败')
  } finally {
    providerWalletLoading[id] = false
  }
}

function openProviderEditor(p?: MediaSquareCredentials) {
  editingProviderId.value = p?.id || 0
  providerForm.name = p?.name || ''
  providerForm.logo_url = p?.logo_url || ''
  providerForm.sort_order = p?.sort_order || 0
  providerForm.protocol = p?.protocol || 'legacy'
  providerForm.app_key = ''
  providerForm.app_secret = ''
  providerForm.base_url = p?.base_url || ''
  providerForm.exclude_keywords = p?.exclude_keywords || ''
  providerForm.callback_relay_enabled = !!p?.callback_relay_enabled
  providerForm.callback_relay_base_url = p?.callback_relay_base_url || ''
  providerEnv.value = p?.is_test ? 'test' : 'prod'
  providerEditorOpen.value = true
}

function onProviderProtocolChange() {
  if (providerForm.protocol !== 'legacy') {
    providerEnv.value = 'prod'
    if (providerForm.base_url === TEST_BASE_URL) providerForm.base_url = ''
  }
  if (providerForm.protocol === 'chaojimeijie_v2' && !providerForm.base_url.trim()) {
    providerForm.base_url = 'https://vip.chaojimeijie.com/api'
  }
}

function onProviderEnvChange() {
  if (providerEnv.value === 'test') providerForm.base_url = TEST_BASE_URL
  else if (providerForm.base_url === TEST_BASE_URL) providerForm.base_url = ''
}

async function beforeProviderLogoUpload(file: File) {
  if (!['image/png', 'image/jpeg'].includes(file.type)) {
    message.error('仅支持 PNG / JPEG 图片')
    return false
  }
  if (file.size > 2 * 1024 * 1024) {
    message.error('Logo 不能超过 2MB')
    return false
  }
  providerLogoUploading.value = true
  try {
    const form = new FormData()
    form.append('file', file)
    const { data } = await settingsApi.uploadLogo(form)
    providerForm.logo_url = data.url
    message.success('Logo 已上传，保存平台后生效')
  } catch (e: unknown) {
    message.error((e as { response?: { data?: { error?: string } } })?.response?.data?.error || '上传失败')
  } finally {
    providerLogoUploading.value = false
  }
  return false
}

async function saveProvider() {
  if (!providerForm.name.trim()) {
    message.warning('请填写平台名称')
    return
  }
  if (providerForm.callback_relay_enabled && !providerForm.callback_relay_base_url.trim()) {
    message.warning('启用回调转发前请填写转发基址')
    return
  }
  providerSaving.value = true
  try {
    const body = {
      ...providerForm,
      app_key: providerForm.app_key || undefined,
      app_secret: providerForm.app_secret || undefined,
    }
    if (editingProviderId.value) await mediaSquareAdminApi.updateProvider(editingProviderId.value, body)
    else await mediaSquareAdminApi.createProvider({
      ...providerForm,
      app_key: providerForm.app_key,
      app_secret: providerForm.app_secret || undefined,
    })
    providerEditorOpen.value = false
    message.success(editingProviderId.value ? '平台已更新' : '平台已创建，默认处于停用状态')
    await loadProviders()
  } catch (e: unknown) {
    message.error((e as { response?: { data?: { error?: string } } })?.response?.data?.error || '保存失败')
  } finally {
    providerSaving.value = false
  }
}

async function toggleProvider(p: MediaSquareCredentials, enabled: boolean) {
  providerToggling[p.id] = true
  try {
    const { data } = await mediaSquareAdminApi.setProviderEnabled(p.id, enabled)
    Object.assign(p, data)
    message.success(enabled ? '平台已启用' : '平台已停用；历史订单不受影响')
  } catch (e: unknown) {
    message.error((e as { response?: { data?: { error?: string } } })?.response?.data?.error || '操作失败')
  } finally {
    providerToggling[p.id] = false
  }
}

async function syncProvider(id: number) {
  providerSyncing[id] = true
  try {
    await mediaSquareAdminApi.syncProvider(id)
    await refreshProviderProgress(id)
  } catch (e: unknown) {
    providerSyncing[id] = false
    message.error((e as { response?: { data?: { error?: string } } })?.response?.data?.error || '同步启动失败')
  }
}

async function onCopy(url: string) {
  if (!url) return
  try {
    await navigator.clipboard.writeText(url)
    message.success('已复制')
  } catch {
    message.error('复制失败,请手动选中地址复制')
  }
}

onBeforeUnmount(() => {
  if (providerPollTimer) clearInterval(providerPollTimer)
})

const tab = ref<'pending' | 'approved' | 'rejected'>('pending')
// 审核范围:默认看超管直属客户,可切到具体代理代为审核
const owner = ref<string>('direct')
const filter = reactive<{ provider_id?: number; tenant_id?: number; model_id?: number; keyword?: string }>({})
const rows = ref<MediaSquareOrder[]>([])
// 企业 tenant_id → 归属代理信息;命中显示代理名,未命中视为超管直客
const owners = ref<Record<number, OwnerInfo>>({})
// 企业 tenant_id → 企业名称(需求4:审核页显示「名称(id)」而非仅 id)
const tenantNames = ref<Record<number, string>>({})
function tenantName(id: number): string {
  return tenantNames.value[id] || `企业 ${id}`
}
const total = ref(0)
const page = ref(1)
const pageSize = ref(30)
const loading = ref(false)

// 列定义:给「目标媒体」设固定宽度,避免它作为唯一无宽度列独吞富余空间、在宽屏上撑出中间一大段空白。
// 节点为单一代理,旗下订单全归本节点,「归属代理」列恒为"直客"无意义 → 仅中心形态展示。
const columns = computed(() => [
  { title: 'ID', dataIndex: 'id', key: 'id', width: 70 },
  { title: '企业', key: 'tenant', width: 200, ellipsis: true },
  ...(srv.isNode ? [] : [{ title: '归属代理', key: 'owner', width: 140 }]),
  { title: '稿件', key: 'article', width: 220, ellipsis: true },
  { title: '目标媒体', key: 'media', width: 260, ellipsis: true },
  { title: '单价', key: 'price', width: 100 },
  { title: '审核', key: 'review', width: 130 },
  { title: '执行', key: 'status', width: 130 },
  { title: '操作', key: 'actions', width: 100 },
])

function reviewColor(s: string) {
  switch (s) {
    case 'approved': return 'green'
    case 'rejected': return 'red'
    case 'pending': return 'orange'
  }
  return 'default'
}
function statusColor(s: string) {
  switch (s) {
    case 'success': return 'green'
    case 'running': return 'blue'
    case 'failed': return 'red'
    case 'pending': return 'orange'
  }
  return 'default'
}

function onTabChange() {
  page.value = 1
  clearSelection() // 切换状态 tab 时清空已勾选项
  reload()
}

async function reload() {
  loading.value = true
  try {
    const { data } = await mediaSquareAdminApi.listOrders({
      provider_id: filter.provider_id,
      review_status: tab.value,
      tenant_id: filter.tenant_id,
      model_id: filter.model_id,
      keyword: filter.keyword?.trim() || undefined,
      owner: owner.value,
      page: page.value,
      page_size: pageSize.value,
    })
    rows.value = (data.items || []).map(normalizeExtra)
    owners.value = data.owners || {}
    tenantNames.value = data.tenant_names || {}
    total.value = data.total
  } finally {
    loading.value = false
  }
}

// 切换审核范围:回到第一页 + 清空已勾选再重载
function onScopeChange() {
  page.value = 1
  clearSelection()
  reload()
}

function normalizeExtra(it: MediaSquareOrder): MediaSquareOrder {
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

const reviewOpen = ref(false)
const reviewTarget = ref<MediaSquareOrder | null>(null)
const reviewNote = ref('')
const reviewing = ref(false)

// 正文预览(需求4):审核员一键查看将外发的稿件正文。
const previewOpen = ref(false)
const previewLoading = ref(false)
const preview = ref<{ article_id: number; title: string; content_html: string; word_count: number } | null>(null)

// 把正文 HTML 包进一个最小文档(基础排版样式),交给 sandbox iframe 渲染。
const previewSrcdoc = computed(() => {
  const body = preview.value?.content_html || ''
  return `<!DOCTYPE html><html><head><meta charset="utf-8"><base target="_blank">
<style>
  body{font:14px/1.8 -apple-system,"Segoe UI",Roboto,"PingFang SC","Microsoft YaHei",sans-serif;color:#1a1a1a;margin:0;padding:16px;word-break:break-word;}
  img{max-width:100%;height:auto;}
  h1,h2,h3{margin:14px 0 8px;font-weight:700;line-height:1.4;}
  p{margin:8px 0;}
  a{color:#1e40af;}
</style></head><body>${body}</body></html>`
})

async function openPreview(r: MediaSquareOrder | null) {
  if (!r || !r.article_id) {
    message.warning('该订单无可预览的稿件')
    return
  }
  previewOpen.value = true
  previewLoading.value = true
  preview.value = null
  try {
    const { data } = await mediaSquareAdminApi.getArticlePreview(r.article_id)
    preview.value = data
  } catch (e: unknown) {
    message.error((e as { response?: { data?: { error?: string } } })?.response?.data?.error || '加载正文失败')
    previewOpen.value = false
  } finally {
    previewLoading.value = false
  }
}

function openReview(r: MediaSquareOrder) {
  reviewTarget.value = r
  reviewNote.value = ''
  reviewOpen.value = true
}

async function doReview(decision: 'approved' | 'rejected') {
  if (!reviewTarget.value) return
  if (decision === 'rejected' && !reviewNote.value.trim()) {
    message.warning('拒绝时请填写备注')
    return
  }
  reviewing.value = true
  try {
    await mediaSquareAdminApi.review(reviewTarget.value.id, decision, reviewNote.value)
    message.success(decision === 'approved' ? '已通过并下单' : '已拒绝')
    reviewOpen.value = false
    reload()
    reviewStore.refresh() // 单条审核后刷新侧栏待办角标
  } catch (e: unknown) {
    message.error((e as { response?: { data?: { error?: string } } })?.response?.data?.error || '操作失败')
  } finally {
    reviewing.value = false
  }
}

// ===== 批量审核 =====
const selectedRowKeys = ref<number[]>([])
const batching = ref(false)
const batchRejectOpen = ref(false)
const batchNote = ref('')

// 仅「待审核(pending)」状态的行允许勾选;其余行 disabled
const rowSelection = computed(() => ({
  selectedRowKeys: selectedRowKeys.value,
  onChange: (keys: (string | number)[]) => {
    selectedRowKeys.value = keys.map((k) => Number(k))
  },
  getCheckboxProps: (record: MediaSquareOrder) => ({
    disabled: record.review_status !== 'pending',
  }),
}))

function clearSelection() {
  selectedRowKeys.value = []
}

// 批量结果统一收尾:提示成功/失败,刷新列表与角标。
// 全部成功时清空选择;有失败时保留选择,方便用户重试失败项。
function afterBatch(succeeded: number, failed: { id: number; error: string }[]) {
  if (succeeded > 0) message.success(`已处理 ${succeeded} 条`)
  if (failed.length > 0) {
    message.warning(`${failed.length} 条失败:${failed[0].error}…`)
  } else {
    clearSelection()
  }
  reload()
  reviewStore.refresh()
}

// 批量通过:媒体广场「通过」会触发真实发稿,二次确认强提示
function confirmBatchApprove() {
  if (selectedRowKeys.value.length === 0) return
  Modal.confirm({
    title: `确认批量通过 ${selectedRowKeys.value.length} 条?`,
    content: '通过后将真实投放(向上游下单扣费),确认?',
    okText: '确认通过并投放',
    okType: 'primary',
    cancelText: '取消',
    async onOk() {
      batching.value = true
      try {
        const { data } = await mediaSquareAdminApi.batchReview(
          selectedRowKeys.value,
          'approved',
          '',
        )
        afterBatch(data.succeeded, data.failed)
      } catch (e: unknown) {
        message.error((e as { response?: { data?: { error?: string } } })?.response?.data?.error || '批量通过失败')
      } finally {
        batching.value = false
      }
    },
  })
}

function openBatchReject() {
  if (selectedRowKeys.value.length === 0) return
  batchNote.value = ''
  batchRejectOpen.value = true
}

// 批量驳回:理由必填(后端要求 note 非空)
async function confirmBatchReject() {
  if (!batchNote.value.trim()) {
    message.warning('请填写驳回理由')
    return
  }
  batching.value = true
  try {
    const { data } = await mediaSquareAdminApi.batchReview(
      selectedRowKeys.value,
      'rejected',
      batchNote.value.trim(),
    )
    batchRejectOpen.value = false
    afterBatch(data.succeeded, data.failed)
  } catch (e: unknown) {
    message.error((e as { response?: { data?: { error?: string } } })?.response?.data?.error || '批量驳回失败')
  } finally {
    batching.value = false
  }
}

onMounted(async () => {
  // 独立节点(node):供应商对接(凭据/上游余额/同步)由中心统一管理,这些端点中心专属、节点 404。
  // UI 已用 v-if="!srv.isNode" 隐藏对接设置卡,这里同步跳过其数据拉取,只保留本地投放审核列表。
  if (!srv.isNode) {
    await loadProviders()
    providerPollTimer = setInterval(() => {
      for (const p of providers.value) refreshProviderProgress(p.id)
    }, 2000)
  }
  await reload()
})
</script>

<style scoped>
/* 筛选工具条:与下方 a-table 之间留出清晰留白。
   表头(.ant-table-thead)为 sticky/top:0,留白不足时滚动会贴住/压住工具条;
   原 mb-3(12px)偏小,这里用 space-4(16px)兜底(批量条出现时仍由其自身 mb-3 衔接)。 */
.filter-toolbar {
  /* block 级容器:margin 可靠生效(a-space inline-flex 的 margin 推不开下方表格)。
     与 UsersView 的 .list-toolbar 同款,给筛选条与 sticky 表头之间留出清晰间距。 */
  margin-top: var(--g-space-3);
  margin-bottom: var(--g-space-5);
}
/* 批量操作条 */
.batch-bar {
  display: flex;
  align-items: center;
  padding: 8px 12px;
  background: var(--g-bg-subtle);
  border: 1px solid var(--g-border-light);
  border-radius: 6px;
}
.wallet-text { color: var(--g-text-2); }
.wallet-error { color: var(--g-danger); font-size: 12px; }
.notify-row {
  display: flex;
  align-items: center;
  gap: 12px;
  margin-top: 8px;
}
.notify-row__label {
  color: var(--g-text-2);
  white-space: nowrap;
  width: 96px;
  font-size: 13px;
}
.notify-row__group {
  display: flex;
  flex: 1;
  max-width: 680px;
}
.notify-row__input { flex: 1; }
.sync-progress {
  margin-top: 12px;
  padding: 12px 14px;
  background: var(--g-bg-subtle);
  border-radius: 6px;
  border: 1px solid var(--g-border-light);
  transition: background 0.2s, border-color 0.2s;
}
.sync-progress--partial { background: var(--g-warning-bg); border-color: var(--g-warning); }
.sync-progress--failed { background: var(--g-danger-bg); border-color: var(--g-danger); }
.sync-progress--success { background: var(--g-success-bg); border-color: var(--g-success); }
.sync-progress__head {
  display: flex;
  justify-content: space-between;
  align-items: center;
  margin-bottom: 6px;
  font-size: 13px;
}
.sync-progress__stage { font-weight: 600; color: var(--g-text-1); }
.sync-progress__stat { color: var(--g-text-2); }
.sync-progress__detail { margin-top: 4px; font-size: 12px; color: var(--g-text-3); }
.sync-progress__error { margin-top: 6px; font-size: 12px; color: var(--g-danger); word-break: break-all; }
.sync-progress__actions { margin-top: 10px; display: flex; justify-content: flex-end; }
.tenant-name { font-weight: 600; color: var(--g-text-1); }
.preview-meta { margin-bottom: 12px; font-size: 12px; color: var(--g-text-3); }
.preview-frame {
  width: 100%;
  height: calc(100vh - 160px);
  border: 1px solid var(--g-border-light);
  border-radius: 6px;
  background: var(--g-surface-card);
}
</style>
