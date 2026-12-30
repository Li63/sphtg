<!--
  已登录 AI 账号的手动平台操作窗口。会话最长 30 分钟；保存关闭会校验并
  回写登录态，直接关闭（含右上角 X）则恢复原登录态并释放账号锁。
-->
<template>
  <a-modal
    :open="open"
    :width="1120"
    :footer="null"
    :mask-closable="false"
    :keyboard="!saving && !directClosing"
    :closable="!saving && !directClosing"
    :confirm-close="false"
    title="打开平台"
    wrap-class-name="metric-platform-modal"
    @cancel="requestDirectClose"
    @update:open="onModalOpenUpdate"
  >
    <div class="metric-platform">
      <div class="metric-platform__head">
        <div>
          <div class="metric-platform__title">{{ platformName }} · {{ accountLabel }}</div>
          <div class="metric-platform__sub">使用该账号已保存的登录态、浏览器身份和企业统一代理出口</div>
        </div>
        <a-tag :color="session?.status === 'waiting' ? 'blue' : 'default'" :bordered="false">
          {{ remainingLabel }}
        </a-tag>
      </div>

      <a-alert
        type="warning"
        show-icon
        class="metric-platform__warning"
        message="下方操作会真实作用于 AI 平台"
        description="发送问题、删除对话或修改设置会立即生效，系统无法撤销。手动窗口开启期间，新测评不会使用该账号；第一版不支持本机文件上传、多标签页或弹出窗口管理。"
      />

      <div v-if="creating" class="metric-platform__loading">
        <a-spin tip="正在还原账号登录态并打开平台…" />
      </div>

      <a-result
        v-else-if="createError"
        status="warning"
        title="暂时无法打开平台"
        :sub-title="createError"
      >
        <template #extra>
          <a-button type="primary" @click="startSession">重试</a-button>
          <a-button @click="finishClose">关闭</a-button>
        </template>
      </a-result>

      <a-result
        v-else-if="isTerminal"
        status="warning"
        :title="session?.status === 'expired' ? '操作已超时' : '平台会话已结束'"
        :sub-title="session?.note || '本次页面登录态未保存，请重新打开后操作'"
      >
        <template #extra>
          <a-button type="primary" @click="restartSession">重新打开</a-button>
          <a-button @click="finishClose">关闭</a-button>
        </template>
      </a-result>

      <template v-else-if="session">
        <div v-if="isSavingPhase" class="metric-platform__loading">
          <a-spin :tip="session.manual_confirm ? '登录态已保存，正在关闭远程窗口…' : '正在校验并保存登录态…'" />
        </div>
        <!-- 仅在可操作阶段挂载 Viewer；保存阶段立即卸载，停止 WS 重连和输入转发。 -->
        <SelfMediaBrowserViewer
          v-else-if="session.status === 'waiting' && session.phase === 'manual_browse'"
          :ws-url="viewerWsUrl"
          :readonly="false"
          :network-route="session.network_route"
        />
        <div v-if="!isSavingPhase" class="metric-platform__bar">
          <div class="metric-platform__bar-note">
            <i class="i-mdi-information-outline" />
            可点击、输入、粘贴文本、滚动，并在平台内跳转页面
          </div>
          <a-space>
            <a-button :disabled="saving" :loading="directClosing" @click="requestDirectClose">直接关闭</a-button>
            <a-button type="primary" :loading="saving" @click="saveAndClose">保存登录态并关闭</a-button>
          </a-space>
        </div>
      </template>
    </div>
  </a-modal>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { message } from 'ant-design-vue'
import { confirmClose } from '@/plugins/guardClose'
import {
  buildMetricBrowserViewerWsUrl,
  metricApi,
  type LoginSession,
  type MetricAccount,
} from '@/api/metric'
import SelfMediaBrowserViewer from '../selfMedia/SelfMediaBrowserViewer.vue'

const props = defineProps<{
  open: boolean
  account: MetricAccount | null
  platformName: string
}>()

const emit = defineEmits<{
  (e: 'update:open', value: boolean): void
  (e: 'saved'): void
}>()

const session = ref<LoginSession | null>(null)
const creating = ref(false)
const saving = ref(false)
const directClosing = ref(false)
const createError = ref('')
const now = ref(Date.now())
let pollTimer: ReturnType<typeof setInterval> | null = null
let clockTimer: ReturnType<typeof setInterval> | null = null
let closing = false
let savedHandled = false

const accountLabel = computed(() =>
  props.account?.account_name || props.account?.login_name || (props.account ? `账号 #${props.account.id}` : '—'),
)
const viewerWsUrl = computed(() => (session.value ? buildMetricBrowserViewerWsUrl(session.value.id) : ''))
const isTerminal = computed(() => {
  const status = session.value?.status
  return status === 'failed' || status === 'expired' || status === 'cancelled'
})
const isSavingPhase = computed(() => session.value?.status === 'waiting' && session.value?.phase === 'manual_saving')
const remainingLabel = computed(() => {
  if (!session.value?.expires_at) return creating.value ? '准备中' : '最长 30 分钟'
  const seconds = Math.max(0, Math.floor((+new Date(session.value.expires_at) - now.value) / 1000))
  const minutes = Math.floor(seconds / 60)
  const rest = seconds % 60
  return `剩余 ${String(minutes).padStart(2, '0')}:${String(rest).padStart(2, '0')}`
})

function apiError(e: unknown, fallback: string): string {
  return (e as { response?: { data?: { error?: string } } })?.response?.data?.error || fallback
}

async function startSession() {
  if (!props.account || creating.value) return
  const accountId = props.account.id
  stopTimers()
  session.value = null
  createError.value = ''
  creating.value = true
  try {
    const { data } = await metricApi.createBrowserSession(accountId)
    // 创建请求未返回前用户可能已关闭弹窗；拿到 id 后必须立即释放账号槽。
    if (!props.open || closing) {
      await metricApi.closeBrowserSession(data.id).catch(() => {})
      return
    }
    session.value = data
    startTimers()
  } catch (e) {
    createError.value = apiError(e, '打开平台失败，请稍后重试')
    console.error('[metric] create manual browser session failed', e)
  } finally {
    creating.value = false
  }
}

function startTimers() {
  stopTimers()
  now.value = Date.now()
  clockTimer = setInterval(() => {
    now.value = Date.now()
  }, 1000)
  pollTimer = setInterval(async () => {
    if (!session.value || session.value.status !== 'waiting') return
    try {
      const { data } = await metricApi.getBrowserSession(session.value.id)
      session.value = data
      if (data.status !== 'waiting') {
        stopTimers()
        if (data.status === 'success' && !saving.value) handleSaved()
      }
    } catch (e) {
      console.debug('[metric] poll manual browser session failed', e)
    }
  }, 1500)
}

function stopTimers() {
  if (pollTimer) clearInterval(pollTimer)
  if (clockTimer) clearInterval(clockTimer)
  pollTimer = null
  clockTimer = null
}

async function saveAndClose() {
  if (!session.value || saving.value) return
  const id = session.value.id
  session.value = { ...session.value, phase: 'manual_saving' }
  saving.value = true
  try {
    const { data } = await metricApi.saveBrowserSession(id)
    session.value = data
    handleSaved()
  } catch (e) {
    // 校验失败时后端会保留页面和原凭据，用户可继续登录后再次保存。
    console.error('[metric] save manual browser session failed', e)
    try {
      const { data } = await metricApi.getBrowserSession(id)
      session.value = data
      if (data.status === 'success') handleSaved()
    } catch (refreshError) {
      console.debug('[metric] refresh manual browser session after save failed', refreshError)
    }
  } finally {
    saving.value = false
    if (session.value?.status === 'success') handleSaved()
  }
}

function handleSaved() {
  if (savedHandled) return
  savedHandled = true
  message.success('登录态已保存，账号状态已刷新')
  emit('saved')
  finishClose()
}

function requestDirectClose() {
  if (saving.value || closing) return
  confirmClose(() => void directClose(), {
    title: '确认直接关闭？',
    content: '本次页面中的登录态变化不会保存；平台内已经发送的问题、删除的对话或修改的设置不会撤销。',
    okText: '直接关闭',
  })
}

function onModalOpenUpdate(value: boolean) {
  if (!value) requestDirectClose()
}

async function directClose() {
  if (closing) return
  closing = true
  directClosing.value = true
  const id = session.value?.id
  if (id) {
    try {
      await metricApi.closeBrowserSession(id)
    } catch (e) {
      console.debug('[metric] close manual browser session failed', e)
    }
  }
  finishClose()
}

async function restartSession() {
  const id = session.value?.id
  if (id) await metricApi.closeBrowserSession(id).catch(() => {})
  await startSession()
}

function finishClose() {
  closing = true
  stopTimers()
  emit('update:open', false)
  session.value = null
  createError.value = ''
}

watch(
  () => props.open,
  (value) => {
    if (value) {
      closing = false
      directClosing.value = false
      savedHandled = false
      void startSession()
      return
    }
    if (!closing && session.value?.status === 'waiting') {
      metricApi.closeBrowserSession(session.value.id).catch(() => {})
    }
    stopTimers()
    session.value = null
    createError.value = ''
    closing = false
    directClosing.value = false
  },
)

onBeforeUnmount(() => {
  if (session.value?.status === 'waiting') {
    metricApi.closeBrowserSession(session.value.id).catch(() => {})
  }
  stopTimers()
})
</script>

<style scoped>
.metric-platform__head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 16px;
  margin-bottom: 12px;
}
.metric-platform__title {
  color: var(--g-text-1, #1f1f1f);
  font-size: var(--g-fs-lg, 16px);
  font-weight: var(--g-fw-bold, 700);
}
.metric-platform__sub {
  margin-top: 3px;
  color: var(--g-text-3, #8c8c8c);
  font-size: var(--g-fs-sm, 12px);
}
.metric-platform__warning {
  margin-bottom: 12px;
}
.metric-platform__loading {
  display: flex;
  min-height: 460px;
  align-items: center;
  justify-content: center;
}
.metric-platform__bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 16px;
  margin-top: 14px;
}
.metric-platform__bar-note {
  display: flex;
  align-items: center;
  gap: 6px;
  color: var(--g-text-3, #8c8c8c);
  font-size: var(--g-fs-sm, 12px);
}
.metric-platform__bar-note i {
  color: var(--g-primary, #535bf2);
}
@media (max-width: 720px) {
  .metric-platform__bar {
    align-items: stretch;
    flex-direction: column;
  }
  .metric-platform__bar :deep(.ant-space) {
    justify-content: flex-end;
  }
}
</style>
