<template>
  <a-modal
    :open="open"
    title="投放详情"
    width="780px"
    :footer="null"
    :body-style="{ padding: '20px 24px' }"
    @update:open="(v: boolean) => $emit('update:open', v)"
  >
    <template v-if="record">
      <!-- 概要 -->
      <div class="order-summary">
        <div class="order-summary__main">
          <div class="order-summary__title">{{ record.extra?.resource_name || '—' }}</div>
          <div class="order-summary__meta">
            <a-tag color="purple" :bordered="false">{{ record.extra?.provider_name || '默认平台' }}</a-tag>
            <a-tag color="blue" :bordered="false">{{ modelLabel(record.extra?.model_id) }}</a-tag>
            <a-tag :color="resolved.color" :bordered="false" class="order-summary__status">{{ resolved.label }}</a-tag>
            <a-tag :color="reviewColor" :bordered="false">{{ reviewLabel }}</a-tag>
          </div>
        </div>
        <div v-if="!readOnly && record.extra?.price !== undefined" class="order-summary__price">
          <span class="order-summary__price-num">¥{{ priceText }}</span>
          <span class="order-summary__price-label">文章费用</span>
        </div>
      </div>

      <a-descriptions
        :column="{ xs: 1, sm: 2 }"
        size="small"
        bordered
        class="order-fields"
        :label-style="{ width: '110px' }"
      >
        <a-descriptions-item label="媒体平台">{{ record.extra?.provider_name || '默认平台' }}</a-descriptions-item>
        <a-descriptions-item label="平台订单号">
          <span class="mono">{{ record.extra?.resource_order_num || record.extra?.resource_order_id || '—' }}</span>
        </a-descriptions-item>
        <a-descriptions-item label="所属客户">{{ record.extra?.owner || '—' }}</a-descriptions-item>
        <a-descriptions-item label="文章">
          <a v-if="record.article_id" @click="goArticle" :title="record.article_title || ''">
            {{ record.article_title || `文章 #${record.article_id}` }}
          </a>
          <span v-else>—</span>
        </a-descriptions-item>
        <a-descriptions-item label="提交时间">{{ fmtTime(record.created_at) }}</a-descriptions-item>
        <a-descriptions-item label="发布网址" :span="2">
          <a v-if="safeUrl(record.published_url)" :href="safeUrl(record.published_url)" target="_blank" rel="noopener">
            {{ record.published_url }}
          </a>
          <span v-else class="text-gray-400">—</span>
        </a-descriptions-item>
        <a-descriptions-item v-if="record.review_note" label="审核备注" :span="2">{{ record.review_note }}</a-descriptions-item>
        <a-descriptions-item v-if="record.extra?.reject_reason" label="退稿原因" :span="2">
          <span class="text-red-500">{{ record.extra.reject_reason }}</span>
        </a-descriptions-item>
        <a-descriptions-item v-if="record.extra?.remark" label="备注" :span="2">{{ record.extra.remark }}</a-descriptions-item>
        <a-descriptions-item v-if="record.extra?.last_synced_at" label="状态同步于" :span="2">
          <span class="text-gray-500">{{ fmtTime(record.extra.last_synced_at) }}</span>
        </a-descriptions-item>
      </a-descriptions>

      <!-- 改稿会话 -->
      <div v-if="(!readOnly && showRewrite) || rewriteMsgs.length" class="rewrite-block">
        <div class="section-title">
          <i class="i-mdi-message-text-outline mr-1" />改稿沟通
        </div>
        <div class="rewrite-thread">
          <div v-if="!rewriteMsgs.length" class="rewrite-empty">暂无改稿留言,可在下方发起。</div>
          <div
            v-for="m in rewriteMsgs"
            :key="m.id"
            class="rewrite-msg"
            :class="m.direction === 'out' ? 'rewrite-msg--out' : 'rewrite-msg--in'"
          >
            <div class="rewrite-msg__bubble">
              <span v-if="m.kind === 'agree'" class="rewrite-tag rewrite-tag--ok">同意改稿</span>
              <span v-else-if="m.kind === 'reject'" class="rewrite-tag rewrite-tag--no">拒绝改稿</span>
              <span v-else-if="m.kind === 'result'" class="rewrite-tag">改稿结果</span>
              {{ m.content }}
            </div>
            <div class="rewrite-msg__time">
              {{ m.direction === 'out' ? '企业' : '媒体编辑' }} · {{ fmtTime(m.created_at) }}
            </div>
          </div>
        </div>
        <div v-if="!readOnly && showRewrite" class="rewrite-input">
          <a-textarea v-model:value="rewriteText" :rows="2" placeholder="填写改稿要求/留言…" maxlength="500" />
          <div class="rewrite-actions">
            <a-space>
              <a-button size="small" :loading="rwLoading" type="primary" @click="sendRewrite(0)">发送留言</a-button>
              <a-button size="small" :loading="rwLoading" @click="sendRewrite(1)">同意改稿</a-button>
              <a-button size="small" danger :loading="rwLoading" @click="sendRewrite(2)">拒绝改稿</a-button>
            </a-space>
          </div>
        </div>
      </div>

      <!-- 操作 -->
      <div v-if="!readOnly" class="order-actions">
        <a-button :loading="refreshing" size="small" @click="emit('refresh')">
          <template #icon><i class="i-mdi-refresh" /></template>
          刷新状态
        </a-button>
        <a-space wrap>
          <a-button v-if="!showResend" size="small" :disabled="acting" @click="emit('copy', record!)">复制</a-button>
          <a-button v-else size="small" :disabled="acting" @click="emit('resend', record!)">重发</a-button>
          <a-button v-if="showRefund" size="small" danger :disabled="acting" @click="emit('refund', record!)">退稿申请</a-button>
        </a-space>
      </div>
    </template>
  </a-modal>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { message } from 'ant-design-vue'
import { formatDateTime } from '@/utils/dateTime'
import {
  mediaSquareApi,
  modelLabel,
  safeUrl,
  type MediaOrder,
  type RewriteMessage,
  REVIEW_STATUS_LABELS,
  resolveOrderStatus,
  canRefundOrder,
  canRewriteOrder,
  canResendOrder,
} from '@/api/mediaSquare'

const props = defineProps<{
  open: boolean
  record: MediaOrder | null
  refreshing?: boolean
  acting?: boolean
  focusRewrite?: boolean
  readOnly?: boolean
}>()

const emit = defineEmits<{
  'update:open': [v: boolean]
  refresh: []
  refund: [r: MediaOrder]
  copy: [r: MediaOrder]
  resend: [r: MediaOrder]
  changed: []
}>()

const router = useRouter()

const resolved = computed(() => resolveOrderStatus(props.record))
const reviewLabel = computed(
  () => REVIEW_STATUS_LABELS[props.record?.review_status || ''] || props.record?.review_status || '',
)
const reviewColor = computed(() => {
  switch (props.record?.review_status) {
    case 'approved':
    case 'auto_approved':
      return 'green'
    case 'rejected':
      return 'red'
    case 'pending':
      return 'orange'
  }
  return 'default'
})
const priceText = computed(() => {
  const p = props.record?.extra?.price
  return typeof p === 'number' ? p.toFixed(2) : '—'
})

const showRefund = computed(() => canRefundOrder(props.record))
const showResend = computed(() => canResendOrder(props.record))
const showRewrite = computed(() => canRewriteOrder(props.record))

const rewriteMsgs = ref<RewriteMessage[]>([])
const rewriteText = ref('')
const rwLoading = ref(false)

async function loadRewrite() {
  if (!props.record) return
  try {
    const { data } = await mediaSquareApi.rewriteList(props.record.id)
    rewriteMsgs.value = data.items || []
  } catch {
    rewriteMsgs.value = []
  }
}

async function sendRewrite(type: number) {
  if (!props.record) return
  if (type === 0 && !rewriteText.value.trim()) {
    message.warning('请填写改稿留言')
    return
  }
  rwLoading.value = true
  try {
    await mediaSquareApi.rewrite(props.record.id, rewriteText.value, type)
    message.success(type === 0 ? '改稿留言已发送' : type === 1 ? '已同意改稿' : '已拒绝改稿')
    rewriteText.value = ''
    await loadRewrite()
    emit('changed')
  } catch (e: unknown) {
    message.error((e as { response?: { data?: { error?: string } } })?.response?.data?.error || '操作失败')
  } finally {
    rwLoading.value = false
  }
}

watch(
  () => props.open,
  (v) => {
    if (v && props.record) {
      rewriteText.value = ''
      loadRewrite()
    }
  },
)

const fmtTime = (value?: string) => formatDateTime(value)

function goArticle() {
  if (!props.record?.article_id) return
  emit('update:open', false)
  router.push({ name: 'article-detail', params: { id: props.record.article_id } })
}
</script>

<style scoped>
.order-summary {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  padding: 14px 18px;
  background: linear-gradient(180deg, #f5f7ff 0%, #ffffff 100%);
  border: 1px solid #e0e3ef;
  border-radius: 8px;
  margin-bottom: 16px;
}
.order-summary__main { min-width: 0; }
.order-summary__title {
  font-size: 16px;
  font-weight: 600;
  color: var(--g-text-1, #1f1f1f);
  line-height: 1.4;
  word-break: break-all;
}
.order-summary__meta {
  margin-top: 8px;
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  align-items: center;
}
.order-summary__status { font-weight: 500; }
.order-summary__price { text-align: right; white-space: nowrap; padding-left: 24px; }
.order-summary__price-num {
  display: block;
  font-size: 22px;
  font-weight: 700;
  color: #e63946;
  line-height: 1.1;
}
.order-summary__price-label { font-size: 12px; color: var(--g-text-4, #8c8c8c); }
.order-fields { margin-bottom: 16px; }
.order-fields :deep(.ant-descriptions-item-content) { word-break: break-all; }
.section-title {
  margin: 6px 0 8px;
  font-weight: 600;
  font-size: 13px;
  color: var(--g-text-2, #1f1f1f);
  display: flex;
  align-items: center;
}
.rewrite-block {
  border: 1px solid var(--g-border-light, #eef0f3);
  border-radius: 8px;
  padding: 12px 14px;
  background: #fcfcfd;
  margin-bottom: 4px;
}
.rewrite-thread {
  max-height: 240px;
  overflow-y: auto;
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 2px;
}
.rewrite-empty {
  color: var(--g-text-4, #8c8c8c);
  font-size: 12px;
  text-align: center;
  padding: 8px 0;
}
.rewrite-msg { display: flex; flex-direction: column; max-width: 78%; }
.rewrite-msg--out { align-self: flex-end; align-items: flex-end; }
.rewrite-msg--in { align-self: flex-start; align-items: flex-start; }
.rewrite-msg__bubble {
  padding: 7px 11px;
  border-radius: 10px;
  font-size: 13px;
  line-height: 1.5;
  word-break: break-word;
  background: #eef1f6;
  color: var(--g-text-1, #1f1f1f);
}
.rewrite-msg--out .rewrite-msg__bubble {
  background: var(--g-primary, #535bf2);
  color: #fff;
}
.rewrite-msg__time { font-size: 11px; color: var(--g-text-4, #8c8c8c); margin-top: 3px; }
.rewrite-tag {
  display: inline-block;
  font-size: 11px;
  padding: 0 5px;
  border-radius: 4px;
  margin-right: 4px;
  background: rgba(0, 0, 0, 0.06);
}
.rewrite-tag--ok { background: #e6f4ea; color: #137333; }
.rewrite-tag--no { background: #fce8e6; color: #c5221f; }
.rewrite-input { margin-top: 10px; }
.rewrite-actions { margin-top: 8px; display: flex; justify-content: flex-end; }
.order-actions {
  margin-top: 18px;
  display: flex;
  justify-content: space-between;
  align-items: center;
  border-top: 1px dashed var(--g-border-light, #e5e7eb);
  padding-top: 14px;
}
.mono { font-family: ui-monospace, SFMono-Regular, Menlo, monospace; font-size: 12px; }
@media (max-width: 480px) {
  .order-summary { align-items: stretch; flex-direction: column; padding: 12px; }
  .order-summary__price { padding: 12px 0 0; text-align: left; }
  .rewrite-msg { max-width: 92%; }
  .order-actions { align-items: stretch; flex-direction: column; gap: 8px; }
  .order-actions :deep(.ant-space) { flex-wrap: wrap; }
}
</style>
