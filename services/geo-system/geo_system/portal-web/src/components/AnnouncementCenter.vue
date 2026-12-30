<template>
  <!-- 顶部「公告」按钮 + 弹窗 + 公告中心抽屉。放在 MainLayout 顶栏用户旁边。 -->
  <span class="ann-bell">
    <a-tooltip title="公告">
      <a-badge :count="badgeCount" :offset="[-4, 4]" size="small">
        <a-button type="text" class="ann-bell-btn" @click="centerOpen = true">
          <NotificationOutlined />
        </a-button>
      </a-badge>
    </a-tooltip>

    <!-- 弹窗(按频率;一次展示一条,多条排队,critical 优先) -->
    <!-- confirm-close=false:本弹窗无关闭按钮(closable=false),出口是「我知道了/不再提示」
         这类明确的阅读确认按钮,不属「取消/关闭」防误触范畴;ESC 语义同「我知道了」看下一条 -->
    <a-modal
      :open="!!current"
      :title="null"
      :footer="null"
      :closable="false"
      :mask-closable="false"
      :confirm-close="false"
      width="520px"
      @cancel="closeCurrent"
    >
      <div v-if="current" class="ann-popup">
        <div class="ann-popup-head">
          <a-tag :color="levelColor(current.level)">{{ levelLabel(current.level) }}</a-tag>
          <span class="ann-popup-title">{{ current.title }}</span>
        </div>
        <div class="ann-popup-body">{{ current.content }}</div>
        <div class="ann-popup-foot">
          <a-button type="text" size="small" @click="dismissCurrent">不再提示</a-button>
          <a-space>
            <span v-if="popupQueue.length > 1" class="ann-more">还有 {{ popupQueue.length - 1 }} 条</span>
            <a-button v-if="popupQueue.length > 1" type="link" size="small" @click="closeAll">全部知道了</a-button>
            <a-button type="primary" @click="closeCurrent">我知道了</a-button>
          </a-space>
        </div>
      </div>
    </a-modal>

    <!-- 公告中心:列出当前可见的全部公告(被覆盖的不显示),可逐条查看 -->
    <a-drawer v-model:open="centerOpen" title="公告中心" placement="right" width="420">
      <a-empty v-if="!items.length" description="暂无公告" />
      <a-collapse v-else accordion :bordered="false">
        <a-collapse-panel v-for="it in items" :key="it.id">
          <template #header>
            <a-tag :color="levelColor(it.level)" class="ann-list-tag">{{ levelLabel(it.level) }}</a-tag>
            <span :class="{ 'ann-read': it.dismissed }">{{ it.title }}</span>
            <a-tag v-if="it.dismissed" class="ann-dismiss-tag" color="default">已忽略</a-tag>
          </template>
          <template #extra>
            <span class="ann-list-time">{{ fmtTime(it.created_at) }}</span>
          </template>
          <div class="ann-list-body">{{ it.content }}</div>
          <div v-if="!it.dismissed" class="ann-list-foot">
            <a-button type="link" size="small" @click.stop="dismissOne(it)">知道了，不再提示</a-button>
          </div>
        </a-collapse-panel>
      </a-collapse>
    </a-drawer>
  </span>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { NotificationOutlined } from '@ant-design/icons-vue'
import { announcementApi, type AnnouncementView } from '@/api/announcements'
import { formatDateTimeMinute } from '@/utils/dateTime'

const route = useRoute()
const items = ref<AnnouncementView[]>([])
const centerOpen = ref(false)
const popupQueue = ref<AnnouncementView[]>([])
const sessionPopped = new Set<number>() // 本次会话已弹过的 id,避免同一会话重复打扰('每次进入'=每会话一次)

const current = computed(() => popupQueue.value[0] || null)
const badgeCount = computed(() => items.value.filter((i) => !i.dismissed).length)

function levelLabel(l: string) {
  return l === 'critical' ? '重要' : l === 'warning' ? '提醒' : '普通'
}
function levelColor(l: string) {
  return l === 'critical' ? 'red' : l === 'warning' ? 'orange' : 'blue'
}
function levelRank(l: string) {
  return l === 'critical' ? 0 : l === 'warning' ? 1 : 2
}
const fmtTime = (value: string) => formatDateTimeMinute(value, '')

function isToday(iso?: string | null): boolean {
  if (!iso) return false
  const d = new Date(iso)
  const n = new Date()
  return d.getFullYear() === n.getFullYear() && d.getMonth() === n.getMonth() && d.getDate() === n.getDate()
}

// 是否应在当前页面弹出该公告(页面匹配 + 频率 + 未不再提示 + 本会话未弹过)。
function eligible(it: AnnouncementView): boolean {
  if (it.dismissed || sessionPopped.has(it.id)) return false
  const rn = String(route.name || '')
  if (it.page_key && it.page_key !== rn) return false
  if (it.popup_frequency === 'every') return true
  if (!it.last_popped_at) return true
  if (it.popup_frequency === 'once') return false
  if (it.popup_frequency === 'daily') return !isToday(it.last_popped_at)
  return false
}

function evaluatePopups() {
  const toPop = items.value.filter(eligible).sort((a, b) => levelRank(a.level) - levelRank(b.level))
  for (const it of toPop) {
    sessionPopped.add(it.id)
    it.last_popped_at = new Date().toISOString()
    announcementApi.markPopped(it.id).catch(() => {})
    if (!popupQueue.value.some((q) => q.id === it.id)) popupQueue.value.push(it)
  }
}

function closeCurrent() {
  popupQueue.value.shift()
}

function closeAll() {
  // markPopped 已在 evaluatePopups 落库,清队列无需额外请求。
  popupQueue.value = []
}

async function dismissCurrent() {
  const it = current.value
  if (!it) return
  await doDismiss(it.id)
  popupQueue.value.shift()
}

// 公告中心里「知道了，不再提示」:从抽屉清掉角标并停弹(解决 once 公告角标永久挂不掉)。
async function dismissOne(it: AnnouncementView) {
  await doDismiss(it.id)
}

async function doDismiss(id: number) {
  try {
    await announcementApi.dismiss(id)
  } catch {
    /* 失败也先置本地状态,下次进入仍按服务端状态校正 */
  }
  const target = items.value.find((x) => x.id === id)
  if (target) target.dismissed = true
}

let lastLoad = 0
async function load() {
  try {
    const { data } = await announcementApi.inbox()
    items.value = data.items || []
    evaluatePopups()
  } catch {
    /* 静默:公告不应阻塞主流程 */
  } finally {
    lastLoad = Date.now()
  }
}

// 回到标签页/窗口重新聚焦时,节流地重新拉取(长开页面也能拿到新发布的公告)。
function maybeReload() {
  if (document.visibilityState !== 'visible') return
  if (Date.now() - lastLoad < 60_000) return
  load()
}

// 路由切换时按新页面重新评估弹窗(按页面定向的公告)。
watch(() => route.name, () => evaluatePopups())

onMounted(() => {
  load()
  window.addEventListener('focus', maybeReload)
  document.addEventListener('visibilitychange', maybeReload)
})
onUnmounted(() => {
  window.removeEventListener('focus', maybeReload)
  document.removeEventListener('visibilitychange', maybeReload)
})
</script>

<style scoped>
.ann-bell {
  display: inline-flex;
  align-items: center;
}
/* 定宽图标按钮:让徽标贴住铃铛右上角,而非浮在按钮内边距外侧。 */
.ann-bell-btn {
  width: 34px;
  height: 34px;
  padding: 0;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  font-size: 18px;
  color: var(--g-text-2, #555);
}
.ann-popup-head {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-bottom: 12px;
}
.ann-popup-title {
  font-size: 16px;
  font-weight: 700;
  color: var(--g-text-1, #1a1a1a);
}
.ann-popup-body {
  white-space: pre-wrap;
  word-break: break-word;
  font-size: 14px;
  line-height: 1.8;
  color: var(--g-text-1, #333);
  max-height: 50vh;
  overflow: auto;
}
.ann-popup-foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin-top: 18px;
}
.ann-more {
  font-size: 12px;
  color: var(--g-text-3, #999);
}
.ann-list-tag {
  margin-right: 6px;
}
.ann-dismiss-tag {
  margin-left: 6px;
}
.ann-list-body {
  white-space: pre-wrap;
  word-break: break-word;
  font-size: 13px;
  line-height: 1.7;
  color: var(--g-text-2, #444);
}
.ann-list-foot {
  margin-top: 8px;
  text-align: right;
}
.ann-list-time {
  font-size: 12px;
  color: var(--g-text-3, #999);
}
.ann-read {
  color: var(--g-text-3, #999);
}
@media (max-width: 480px) {
  .ann-popup-head { align-items: flex-start; }
  .ann-popup-foot { align-items: stretch; flex-direction: column-reverse; gap: 10px; }
  .ann-popup-foot :deep(.ant-space) { flex-wrap: wrap; }
}
</style>
