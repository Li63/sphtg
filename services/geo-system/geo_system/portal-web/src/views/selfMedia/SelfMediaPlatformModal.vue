<!--
  已登录账号的手动平台操作窗口。创建会话后复用交互式远程浏览器；平台内操作立即真实生效。
  会话最长 30 分钟。保存关闭会校验并回写登录态，直接关闭（含右上角 X）则丢弃本次状态变化。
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
    wrap-class-name="sm-platform-modal"
    @cancel="requestDirectClose"
    @update:open="onModalOpenUpdate"
  >
    <div class="sm-platform">
      <div class="sm-platform__head">
        <div>
          <div class="sm-platform__title">{{ platformName }} · {{ accountLabel }}</div>
          <div class="sm-platform__sub">使用该账号已保存的登录态、浏览器身份和代理出口</div>
        </div>
        <a-tag :color="session?.status === 'waiting' ? 'blue' : 'default'" :bordered="false">
          {{ remainingLabel }}
        </a-tag>
      </div>

      <a-alert
        type="warning"
        show-icon
        class="sm-platform__warning"
        message="下方操作会真实作用于平台"
        description="发布、删除、修改等操作会立即在平台生效，系统无法撤销。操作期间该账号的自动发文会暂停；第一版不支持从本机选择或上传文件。"
      />

      <div v-if="creating" class="sm-platform__loading">
        <a-spin tip="正在还原账号登录态并打开平台…" />
      </div>

      <a-result
        v-else-if="createError"
        status="warning"
        :title="createErrorCode === 'account_recovery_required' ? '账号需要管理员恢复' : '暂时无法打开平台'"
        :sub-title="createError"
      >
        <template #extra>
          <a-button v-if="createErrorCode !== 'account_recovery_required'" type="primary" @click="startSession">重试</a-button>
          <a-button @click="finishClose">关闭</a-button>
        </template>
      </a-result>

      <a-result
        v-else-if="isTerminal"
        status="warning"
        :title="session?.status === 'expired' ? '操作已超时' : '平台会话已结束'"
        :sub-title="session?.note || '本次页面状态未保存，请重新打开后操作'"
      >
        <template #extra>
          <a-button type="primary" @click="restartSession">重新打开</a-button>
          <a-button @click="finishClose">关闭</a-button>
        </template>
      </a-result>

      <template v-else-if="session">
        <div v-if="isSavingPhase" class="sm-platform__loading">
          <a-spin :tip="session.manual_confirm ? '登录态已保存，正在关闭远程窗口…' : '正在校验并保存登录态…'" />
        </div>
        <SelfMediaBrowserViewer
          v-else-if="session.status === 'waiting' && session.phase === 'manual_browse'"
          :ws-url="viewerWsUrl"
          :readonly="false"
          :network-route="session.network_route"
        />
        <div v-if="!isSavingPhase" class="sm-platform__bar">
          <div class="sm-platform__bar-note">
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
  buildBrowserViewerWsUrl,
  selfMediaApi,
  type Account,
  type LoginSession,
} from '@/api/selfMedia'
import SelfMediaBrowserViewer from './SelfMediaBrowserViewer.vue'

const props = defineProps<{
  open: boolean
  account: Account | null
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
const createErrorCode = ref('')
const now = ref(Date.now())
let pollTimer: ReturnType<typeof setInterval> | null = null
let clockTimer: ReturnType<typeof setInterval> | null = null
let closing = false
let savedHandled = false

const accountLabel = computed(() =>
  props.account?.account_name || props.account?.login_name || (props.account ? `账号 #${props.account.id}` : '—'),
)
const viewerWsUrl = computed(() => (session.value ? buildBrowserViewerWsUrl(session.value.id) : ''))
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

function apiCode(e: unknown): string {
  return (e as { response?: { data?: { code?: string } } })?.response?.data?.code || ''
}

async function startSession() {
  if (!props.account || creating.value) return
  const accountId = props.account.id
  stopTimers()
  session.value = null
  createError.value = ''
  createErrorCode.value = ''
  creating.value = true
  try {
    const { data } = await selfMediaApi.createBrowserSession(accountId)
    // 用户可能在创建请求尚未返回时就关闭了弹窗；收到 id 后必须立即释放，不能泄漏账号锁。
    if (!props.open || closing) {
      await selfMediaApi.closeBrowserSession(data.id).catch(() => {})
      return
    }
    session.value = data
    startTimers()
  } catch (e) {
    createErrorCode.value = apiCode(e)
    const errorText = apiError(e, '打开平台失败，请稍后重试')
    const detail = (e as { response?: { data?: { guard_id?: number; record_id?: number } } })?.response?.data
    createError.value = createErrorCode.value === 'account_recovery_required' && detail?.guard_id
      ? `${errorText}（保护会话 #${detail.guard_id}${detail.record_id ? `，发布记录 #${detail.record_id}` : ''}）`
      : errorText
    console.error('[selfmedia] create manual browser session failed', e)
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
      const { data } = await selfMediaApi.getBrowserSession(session.value.id)
      session.value = data
      if (data.status !== 'waiting') {
        stopTimers()
        if (data.status === 'success' && !saving.value) handleSaved()
      }
    } catch (e) {
      console.debug('[selfmedia] poll manual browser session failed', e)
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
    const { data } = await selfMediaApi.saveBrowserSession(id)
    session.value = data
    handleSaved()
  } catch (e) {
    // 校验失败会保留页面与原凭据；若仅浏览器清理较慢，轮询会在后台收尾成功后自动关闭。
    console.error('[selfmedia] save manual browser session failed', e)
    try {
      const { data } = await selfMediaApi.getBrowserSession(id)
      session.value = data
      if (data.status === 'success') handleSaved()
    } catch (refreshError) {
      console.debug('[selfmedia] refresh manual browser session after save failed', refreshError)
    }
    if (session.value?.status !== 'success') {
      message.error(apiError(e, '登录态保存失败，请检查登录状态后重试'))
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
    content: '本次页面中的登录态变化不会保存；平台内已经执行的发布、删除或修改不会撤销。',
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
      await selfMediaApi.closeBrowserSession(id)
    } catch (e) {
      console.debug('[selfmedia] close manual browser session failed', e)
    }
  }
  finishClose()
}

async function restartSession() {
  const id = session.value?.id
  if (id) await selfMediaApi.closeBrowserSession(id).catch(() => {})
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
      selfMediaApi.closeBrowserSession(session.value.id).catch(() => {})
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
    selfMediaApi.closeBrowserSession(session.value.id).catch(() => {})
  }
  stopTimers()
})
</script>

<style scoped>
.sm-platform__head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 16px;
  margin-bottom: 12px;
}
.sm-platform__title {
  color: var(--g-text-1, #1f1f1f);
  font-size: var(--g-fs-lg, 16px);
  font-weight: var(--g-fw-bold, 700);
}
.sm-platform__sub {
  margin-top: 3px;
  color: var(--g-text-3, #8c8c8c);
  font-size: var(--g-fs-sm, 12px);
}
.sm-platform__warning {
  margin-bottom: 12px;
}
.sm-platform__loading {
  display: flex;
  min-height: 460px;
  align-items: center;
  justify-content: center;
}
.sm-platform__bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 16px;
  margin-top: 14px;
}
.sm-platform__bar-note {
  display: flex;
  align-items: center;
  gap: 6px;
  color: var(--g-text-3, #8c8c8c);
  font-size: var(--g-fs-sm, 12px);
}
.sm-platform__bar-note i {
  color: var(--g-primary, #535bf2);
}
@media (max-width: 720px) {
  .sm-platform__bar {
    align-items: stretch;
    flex-direction: column;
  }
  .sm-platform__bar :deep(.ant-space) {
    justify-content: flex-end;
  }
}
</style>
