<template>
  <main class="voucher-page">
    <header class="platform-header">
      <span class="platform-logo" :style="{ backgroundColor: platformBrandColor }">
        <img v-if="displayPlatformIcon" :src="displayPlatformIcon" :alt="platformName" @error="iconFailed = true" />
        <span v-else>AI</span>
      </span>
      <strong>{{ platformName }}</strong>
    </header>

    <section v-if="loading" class="voucher-card state-card" aria-label="正在加载凭证">
      <a-skeleton active :paragraph="{ rows: 12 }" />
    </section>
    <section v-else-if="loadError" class="voucher-card state-card">
      <a-result status="warning" title="凭证无法查看" :sub-title="loadError" />
    </section>
    <article v-else-if="voucher" class="voucher-card" aria-label="搜索结果凭证">
      <h1>{{ voucher.question || 'AI 查询结果' }}</h1>
      <div class="card-divider" />
      <div class="question-row">
        <div class="question-bubble">{{ voucher.question || '—' }}</div>
      </div>

      <div v-if="voucher.response_html" class="answer-content" v-html="renderedAnswer" />
      <a-empty v-else class="empty-answer" description="暂无可展示的回答" />

      <details v-if="safeCitations.length" class="references">
        <summary>参考 {{ safeCitations.length }} 篇资料 <span aria-hidden="true">›</span></summary>
        <ol>
          <li v-for="(citation, index) in safeCitations" :key="`${citation.link}-${index}`">
            <a :href="citation.link" target="_blank" rel="noopener noreferrer">
              {{ citation.title || citation.link }}
            </a>
          </li>
        </ol>
      </details>
    </article>

    <a v-if="platformChatURL" class="continue-link" :href="platformChatURL" target="_blank" rel="noopener noreferrer">
      <MessageOutlined class="continue-icon" aria-hidden="true" />
      和{{ platformName }}继续聊
    </a>
  </main>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { MessageOutlined } from '@ant-design/icons-vue'
import { metricApi, type MetricSearchReportVoucher } from '@/api/metric'
import { platformColor, platformIcon } from '@/utils/aiPlatform'
import { metricPlatformChatURL } from '@/utils/metricPlatformChat'
import { safeHttpHref } from '@/utils/safeHttpHref'
import { sanitizeSnapshotHtml } from '@/utils/sanitizeSnapshotHtml'

const route = useRoute()
const queryId = computed(() => Number(route.params.id))
const voucher = ref<MetricSearchReportVoucher | null>(null)
const loading = ref(false)
const loadError = ref('')
const iconFailed = ref(false)

const platformName = computed(() => voucher.value?.platform_name || voucher.value?.platform_code || 'AI 平台')
const platformBrandColor = computed(() => platformColor(voucher.value?.platform_code || platformName.value))
const displayPlatformIcon = computed(() => iconFailed.value ? '' : platformIcon(voucher.value?.platform_code || platformName.value))
const renderedAnswer = computed(() => sanitizeSnapshotHtml(voucher.value?.response_html || ''))
const platformChatURL = computed(() => metricPlatformChatURL(voucher.value?.platform_code))
const safeCitations = computed(() => (voucher.value?.citations || [])
  .map((item) => ({ title: item.title || '', link: safeHttpHref(item.link) }))
  .filter((item) => !!item.link))

let requestSequence = 0
async function loadVoucher(id: number) {
  const sequence = ++requestSequence
  voucher.value = null
  loadError.value = ''
  iconFailed.value = false
  if (!Number.isSafeInteger(id) || id <= 0) {
    loading.value = false
    loadError.value = '凭证 ID 无效。'
    return
  }
  loading.value = true
  try {
    const { data } = await metricApi.searchReportVoucher(id)
    if (sequence !== requestSequence) return
    voucher.value = data
  } catch (error: any) {
    if (sequence !== requestSequence) return
    loadError.value = error?.response?.status === 404
      ? '凭证不存在或不可查看。'
      : error?.response?.status === 403
        ? '你没有权限查看该凭证。'
        : '加载失败，请稍后重试。'
  } finally {
    if (sequence === requestSequence) loading.value = false
  }
}

watch(queryId, (id) => { void loadVoucher(id) }, { immediate: true })
</script>

<style scoped>
.voucher-page {
  min-height: 100vh;
  padding: 48px 24px 112px;
  background: linear-gradient(160deg, #e3ecff 0%, #e7e8ff 48%, #efe2ff 100%);
  color: #202124;
}
.platform-header {
  position: absolute;
  top: 12px;
  left: 16px;
  display: flex;
  align-items: center;
  gap: 9px;
  font-size: 16px;
}
.platform-logo {
  display: grid;
  width: 24px;
  height: 24px;
  place-items: center;
  overflow: hidden;
  border-radius: 6px;
  color: #fff;
  font-size: 9px;
  font-weight: 800;
}
.platform-logo img { width: 100%; height: 100%; object-fit: cover; }
.voucher-card {
  width: min(100%, 800px);
  min-height: 700px;
  margin: 0 auto;
  padding: 24px 20px 40px;
  border-radius: 20px;
  background: #fff;
}
.state-card { min-height: 300px; padding: 38px; }
.voucher-card h1 {
  margin: 0 0 20px;
  color: #111;
  font-size: 24px;
  font-weight: 700;
  line-height: 1.4;
  overflow-wrap: anywhere;
}
.card-divider { height: 1px; background: #e9e9e9; }
.question-row { display: flex; justify-content: flex-end; margin: 20px 0 34px; }
.question-bubble {
  max-width: 78%;
  padding: 11px 14px;
  border-radius: 12px;
  background: #f4f4f4;
  font-size: 14px;
  line-height: 1.6;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
.answer-content {
  padding: 0 14px;
  color: #444;
  font-size: 14px;
  line-height: 1.8;
  overflow-wrap: anywhere;
}
.answer-content :deep(> :first-child) { margin-top: 0; }
.answer-content :deep(h1), .answer-content :deep(h2),
.answer-content :deep(h3), .answer-content :deep(h4),
.answer-content :deep(h5), .answer-content :deep(h6) {
  margin: 1.5em 0 .75em;
  color: #333;
  font-size: 17px;
  font-weight: 700;
}
.answer-content :deep(p) { margin: 1em 0; }
.answer-content :deep(ul), .answer-content :deep(ol) { padding-left: 2.2em; }
.answer-content :deep(li + li) { margin-top: .45em; }
.answer-content :deep(a) { color: #275cf5; text-decoration: underline; text-underline-offset: 2px; }
.answer-content :deep(code) { padding: 2px 4px; border-radius: 4px; background: #f3f4f8; font-size: .9em; }
.answer-content :deep(pre) { max-width: 100%; padding: 14px; overflow-x: auto; border-radius: 8px; background: #202431; color: #f6f7fb; }
.answer-content :deep(pre code) { padding: 0; background: transparent; color: inherit; }
.answer-content :deep(table) { display: block; max-width: 100%; margin: 18px 0; overflow-x: auto; border-collapse: collapse; }
.answer-content :deep(th), .answer-content :deep(td) { min-width: 100px; padding: 9px 12px; border: 1px solid #e5e7eb; text-align: left; }
.answer-content :deep(th) { background: #f6f7fb; font-weight: 700; }
.answer-content :deep(hr) { margin: 24px 0; border: 0; border-top: 1px solid #e5e7eb; }
.answer-content :deep(mark) { background: #fff0a6; }
.answer-content :deep(blockquote) { margin: 1em 0; padding-left: 1em; border-left: 3px solid #d9e2ff; }
.empty-answer { padding: 100px 0; }
.references { margin: 36px 0 0; font-size: 13px; }
.references summary {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  padding: 8px 12px;
  border: 1px solid #dedede;
  border-radius: 8px;
  color: #777;
  cursor: pointer;
  list-style: none;
}
.references summary::-webkit-details-marker { display: none; }
.references summary span { font-size: 18px; line-height: 1; }
.references ol { margin: 16px 0 0; padding-left: 26px; }
.references li { margin-bottom: 8px; overflow-wrap: anywhere; }
.references a { color: #275cf5; }
.continue-link {
  position: fixed;
  z-index: 20;
  bottom: max(24px, env(safe-area-inset-bottom));
  left: 50%;
  display: inline-flex;
  align-items: center;
  gap: 8px;
  transform: translateX(-50%);
  padding: 10px 18px;
  border-radius: 999px;
  background: #275cf5;
  color: #fff;
  font-size: 14px;
  text-decoration: none;
  white-space: nowrap;
  box-shadow: 0 8px 24px rgba(39, 92, 245, .25);
}
.continue-link:hover { background: #144be7; color: #fff; }
.continue-icon { font-size: 13px; line-height: 1; }
@media (max-width: 700px) {
  .voucher-page { padding: 52px 10px 112px; }
  .platform-header { top: 12px; left: 12px; }
  .voucher-card { min-height: calc(100vh - 90px); padding: 20px 16px 34px; border-radius: 16px; }
  .voucher-card h1 { font-size: 20px; }
  .question-bubble { max-width: 90%; }
  .answer-content { padding: 0 3px; }
  .continue-link { bottom: max(16px, env(safe-area-inset-bottom)); }
}
</style>
