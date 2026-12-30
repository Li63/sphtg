<template>
  <div class="page-wrap result-page-wrap">
    <div class="result-actions">
      <a-button type="text" class="back-button" @click="router.push('/metric-dashboard')">
        <template #icon><LeftOutlined /></template>
        返回效果总览
      </a-button>
    </div>

    <section v-if="loading" class="result-loading">
      <a-skeleton :paragraph="{ rows: 12 }" active />
    </section>

    <a-result v-else-if="loadError" status="warning" title="查询结果无法查看" :sub-title="loadError">
      <template #extra>
        <a-button type="primary" @click="router.push('/metric-dashboard')">返回效果总览</a-button>
      </template>
    </a-result>

    <article
      v-else-if="snapshot"
      class="answer-page"
      :style="{ '--platform-color': platformBrandColor }"
      aria-label="AI 查询结果"
    >
      <header class="answer-header">
        <div class="platform-line">
          <span class="platform-badge" aria-hidden="true">
            <img
              v-if="displayPlatformIcon"
              :src="displayPlatformIcon"
              :alt="platformName"
              @error="iconFailed = true"
            />
            <span v-else>AI</span>
          </span>
          <strong>{{ platformName }}</strong>
        </div>
        <h1>{{ snapshot.question || 'AI 查询结果' }}</h1>
        <time :datetime="snapshot.captured_at">{{ formatDate(snapshot.captured_at) }}</time>
      </header>

      <div class="header-divider" />

      <section class="question-row" aria-label="提问内容">
        <div class="question-bubble">{{ snapshot.question || '—' }}</div>
      </section>

      <p class="analysis-status">
        已完成分析<span v-if="safeCitations.length">，共参考 {{ safeCitations.length }} 篇资料</span>
      </p>

      <section class="answer-document" aria-label="AI 回答">
        <div v-if="snapshot.response_text" class="answer-content" v-html="renderedAnswer" />
        <a-empty v-else description="暂无可展示的回答" />
      </section>

      <section v-if="safeCitations.length" class="citation-panel" aria-label="参考资料">
        <h2>参考资料</h2>
        <ol class="citation-list">
          <li v-for="(citation, index) in safeCitations" :key="`${citation.link}-${index}`">
            <span class="citation-index">{{ index + 1 }}</span>
            <div>
              <a :href="citation.link" target="_blank" rel="noopener noreferrer">
                {{ citation.title || citation.link }}
              </a>
              <span>{{ citeHost(citation.link) }}</span>
            </div>
          </li>
        </ol>
      </section>
    </article>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { LeftOutlined } from '@ant-design/icons-vue'
import { metricApi, type AICitationLink, type MetricGuidedSnapshot } from '@/api/metric'
import { platformColor, platformIcon } from '@/utils/aiPlatform'
import { formatDate } from '@/utils/dateTime'
import { sanitizeSnapshotHtml } from '@/utils/sanitizeSnapshotHtml'

const route = useRoute()
const router = useRouter()
const snapshotId = computed(() => Number(route.params.id) || 0)
const snapshot = ref<MetricGuidedSnapshot | null>(null)
const loading = ref(false)
const loadError = ref('')
const iconFailed = ref(false)

const platformName = computed(() => {
  return snapshot.value?.platform_name || snapshot.value?.platform_code || 'AI 平台'
})

const platformBrandColor = computed(() => platformColor(snapshot.value?.platform_code || platformName.value))
const displayPlatformIcon = computed(() => {
  if (iconFailed.value) return ''
  return platformIcon(snapshot.value?.platform_code || platformName.value)
})

const renderedAnswer = computed(() => {
  return sanitizeSnapshotHtml(snapshot.value?.response_text || '')
})

function safeHTTPURL(value: string): string {
  try {
    const url = new URL(value)
    return url.protocol === 'http:' || url.protocol === 'https:' ? url.toString() : ''
  } catch {
    return ''
  }
}

const safeCitations = computed<AICitationLink[]>(() =>
  (snapshot.value?.citations || [])
    .map((item) => ({ title: item.title || '', link: safeHTTPURL(item.link || '') }))
    .filter((item) => !!item.link),
)

function citeHost(link: string): string {
  try {
    return new URL(link).hostname.replace(/^www\./, '')
  } catch {
    return ''
  }
}

let snapshotRequestSequence = 0

async function loadSnapshot(id: number) {
  const requestSequence = ++snapshotRequestSequence
  snapshot.value = null
  loadError.value = ''
  iconFailed.value = false
  if (!id) {
    loading.value = false
    loadError.value = '结果 ID 无效。'
    return
  }
  loading.value = true
  try {
    const { data } = await metricApi.guidedSnapshot(id)
    if (requestSequence !== snapshotRequestSequence) return
    snapshot.value = data
  } catch (error: any) {
    if (requestSequence !== snapshotRequestSequence) return
    const status = error?.response?.status
    loadError.value = status === 404
      ? '结果不存在或已失效。'
      : status === 403
        ? '你没有权限查看该结果。'
        : '加载失败，请稍后重试。'
  } finally {
    if (requestSequence === snapshotRequestSequence) loading.value = false
  }
}

watch(snapshotId, (id) => {
  void loadSnapshot(id)
}, { immediate: true })
</script>

<style scoped>
.result-page-wrap {
  max-width: 1180px;
  margin: 0 auto;
}
.result-actions {
  margin-bottom: 12px;
}
.back-button {
  padding-inline: 4px 12px;
  color: var(--g-text-2);
}
.result-loading,
.answer-page {
  border: 1px solid color-mix(in srgb, var(--g-border) 82%, transparent);
  border-radius: 18px;
  background: var(--g-bg-card);
  box-shadow: 0 14px 40px rgb(15 23 42 / 6%);
}
.result-loading {
  padding: 36px;
}
.answer-page {
  min-width: 0;
  padding: 34px 42px 48px;
  color: var(--g-text-1);
}
.answer-header h1 {
  margin: 14px 0 8px;
  color: var(--g-text-1);
  font-size: clamp(24px, 3vw, 34px);
  font-weight: 720;
  letter-spacing: -0.02em;
  line-height: 1.32;
  overflow-wrap: anywhere;
}
.answer-header time {
  color: var(--g-text-4);
  font-size: 13px;
}
.platform-line {
  display: flex;
  align-items: center;
  gap: 9px;
  color: var(--g-text-2);
  font-size: 14px;
}
.platform-badge {
  display: grid;
  width: 30px;
  height: 30px;
  place-items: center;
  overflow: hidden;
  border-radius: 9px;
  color: #fff;
  background: var(--platform-color, var(--g-primary));
  box-shadow: 0 5px 14px color-mix(in srgb, var(--platform-color, var(--g-primary)) 22%, transparent);
  font-size: 10px;
  font-weight: 800;
}
.platform-badge img {
  width: 100%;
  height: 100%;
  object-fit: cover;
}
.header-divider {
  height: 1px;
  margin: 24px 0 16px;
  background: var(--g-border);
}
.question-row {
  display: flex;
  justify-content: flex-end;
  padding: 0 0 18px;
}
.question-bubble {
  max-width: min(76%, 760px);
  padding: 14px 18px;
  border-radius: 18px 18px 5px 18px;
  color: var(--g-text-1);
  background: color-mix(in srgb, var(--platform-color, var(--g-primary)) 10%, #f7fbff);
  font-size: 15px;
  line-height: 1.7;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
.analysis-status {
  margin: 0 0 18px;
  color: var(--g-text-4);
  font-size: 13px;
}
.answer-document {
  min-width: 0;
}
.answer-content {
  min-width: 0;
  max-width: 100%;
  color: var(--g-text-1);
  font-size: 16px;
  line-height: 1.9;
  overflow-wrap: anywhere;
}
.answer-content :deep(> :first-child) { margin-top: 0; }
.answer-content :deep(> :last-child) { margin-bottom: 0; }
.answer-content :deep(h1),
.answer-content :deep(h2),
.answer-content :deep(h3),
.answer-content :deep(h4) {
  margin: 1.55em 0 0.65em;
  color: var(--g-text-1);
  font-weight: 720;
  line-height: 1.45;
}
.answer-content :deep(h1) { font-size: 24px; }
.answer-content :deep(h2) { font-size: 20px; }
.answer-content :deep(h3) { font-size: 18px; }
.answer-content :deep(h4) { font-size: 16px; }
.answer-content :deep(p) { margin: 0.9em 0; }
.answer-content :deep(ul),
.answer-content :deep(ol) {
  margin: 0.9em 0;
  padding-left: 1.55em;
}
.answer-content :deep(li + li) { margin-top: 0.42em; }
.answer-content :deep(strong) { font-weight: 720; }
.answer-content :deep(mark) {
  color: inherit;
  background: transparent;
  font-weight: 720;
}
.answer-content :deep(a) {
  color: var(--platform-color, var(--g-primary));
  text-decoration: none;
}
.answer-content :deep(a:hover) { text-decoration: underline; }
.answer-content :deep(blockquote) {
  margin: 1.1em 0;
  padding: 10px 16px;
  border-left: 3px solid color-mix(in srgb, var(--platform-color, var(--g-primary)) 45%, var(--g-border));
  color: var(--g-text-2);
  background: var(--g-bg-subtle);
}
.answer-content :deep(code) {
  padding: 2px 5px;
  border-radius: 5px;
  background: var(--g-bg-subtle);
  font-size: 0.9em;
}
.answer-content :deep(pre) {
  max-width: 100%;
  padding: 15px;
  overflow-x: auto;
  border-radius: 10px;
  background: #111827;
  color: #e5e7eb;
}
.answer-content :deep(pre code) { padding: 0; background: transparent; }
.answer-content :deep(table) {
  display: table;
  width: 100%;
  max-width: 100%;
  margin: 1.25em 0;
  overflow: hidden;
  border: 1px solid var(--g-border);
  border-radius: 14px;
  border-spacing: 0;
  border-collapse: separate;
  font-size: 14px;
  line-height: 1.65;
}
.answer-content :deep(th),
.answer-content :deep(td) {
  padding: 12px 14px;
  border-right: 1px solid var(--g-border);
  border-bottom: 1px solid var(--g-border);
  text-align: left;
  vertical-align: top;
}
.answer-content :deep(th) {
  background: color-mix(in srgb, var(--g-bg-subtle) 72%, var(--g-bg-card));
  font-weight: 680;
}
.answer-content :deep(tr:last-child td) { border-bottom: 0; }
.answer-content :deep(th:last-child),
.answer-content :deep(td:last-child) { border-right: 0; }
.citation-panel {
  margin-top: 34px;
  padding-top: 24px;
  border-top: 1px solid var(--g-border);
}
.citation-panel h2 {
  margin: 0 0 14px;
  font-size: 18px;
}
.citation-list {
  display: grid;
  margin: 0;
  padding: 0;
  gap: 10px;
  list-style: none;
}
.citation-list li {
  display: flex;
  align-items: flex-start;
  gap: 11px;
  padding: 12px 14px;
  border: 1px solid var(--g-border);
  border-radius: 11px;
  background: color-mix(in srgb, var(--g-bg-subtle) 45%, var(--g-bg-card));
}
.citation-index {
  display: grid;
  flex: 0 0 auto;
  width: 24px;
  height: 24px;
  place-items: center;
  border-radius: 50%;
  color: var(--platform-color, var(--g-primary));
  background: color-mix(in srgb, var(--platform-color, var(--g-primary)) 11%, transparent);
  font-size: 12px;
  font-weight: 700;
}
.citation-list div { min-width: 0; }
.citation-list a {
  display: block;
  color: var(--g-text-1);
  font-weight: 600;
  overflow-wrap: anywhere;
}
.citation-list a:hover { color: var(--platform-color, var(--g-primary)); }
.citation-list div > span {
  display: block;
  margin-top: 3px;
  color: var(--g-text-4);
  font-size: 12px;
}

@media (max-width: 720px) {
  .result-page-wrap { padding-inline: 0; }
  .result-actions { padding-inline: 8px; }
  .answer-page {
    padding: 24px 18px 34px;
    border-right: 0;
    border-left: 0;
    border-radius: 0;
    box-shadow: none;
  }
  .answer-header h1 { font-size: 24px; }
  .question-bubble { max-width: 92%; padding: 12px 14px; }
  .answer-content { font-size: 15px; line-height: 1.82; }
  .answer-content :deep(table) {
    display: block;
    overflow-x: auto;
    overscroll-behavior-x: contain;
  }
  .answer-content :deep(th),
  .answer-content :deep(td) { min-width: 132px; padding: 10px 11px; }
}
</style>
