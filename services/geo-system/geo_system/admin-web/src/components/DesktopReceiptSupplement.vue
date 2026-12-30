<template>
  <SectionCard
    title="补录桌面平台收稿凭证"
    subtitle="仅补齐已确认收稿、但当时没有平台稿件 ID 的记录；原人工对账审计保留不变。补录不会发布文章或批准自动提交。"
    class="receipt-section"
  >
    <a-space wrap class="lookup">
      <a-input v-model:value="recordInput" placeholder="确切发文记录 ID，例如 6111" maxlength="12" class="record-input" @press-enter="inspect" />
      <a-button :loading="loading" @click="inspect">读取记录</a-button>
    </a-space>

    <template v-if="candidate">
      <a-alert class="mt-3" type="info" show-icon message="请核对确切记录与平台列表" description="只有在同一账号的内容管理中核对到同一文章及其稿件链接后，才可补录。平台审核状态与收稿状态分开记录。" />
      <div class="record-grid">
        <span>租户 <strong>#{{ candidate.tenant_id }}</strong></span>
        <span>账号 <strong>#{{ candidate.account_id }}</strong></span>
        <span>文章 <strong>#{{ candidate.article_id }}</strong></span>
        <span>平台 <strong>{{ platformLabel(candidate.platform_code) }}</strong></span>
      </div>
      <div class="audit-grid">
        <div class="audit-card">
          <h3>原始人工对账审计 · #{{ candidate.original_review_event_id }}</h3>
          <p>已确认平台收稿，平台审核中；当时没有稿件 ID 或链接。此事件不会被补录覆盖。</p>
        </div>
        <div class="audit-card">
          <h3>后补平台凭证<span v-if="candidate.supplemented"> · 事件 #{{ candidate.supplement_event_id }}</span></h3>
          <template v-if="candidate.supplemented && candidate.receipt">
            <p>平台稿件 ID：<code>{{ candidate.receipt.platform_post_id }}</code></p>
            <p>平台审核状态：{{ reviewLabel(candidate.receipt.platform_review_status) }}</p>
            <p>核验时间：{{ formatTime(candidate.receipt.platform_observed_at) }}</p>
            <a v-if="safeReceiptURL(candidate.receipt.published_url)" :href="candidate.receipt.published_url" target="_blank" rel="noopener noreferrer">查看平台稿件</a>
          </template>
          <p v-else>尚未补录；完成后会追加新的审计事件。</p>
        </div>
      </div>

      <a-form v-if="!candidate.supplemented" layout="vertical" class="receipt-form">
        <a-form-item label="平台稿件 ID" required :validate-status="errors.postID ? 'error' : ''" :help="errors.postID">
          <a-input v-model:value="form.platform_post_id" maxlength="120" placeholder="从该稿件链接或平台详情中核对" />
        </a-form-item>
        <a-form-item label="平台稿件 HTTPS 链接" required :validate-status="errors.url ? 'error' : ''" :help="errors.url">
          <a-input v-model:value="form.published_url" maxlength="500" placeholder="https://…" />
        </a-form-item>
        <a-form-item label="平台当前审核状态" required>
          <a-select v-model:value="form.platform_review_status" :options="reviewOptions" />
        </a-form-item>
        <a-form-item label="核验位置" required>
          <a-select v-model:value="form.evidence_source" :options="sourceOptions" />
        </a-form-item>
        <a-form-item label="在平台列表核验的本地时间（近 10 分钟）" required :validate-status="errors.observedAt ? 'error' : ''" :help="errors.observedAt">
          <a-input v-model:value="form.observed_local" type="datetime-local" />
        </a-form-item>
        <a-checkbox v-model:checked="form.exactVerified">我已核对平台账号、文章标题、稿件 ID、链接和审核状态与这条记录一致</a-checkbox>
        <div v-if="errors.verified" class="field-error">{{ errors.verified }}</div>
        <div class="actions">
          <a-button type="primary" :loading="saving" :disabled="loading || !candidate.expected_token" @click="confirmSubmit">核对并补录凭证</a-button>
        </div>
      </a-form>
    </template>
  </SectionCard>
</template>

<script setup lang="ts">
import { computed, reactive, ref } from 'vue'
import { Modal, message } from 'ant-design-vue'
import SectionCard from '@/components/SectionCard.vue'
import { desktopAcceptanceApi, type DesktopReceiptSupplementState, type SubmitDesktopReceiptSupplement } from '@/api/desktopAcceptance'
import { safeReceiptURL, validateReceiptForm } from '@/utils/desktopReceiptSupplement'

const recordInput = ref('')
const loading = ref(false)
const saving = ref(false)
const candidate = ref<DesktopReceiptSupplementState | null>(null)
const form = reactive({ platform_post_id: '', published_url: '', platform_review_status: 'pending_review' as SubmitDesktopReceiptSupplement['platform_review_status'], evidence_source: 'platform_content_list' as SubmitDesktopReceiptSupplement['evidence_source'], observed_local: '', exactVerified: false })
const errors = reactive({ postID: '', url: '', observedAt: '', verified: '' })
const labels: Record<string, string> = { csdn: 'CSDN', baijiahao: '百家号', sohu: '搜狐号', toutiao: '今日头条', jianshu: '简书', zhihu: '知乎', eastmoney: '东方财富' }
const reviewOptions = computed(() => [
  { label: '审核中', value: 'pending_review' },
  ...(candidate.value?.platform_code === 'baijiahao' ? [{ label: '已发布', value: 'published' }] : []),
  { label: '审核未通过', value: 'review_rejected' },
])
const sourceOptions = [
  { label: '内容管理列表', value: 'platform_content_list' },
  { label: '审核列表', value: 'platform_review_list' },
]

function platformLabel(code: string) { return labels[code] || code }
function reviewLabel(status: string) { return reviewOptions.value.find((item) => item.value === status)?.label || status }
function formatTime(value: string) { return new Date(value).toLocaleString('zh-CN') }
function resetForm() {
  Object.assign(form, { platform_post_id: '', published_url: '', platform_review_status: 'pending_review', evidence_source: 'platform_content_list', observed_local: '', exactVerified: false })
  Object.assign(errors, { postID: '', url: '', observedAt: '', verified: '' })
}
async function inspect() {
  if (loading.value || saving.value) return
  candidate.value = null
  resetForm()
  const raw = recordInput.value.trim()
  if (!/^[1-9]\d*$/.test(raw) || !Number.isSafeInteger(Number(raw))) {
    message.warning('请输入有效的发文记录 ID')
    return
  }
  loading.value = true
  try {
    const { data } = await desktopAcceptanceApi.receiptSupplement(Number(raw))
    candidate.value = data
  } finally { loading.value = false }
}
function validate(): string | null {
  Object.assign(errors, validateReceiptForm(form))
  return Object.values(errors).find(Boolean) || null
}
function confirmSubmit() {
  if (!candidate.value || candidate.value.supplemented || !candidate.value.expected_token || validate() || saving.value) return
  const source = candidate.value
  const expectedToken = source.expected_token as string
  const payload: SubmitDesktopReceiptSupplement = {
    tenant_id: source.tenant_id,
    article_id: source.article_id,
    account_id: source.account_id,
    platform_code: source.platform_code,
    expected_token: expectedToken,
    platform_post_id: form.platform_post_id.trim(),
    published_url: form.published_url.trim(),
    platform_review_status: form.platform_review_status,
    platform_observed_at: new Date(form.observed_local).toISOString(),
    evidence_source: form.evidence_source,
    exact_account_article_verified: true,
  }
  Modal.confirm({
    title: '确认追加平台收稿凭证？',
    content: `记录 #${source.record_id} · 租户 #${source.tenant_id} · 账号 #${source.account_id} · 文章 #${source.article_id} · ${platformLabel(source.platform_code)} · 稿件 ID ${payload.platform_post_id}。将追加审计事件并启动新的观察期；原人工对账审计保留不变。`,
    okText: '确认补录',
    cancelText: '取消',
    async onOk() {
      saving.value = true
      try {
        const { data } = await desktopAcceptanceApi.supplementReceipt(source.record_id, payload)
        candidate.value = {
          ...source,
          expected_token: undefined,
          supplemented: true,
          supplement_event_id: data.receipt_event_id,
          receipt: {
            platform_post_id: payload.platform_post_id,
            published_url: payload.published_url,
            platform_review_status: payload.platform_review_status,
            platform_observed_at: payload.platform_observed_at,
            evidence_source: payload.evidence_source,
          },
        }
        message.success(`凭证已追加为审计事件 #${data.receipt_event_id}`)
        // Read back the committed state when the server supports supplemented reads.
        try {
          const verified = await desktopAcceptanceApi.receiptSupplement(source.record_id)
          candidate.value = verified.data
        } catch { /* Preserve the POST result for older servers. */ }
      } finally { saving.value = false }
    },
  })
}
</script>

<style scoped>
.receipt-section { margin-top: 16px; }
.lookup { padding: 18px 20px 0; }
.record-input { width: 270px; }
.record-grid { display: flex; flex-wrap: wrap; gap: 12px 28px; padding: 18px 20px; }
.audit-grid { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 12px; padding: 0 20px 18px; }
.audit-card { border: 1px solid var(--g-border-light); border-radius: 10px; padding: 12px 16px; min-width: 0; overflow-wrap: anywhere; }
.audit-card h3 { margin: 0 0 8px; font-size: 14px; }
.audit-card p { margin: 4px 0; color: var(--g-text-2); }
.receipt-form { max-width: 720px; padding: 0 20px 20px; }
.actions { margin-top: 16px; }
.field-error { color: #ff4d4f; margin-top: 4px; }
.mt-3 { margin: 0 20px 18px; }
@media (max-width: 760px) { .audit-grid { grid-template-columns: 1fr; } }
</style>
