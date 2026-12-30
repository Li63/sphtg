<template>
  <a-modal
    :open="open"
    title="发布详情"
    width="780px"
    :footer="null"
    @update:open="(v: boolean) => emit('update:open', v)"
  >
    <template v-if="loading && !current">
      <a-skeleton active />
    </template>

    <template v-else-if="current">
      <a-descriptions :column="2" size="small" bordered class="mb-3">
        <a-descriptions-item label="文章">
          <span class="cell-strong">{{ current.article_title || `#${current.article_id}` }}</span>
          <span class="cell-sub"> #{{ current.article_id }}</span>
        </a-descriptions-item>
        <a-descriptions-item label="平台">
          <span class="cell-strong">{{ current.platform_name || current.platform_code }}</span>
          <span v-if="current.platform_name" class="cell-sub"> {{ current.platform_code }}</span>
        </a-descriptions-item>
        <a-descriptions-item label="账号">
          <span class="cell-strong">{{ current.account_name || `账号 #${current.account_id}` }}</span>
          <span class="cell-sub"> #{{ current.account_id }}</span>
        </a-descriptions-item>
        <a-descriptions-item label="状态">
          <a-tag :color="statusColor(current.status)" :bordered="false">{{ statusLabel(current.status) }}</a-tag>
        </a-descriptions-item>
        <a-descriptions-item label="发布链接">
          <a v-if="current.published_url" :href="current.published_url" target="_blank" rel="noopener noreferrer">
            {{ current.published_url }}
          </a>
          <span v-else class="cell-sub">—</span>
        </a-descriptions-item>
        <a-descriptions-item label="提交时间">{{ fmtTime(current.created_at) }}</a-descriptions-item>
      </a-descriptions>

      <div v-if="current.error_message" class="err-block">
        <i class="i-mdi-alert-circle-outline" />
        <span>{{ current.error_message }}</span>
      </div>

      <div class="section-title">
        <span>发布进度</span>
        <a-tag v-if="isPolling" color="processing" :bordered="false">实时刷新中</a-tag>
      </div>
      <div v-if="stepHistory.length > 0" class="timeline">
        <div v-for="(s, i) in stepHistory" :key="i" class="timeline__row">
          <div class="timeline__dot" :class="{ 'timeline__dot--active': i === stepHistory.length - 1 }" />
          <div class="timeline__body">
            <div class="timeline__step">{{ s.step }}</div>
            <div class="timeline__ts">{{ fmtUnix(s.ts) }}</div>
          </div>
        </div>
      </div>
      <div v-else class="empty-row">暂无进度,等待执行…</div>

      <div class="section-title">浏览器快照</div>
      <div v-if="snapshots.length > 0" class="shots">
        <a-image-preview-group>
          <div v-for="(snap, i) in snapshots" :key="i" class="shots__item">
            <a-image
              :src="snapURL(snap.file)"
              :alt="`快照 #${i + 1}`"
              class="shots__img"
            />
            <div class="shots__cap">{{ snap.step || `节点 #${i + 1}` }}</div>
          </div>
        </a-image-preview-group>
      </div>
      <div v-else class="empty-row">尚未截取到浏览器快照(快照保留 24 小时)</div>
    </template>
  </a-modal>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { publishApi, type PublishRecord, type SnapshotEntry, type StepHistEntry } from '@/api/publishRecords'
import { formatDateTime } from '@/utils/dateTime'

const props = defineProps<{
  open: boolean
  recordId: number | null
}>()
const emit = defineEmits<{
  (e: 'update:open', v: boolean): void
}>()

const loading = ref(false)
const current = ref<PublishRecord | null>(null)
const snapshots = ref<SnapshotEntry[]>([])

const stepHistory = computed<StepHistEntry[]>(() => {
  const e = normalizeExtra(current.value?.extra)
  return Array.isArray(e?.step_history) ? e!.step_history! : []
})

const isPolling = computed(() => {
  const s = current.value?.status
  return s === 'pending' || s === 'running'
})

let timer: number | null = null

watch(
  () => [props.open, props.recordId] as [boolean, number | null],
  async ([open, id]) => {
    stopTimer()
    if (!open || !id) {
      current.value = null
      snapshots.value = []
      return
    }
    await load(id)
    if (isPolling.value) {
      timer = window.setInterval(() => {
        if (!props.open || !props.recordId) {
          stopTimer()
          return
        }
        load(props.recordId)
      }, 3000)
    }
  },
  { immediate: true },
)

async function load(id: number) {
  loading.value = true
  try {
    const { data } = await publishApi.detail(id)
    current.value = data.record
    snapshots.value = (data.snapshots || []).slice().sort((a, b) => a.ts - b.ts)
    if (!isPolling.value) stopTimer()
  } catch {
    // 静默:轮询期间偶发网络抖动不需要打扰用户
  } finally {
    loading.value = false
  }
}

function stopTimer() {
  if (timer) {
    window.clearInterval(timer)
    timer = null
  }
}

function snapURL(file: string): string {
  if (!props.recordId) return ''
  return publishApi.snapshotURL(props.recordId, file)
}

function statusColor(s: string): string {
  return ({ success: 'green', running: 'processing', failed: 'red', pending: 'orange' } as Record<string, string>)[s] || 'default'
}

function statusLabel(s: string): string {
  return ({ success: '已发布', running: '发布中', failed: '失败', pending: '待审核' } as Record<string, string>)[s] || s
}

const fmtTime = (value?: string) => formatDateTime(value)

function fmtUnix(ts: number): string {
  if (!ts) return '—'
  return formatDateTime(new Date(ts * 1000).toISOString())
}

function normalizeExtra(raw: unknown): Record<string, unknown> | null {
  if (!raw) return null
  if (typeof raw === 'string') {
    try { return JSON.parse(raw) } catch { return null }
  }
  return raw as Record<string, unknown>
}
</script>

<style scoped>
.cell-strong { font-weight: 500; color: var(--g-text-1, #1f1f1f); }
.cell-sub { color: var(--g-text-4, #8c8c8c); font-size: 12px; margin-left: 4px; }
.err-block {
  display: flex; gap: 8px; align-items: flex-start;
  background: #fff1f0; border: 1px solid #ffccc7; color: #cf1322;
  padding: 8px 12px; border-radius: 6px; margin-bottom: 16px; line-height: 1.5;
}
.section-title {
  font-weight: 600; color: var(--g-text-1, #1f1f1f);
  margin: 18px 0 10px; display: flex; align-items: center; gap: 10px;
}
.timeline { padding: 0 4px; }
.timeline__row { display: flex; gap: 12px; padding: 6px 0; }
.timeline__dot {
  width: 10px; height: 10px; border-radius: 50%;
  background: #d9d9d9; margin-top: 7px; flex-shrink: 0;
}
.timeline__dot--active { background: #1677ff; box-shadow: 0 0 0 4px rgba(22,119,255,0.15); }
.timeline__body { flex: 1; min-width: 0; }
.timeline__step { color: var(--g-text-2, #4a4a4a); line-height: 1.5; word-break: break-all; }
.timeline__ts { color: var(--g-text-4, #8c8c8c); font-size: 12px; margin-top: 2px; }
.shots { display: grid; grid-template-columns: repeat(auto-fill, minmax(180px, 1fr)); gap: 12px; }
.shots__item {
  border: 1px solid var(--g-border-2, #f0f0f0); border-radius: 6px; padding: 6px;
}
.shots__img {
  width: 100%; height: 120px; object-fit: cover; border-radius: 4px;
}
.shots__cap {
  font-size: 12px; color: var(--g-text-4, #8c8c8c);
  margin-top: 4px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
}
.empty-row {
  color: var(--g-text-4, #8c8c8c); padding: 8px 4px; font-size: 13px;
}
@media (max-width: 480px) {
  .shots { grid-template-columns: 1fr 1fr; gap: 8px; }
  .shots__img { height: 100px; }
  .timeline__row { gap: 8px; }
}
</style>
