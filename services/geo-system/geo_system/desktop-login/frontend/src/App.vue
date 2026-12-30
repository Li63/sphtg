<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import {
  desktop, type AccountView, type AuthView, type BrowserStatus, type DeviceSecurityView, type LoginSession,
  type InternalCapabilities, type MetricMonitorState, type OriginInspection, type PlatformManifest, type PublishAgentStatus, type SessionProgress,
} from './api'
import {
  filterAccounts, formatAiSourceLabels,
  isTerminalSessionStatus, pageCount, pageRows, requiresCandidateConfirmation, statusLabel,
} from './accountUtils'
import { autoFinalNotice, finalValidationNotice, manualFinalNotice, unknownFinalNotice } from './manualFinal'
import { deviceSecurityNotice } from './deviceSecurity'
import { restoreFailure, restoreNotice, type RestorePhase } from './restoreFeedback'
import { csdnContinuityNotice, publishStatusLabel, simulationCancelledNotice, simulationStep, targetDryRunCancelledNotice } from './simulationStatus'
import { createSessionPoller } from './sessionPoll'
import { snapshotLoginAttempt } from './loginAttempt'

type ActiveSession = LoginSession & {
  mode: 'create' | 'relogin' | 'open'
  account_id?: number
  account_name?: string
  is_public_pool?: boolean
}

const login = reactive({ email: '', password: '' })
const auth = ref<AuthView | null>(null)
const inspected = ref<OriginInspection | null>(null)
const browserState = ref<BrowserStatus | null>(null)
const browserChecking = ref(false)
const platforms = ref<PlatformManifest[]>([])
const accounts = ref<AccountView[]>([])
const viewKind = ref<'selfmedia' | 'metric'>('selfmedia')
const selectedPlatform = ref('')
const keyword = ref('')
const statusFilter = ref('')
const page = ref(1)
const selection = reactive({
  kind: 'selfmedia', platform_code: '', mode: 'create', target_account_id: 0,
  confirm_unverifiable_subject: false,
})
const loginDialog = ref(false)
const pendingOpen = ref<AccountView | null>(null)
const pendingDryRun = ref<AccountView | null>(null)
const pendingTargetDryRun = ref<AccountView | null>(null)
const pendingRename = ref<AccountView | null>(null)
const pendingDelete = ref<AccountView | null>(null)
const confirmPublicCandidate = ref(false)
const renameValue = ref('')
const targetArticleID = ref('')
const targetDeclareAI = ref(false)
const confirmStopPublish = ref(false)
const publishActionBusy = ref(false)
const active = ref<ActiveSession | null>(null)
const progress = ref<SessionProgress | null>(null)
const busy = ref(false)
const restorePhase = ref<RestorePhase>('')
const restoreElapsed = ref(0)
const deviceSecurity = ref<DeviceSecurityView>({ status: 'waiting_for_keychain' })
const securityReady = computed(() => deviceSecurity.value.status === 'ready')
const rowBusy = ref<number | null>(null)
const polling = ref(false)
const error = ref('')
const notice = ref('')
const publishAgent = ref<PublishAgentStatus | null>(null)
const metricMonitor = ref<MetricMonitorState | null>(null)
const metricActionBusy = ref(false)
const internalCapabilities = ref<InternalCapabilities>({ desktop_dry_run: false, target_article_dry_run: false, queue_publishing: false })
const localSimulation = computed(() => internalCapabilities.value.desktop_dry_run && !publishAgent.value?.batch_active && publishAgent.value?.record_id === 0)
const desktopDryRunPlatforms = new Set([
  'baijiahao', 'toutiao', 'zhihu', 'csdn', 'weixin_mp', 'xiaohongshu',
  'smzdm', 'qiehao', 'douyin', 'douyin_article', 'jianshu', 'sohu',
  'netease', 'bilibili', 'taojianghu', 'eastmoney', 'topnews', 'lieju', 'yidian', 'tonghuashun',
])
const canDryRunPlatform = (platformCode: string) =>
  desktopDryRunPlatforms.has(platformCode) &&
  (internalCapabilities.value.queue_publishing || platformCode === 'toutiao')
let timer: number | undefined
let publishTimer: number | undefined
let securityTimer: number | undefined
let restoreTimer: number | undefined
let restorePhaseStartedAt = 0
let restorePollPending = false

const kindPlatforms = computed(() => platforms.value.filter((item) => item.kind === viewKind.value))
const dialogPlatforms = computed(() => platforms.value.filter((item) => (
  item.kind === selection.kind && (selection.mode !== 'create' || item.can_create)
)))
const canCreateForView = computed(() => kindPlatforms.value.some((item) => item.can_create))
const selectedAccount = computed(() => accounts.value.find((item) => item.id === selection.target_account_id && item.kind === selection.kind))
const visibleAccounts = computed(() => filterAccounts(accounts.value, viewKind.value, selectedPlatform.value, statusFilter.value, keyword.value))
const totalPages = computed(() => pageCount(visibleAccounts.value.length))
const pagedAccounts = computed(() => pageRows(visibleAccounts.value, page.value))
const terminal = computed(() => isTerminalSessionStatus(progress.value?.server.status))
const confirmationRequired = computed(() => requiresCandidateConfirmation(progress.value?.server.status))
const activeIsOpen = computed(() => active.value?.mode === 'open')

function message(value: unknown): string {
  if (value instanceof Error) return value.message
  return String(value)
}

function clearMessages() {
  error.value = ''
  notice.value = ''
}

async function pollDeviceSecurity() {
  try {
    deviceSecurity.value = await desktop.deviceSecurityState()
    if (deviceSecurity.value.status !== 'waiting_for_keychain' && securityTimer !== undefined) {
      window.clearInterval(securityTimer)
      securityTimer = undefined
    }
  } catch {
    // The Wails bridge may still be initializing. Keep the visible waiting
    // state and let the next status poll read the native result.
  }
}

function platformName(code: string): string {
  return platforms.value.find((item) => item.platform_code === code)?.name || code
}

function platformCount(code: string): number {
  return accounts.value.filter((item) => item.kind === viewKind.value && (!code || item.platform_code === code)).length
}

function formatDate(value?: string): string {
  if (!value) return '—'
  const date = new Date(value)
  return Number.isNaN(date.getTime()) ? '—' : date.toLocaleString('zh-CN', { hour12: false })
}

function disabledReason(account: AccountView, action: 'open' | 'check' | 'relogin' | 'rename' | 'delete'): string {
  const allowed = { open: account.can_open, check: account.can_check, relogin: account.can_relogin, rename: account.can_rename, delete: account.can_delete }[action]
  if (!allowed) return account.disabled_reason || '当前账号没有此操作权限'
  return ''
}

async function submitLogin() {
  busy.value = true
  clearMessages()
  try {
    auth.value = await desktop.login({ ...login })
    login.password = ''
    await loadWorkspace()
  } catch (value) { error.value = message(value) } finally { busy.value = false }
}

async function inspectOrigin() {
  busy.value = true
  clearMessages()
  try { inspected.value = await desktop.inspectOrigin() }
  catch (value) { inspected.value = null; error.value = message(value) }
  finally { busy.value = false }
}

async function refreshBrowser() {
  browserChecking.value = true
  error.value = ''
  try { browserState.value = await desktop.browserStatus() }
  catch (value) { browserState.value = null; error.value = message(value) }
  finally { browserChecking.value = false }
}

async function downloadChrome() {
  error.value = ''
  try { await desktop.openChromeDownload() } catch (value) { error.value = message(value) }
}

async function restore() {
  if (busy.value) return
  busy.value = true
  clearMessages()
  setRestorePhase('reading_session')
  restoreTimer = window.setInterval(() => { void pollRestoreProgress() }, 1000)
  try {
    auth.value = await desktop.restore()
    setRestorePhase('loading_accounts')
    await loadWorkspace()
  } catch {
    if (restorePhase.value !== 'loading_accounts') {
      try { setRestorePhase((await desktop.restoreProgress()).stage) }
      catch { /* Keep the last fixed phase if the bridge is unavailable. */ }
    }
    error.value = restoreFailure(restorePhase.value)
  } finally {
    if (restoreTimer !== undefined) window.clearInterval(restoreTimer)
    restoreTimer = undefined
    setRestorePhase('')
    busy.value = false
  }
}

function setRestorePhase(phase: RestorePhase) {
  if (restorePhase.value === phase) return
  restorePhase.value = phase
  restorePhaseStartedAt = Date.now()
  restoreElapsed.value = 0
}

async function pollRestoreProgress() {
  if (restorePhase.value === '' || restorePollPending) return
  restoreElapsed.value = Math.floor((Date.now() - restorePhaseStartedAt) / 1000)
  if (restorePhase.value === 'loading_accounts') return
  restorePollPending = true
  try {
    const stage = (await desktop.restoreProgress()).stage
    if (stage && canUpdateNativeRestoreStage()) setRestorePhase(stage)
  } catch { /* A bridge status read must not interrupt the restore call. */ }
  finally { restorePollPending = false }
}

function canUpdateNativeRestoreStage(): boolean {
  return restorePhase.value !== '' && restorePhase.value !== 'loading_accounts'
}

async function loadWorkspace() {
  const [platformRows, selfmediaAccounts, metricAccounts, capabilities] = await Promise.all([
    desktop.platforms(), desktop.accounts('selfmedia'), desktop.accounts('metric'), desktop.internalCapabilities(),
  ])
  platforms.value = platformRows
  accounts.value = [...selfmediaAccounts, ...metricAccounts]
  internalCapabilities.value = capabilities
  if (selectedPlatform.value && !kindPlatforms.value.some((item) => item.platform_code === selectedPlatform.value)) selectedPlatform.value = ''
  await resumePendingSession()
  startPublishPolling()
}

function startPublishPolling() {
  if (publishTimer !== undefined) return
  void pollPublishAgent()
  publishTimer = window.setInterval(() => void pollPublishAgent(), 1500)
}

function stopPublishPolling() {
  if (publishTimer !== undefined) {
    window.clearInterval(publishTimer)
    publishTimer = undefined
  }
}

async function pollPublishAgent() {
  if (!auth.value?.authenticated) return
  try { publishAgent.value = await desktop.publishAgentStatus() }
  catch { /* 企业端短暂离线由协调器状态展示，不覆盖账号操作错误。 */ }
  try { metricMonitor.value = await desktop.getMetricMonitorState() }
  catch { /* 旧版后端未挂载监测协调器时静默忽略 */ }
}

function metricStatusLabel(status?: MetricMonitorState['status']): string {
  switch (status) {
    case 'polling': return '等待监测任务'
    case 'asking': return '正在执行监测'
    case 'waiting_human': return '请处理浏览器验证'
    case 'error': return '监测异常'
    default: return '未启动'
  }
}

async function startMetricMonitor() {
  metricActionBusy.value = true
  clearMessages()
  try { metricMonitor.value = await desktop.startMetricMonitor() }
  catch (value) { error.value = message(value) }
  finally { metricActionBusy.value = false }
}

async function stopMetricMonitor() {
  metricActionBusy.value = true
  clearMessages()
  try { metricMonitor.value = await desktop.stopMetricMonitor() }
  catch (value) { error.value = message(value) }
  finally { metricActionBusy.value = false }
}

async function pausePublishAgent() {
  clearMessages()
  try { await desktop.pausePublishAgent(); await pollPublishAgent() }
  catch (value) { error.value = message(value) }
}

async function startPublishBatch() {
  publishActionBusy.value = true
  clearMessages()
  try { await desktop.startPublishBatch(); await pollPublishAgent() }
  catch (value) { error.value = message(value) }
  finally { publishActionBusy.value = false }
}

async function resumePublishAgent() {
  clearMessages()
  try { await desktop.resumePublishAgent(); await pollPublishAgent() }
  catch (value) { error.value = message(value) }
}

function requestCancelPublishAgent() {
  confirmStopPublish.value = true
}

async function cancelPublishAgent() {
  confirmStopPublish.value = false
  clearMessages()
  publishActionBusy.value = true
  try { await desktop.stopPublishBatch(); await pollPublishAgent() }
  catch (value) { error.value = message(value) }
  finally { publishActionBusy.value = false }
}

async function cancelInternalDryRun() {
  publishActionBusy.value = true
  clearMessages()
  try { await desktop.cancelPublishAgent(); await pollPublishAgent() }
  catch (value) { error.value = message(value) }
  finally { publishActionBusy.value = false }
}

function controlModeLabel(value?: string): string {
  return ({
    agent: 'Agent 控制',
    human_active: '人工操作中，Agent 已暂停',
    resume_validating: '正在校验恢复位置',
    paused: '已暂停',
    manual_final_waiting: '等待人工最终按钮',
    final_submitting: '最终提交中',
  } as Record<string, string>)[value || ''] || 'Agent 控制'
}

async function resumePendingSession() {
  if (active.value) return
  const pending = await desktop.pendingSession()
  if (!pending) return
  active.value = {
    ...pending,
    account_id: pending.target_account_id || undefined,
    account_name: pending.account_name || undefined,
    is_public_pool: pending.is_public_pool,
  }
  progress.value = {
    server: {
      id: pending.id,
      status: pending.status,
      expires_at: pending.expires_at,
    },
    local: {
      status: 'completed',
      phase: '登录数据已安全保存，等待人工确认',
      loggedIn: true,
    },
    uploaded: true,
  }
  if (pending.status === 'confirmation_required' || terminal.value) stopPolling()
  else startPolling()
}

async function refreshWorkspace() {
  busy.value = true
  clearMessages()
  try { await loadWorkspace(); notice.value = '账号列表已从企业端刷新' }
  catch (value) { error.value = message(value) }
  finally { busy.value = false }
}

function openLoginDialog(mode: 'create' | 'relogin', account?: AccountView) {
  clearMessages()
  selection.kind = account?.kind || viewKind.value
  selection.mode = mode
  const selectedCreatePlatform = dialogPlatforms.value.find((item) => item.platform_code === selectedPlatform.value)
  selection.platform_code = account?.platform_code || selectedCreatePlatform?.platform_code || dialogPlatforms.value[0]?.platform_code || ''
  selection.target_account_id = account?.id || 0
  selection.confirm_unverifiable_subject = false
  loginDialog.value = true
}

function closeLoginDialog() {
  if (!busy.value) loginDialog.value = false
}

async function startLogin() {
  if (busy.value) return
  busy.value = true
  clearMessages()
  progress.value = null
  try {
    const attempt = snapshotLoginAttempt(selection, selectedAccount.value)
    const session = await desktop.beginLogin(attempt.request)
    active.value = {
      ...session,
      mode: attempt.request.mode as 'create' | 'relogin',
      account_id: attempt.request.target_account_id || undefined,
      account_name: attempt.accountName,
      is_public_pool: attempt.isPublicPool,
    }
    loginDialog.value = false
    startPolling()
  } catch (value) { error.value = message(value) } finally { busy.value = false }
}

function requestOpen(account: AccountView) { clearMessages(); pendingOpen.value = account }

async function confirmOpen() {
  const account = pendingOpen.value
  if (!account) return
  busy.value = true
  clearMessages()
  progress.value = null
  try {
    const session = await desktop.openPlatform({ kind: account.kind, account_id: account.id })
    active.value = { ...session, mode: 'open', account_name: account.account_name, is_public_pool: account.is_public_pool }
    pendingOpen.value = null
    startPolling()
  } catch (value) { error.value = message(value) } finally { busy.value = false }
}

async function checkAccount(account: AccountView) {
  rowBusy.value = account.id
  clearMessages()
  try {
    const updated = await desktop.checkAccount({ kind: account.kind, account_id: account.id })
    replaceAccount(updated)
    notice.value = `${account.account_name} 检测完成：${statusLabel(updated.status)}`
    if (account.platform_code === 'baijiahao' && updated.status === 'healthy') {
      notice.value += updated.observed_author_name
        ? `；平台当前作者：${updated.observed_author_name}（仅供核对，尚未绑定）`
        : `；平台作者未读到（${({
            login_rejected: '资料接口要求重新登录',
            business_rejected: '资料接口业务拒绝',
            http_rejected: '资料接口网络拒绝',
            invalid_response: '资料接口响应无效',
            missing_name: '资料接口未返回作者字段',
            request_error: '资料接口请求失败',
            page_error: '检测期间页面发生切换',
          } as Record<string, string>)[updated.author_probe_state || ''] || '原因未确认'}），暂不能核对账号绑定`
    }
  } catch (value) { error.value = message(value) } finally { rowBusy.value = null }
}

function requestInternalDryRun(account: AccountView) {
  clearMessages()
  pendingDryRun.value = account
}

async function runInternalDryRun() {
  const account = pendingDryRun.value
  if (!account) return
  pendingDryRun.value = null
  rowBusy.value = account.id
  clearMessages()
  try {
    const result = await desktop.runInternalDesktopDryRun({ kind: account.kind, account_id: account.id })
    if (result.status === 'cancelled') {
      notice.value = `${platformName(result.platform_code)}账号：${simulationCancelledNotice(result.status)}`
      return
    }
    const humanCheck = result.human_activity
      ? `检测到 ${result.human_event_type || '人工'} 输入，${result.parallel_human ? 'Agent 保持并行执行' : '因页面身份变化已暂停'}`
      : '本次未检测到人工操作'
    notice.value = `${platformName(result.platform_code)}模拟任务已安全完成：最高进度 ${result.max_progress}%，已观察到打开平台编辑器；${humanCheck}；未进入最终提交检查点。线上任务未领取、未变更。`
  } catch (value) { error.value = message(value) } finally { rowBusy.value = null }
}

function requestTargetArticleDryRun(account: AccountView) {
  clearMessages()
  targetArticleID.value = ''
  targetDeclareAI.value = false
  pendingTargetDryRun.value = account
}

async function runTargetArticleDryRun() {
  const account = pendingTargetDryRun.value
  const articleID = Number(String(targetArticleID.value).trim())
  if (!account) return
  if (!Number.isSafeInteger(articleID) || articleID <= 0) {
    error.value = '请输入有效的目标文章 ID'
    return
  }
  pendingTargetDryRun.value = null
  rowBusy.value = account.id
  clearMessages()
  try {
    const result = await desktop.runTargetArticleDryRun({ account_id: account.id, article_id: articleID, declare_ai_generated: targetDeclareAI.value })
    if (result.status === 'cancelled') {
      notice.value = targetDryRunCancelledNotice(result)
      return
    }
    notice.value = `${platformName(result.platform_code)}目标文章 ${result.article_id} dry-run 已通过：编辑器就绪、无最终提交检查点。证据运行 ID：${result.run_id}。${csdnContinuityNotice(result.platform_code, result.csdn_continuity_diagnostic)}`
  } catch (value) { error.value = message(value) } finally { rowBusy.value = null }
}

function renameAccount(account: AccountView) {
  renameValue.value = account.account_name
  pendingRename.value = account
}

async function submitRename() {
  const account = pendingRename.value
  if (!account || !renameValue.value.trim() || renameValue.value.trim() === account.account_name) return
  rowBusy.value = account.id
  clearMessages()
  try {
    const updated = await desktop.renameAccount({ kind: account.kind, account_id: account.id, account_name: renameValue.value.trim() })
    replaceAccount(updated)
    pendingRename.value = null
    notice.value = '账号名称已更新'
  } catch (reason) { error.value = message(reason) } finally { rowBusy.value = null }
}

function requestDelete(account: AccountView) {
  clearMessages()
  pendingDelete.value = account
}

function closeDeleteDialog() {
  if (pendingDelete.value && rowBusy.value === pendingDelete.value.id) return
  pendingDelete.value = null
}

async function confirmDelete() {
  const account = pendingDelete.value
  if (!account || rowBusy.value === account.id) return
  rowBusy.value = account.id
  clearMessages()
  try {
    await desktop.deleteAccount({ kind: account.kind, account_id: account.id })
    accounts.value = accounts.value.filter((item) => !(item.id === account.id && item.kind === account.kind))
    page.value = Math.min(page.value, totalPages.value)
    pendingDelete.value = null
    notice.value = '账号已从企业端删除'
  } catch (value) { error.value = message(value) } finally { rowBusy.value = null }
}

function replaceAccount(updated: AccountView) {
  const index = accounts.value.findIndex((item) => item.id === updated.id && item.kind === updated.kind)
  if (index >= 0) accounts.value.splice(index, 1, updated)
}

function startPolling() {
  stopPolling()
  void poll()
  timer = window.setInterval(() => void poll(), 1800)
}

function stopPolling() {
  if (timer !== undefined) { window.clearInterval(timer); timer = undefined }
  loginPoller.invalidate()
  polling.value = false
}

const loginPoller = createSessionPoller<SessionProgress>(
  () => active.value?.id,
  (sessionID) => {
    polling.value = true
    return desktop.pollSession(sessionID)
  },
  async (result) => {
    progress.value = result
    if (confirmationRequired.value) {
      stopPolling()
    } else if (terminal.value) {
      stopPolling()
      if (result.server.status === 'success') await loadWorkspace()
    }
  },
  (value) => { error.value = message(value); stopPolling() },
  () => { polling.value = false },
)

function poll(): Promise<void> { return loginPoller.poll() }

async function confirmCandidate() {
  if (!active.value || !confirmationRequired.value || busy.value) return
  if (active.value.is_public_pool) {
    clearMessages()
    confirmPublicCandidate.value = true
    return
  }
  await submitCandidateConfirmation()
}

function closePublicCandidateDialog() {
  if (!busy.value) confirmPublicCandidate.value = false
}

async function submitCandidateConfirmation() {
  if (!active.value || !confirmationRequired.value || busy.value) return
  confirmPublicCandidate.value = false
  busy.value = true
  clearMessages()
  try {
    progress.value = await desktop.confirmCandidate(active.value.id)
    if (progress.value.server.status === 'success') {
      notice.value = active.value.is_public_pool ? '公共账号登录态已更新，并对所有企业生效' : '登录态已按您的人工确认保存'
      await loadWorkspace()
    } else if (!terminal.value && !confirmationRequired.value) {
      startPolling()
    }
  } catch (value) { error.value = message(value) }
  finally { busy.value = false }
}

async function confirmLogin() {
  if (!active.value || busy.value) return
  const sessionID = active.value.id
  busy.value = true
  clearMessages()
  try { await desktop.confirmLogin(sessionID); if (active.value?.id === sessionID && !terminal.value) await poll() }
  catch (value) { error.value = message(value) }
  finally { busy.value = false }
}

async function saveOpen() {
  if (!active.value || !activeIsOpen.value || busy.value) return
  busy.value = true
  clearMessages()
  try {
    progress.value = await desktop.saveOpenSession(active.value.id)
    notice.value = '本地登录态已验活并提交，正在安全保存'
    startPolling()
  } catch (value) { error.value = message(value) } finally { busy.value = false }
}

async function cancelSession() {
  if (!active.value) return
  const wasOpen = activeIsOpen.value
  const abandonedCandidate = confirmationRequired.value
  stopPolling()
  clearMessages()
  try {
    await desktop.cancelLogin(active.value.id)
    if (wasOpen) notice.value = '平台窗口已关闭，本地修改未保存'
    else if (abandonedCandidate) notice.value = '候选登录数据已放弃，原账号登录态未变更'
  }
  catch (value) { error.value = message(value) }
  finally { active.value = null; progress.value = null; confirmPublicCandidate.value = false }
}

async function returnToAccounts() {
  stopPolling()
  active.value = null
  progress.value = null
  confirmPublicCandidate.value = false
  await refreshWorkspace()
}

async function logout() {
  stopPolling()
  await desktop.logout()
  stopPublishPolling()
  publishAgent.value = null
  metricMonitor.value = null
  auth.value = null
  active.value = null
  progress.value = null
  pendingDelete.value = null
  confirmPublicCandidate.value = false
  platforms.value = []
  accounts.value = []
}

watch([viewKind, selectedPlatform, statusFilter, keyword], () => { page.value = 1 })
watch(() => selection.kind, () => {
  if (!dialogPlatforms.value.some((item) => item.platform_code === selection.platform_code)) selection.platform_code = dialogPlatforms.value[0]?.platform_code || ''
  if (selection.mode !== 'relogin') selection.target_account_id = 0
  selection.confirm_unverifiable_subject = false
})

onBeforeUnmount(() => { stopPolling(); stopPublishPolling(); if (securityTimer !== undefined) window.clearInterval(securityTimer); if (restoreTimer !== undefined) window.clearInterval(restoreTimer) })
onMounted(() => {
  void inspectOrigin()
  void refreshBrowser()
  securityTimer = window.setInterval(() => { void pollDeviceSecurity() }, 1000)
  void pollDeviceSecurity()
})
</script>

<template>
  <main class="shell">
    <header class="topbar">
      <div><p class="eyebrow">GEO SYSTEM</p><h1>媒体矩阵</h1></div>
      <div class="top-actions">
        <span v-if="auth?.authenticated" class="user-chip">{{ auth.user.display_name || auth.user.email }}</span>
        <span v-if="auth?.authenticated" :class="['browser-chip', { missing: !browserState?.available }]">{{ browserState?.available ? 'Chrome 已就绪' : '未检测到 Chrome' }}</span>
        <button v-if="auth?.authenticated" class="ghost" @click="logout">退出登录</button>
        <button class="ghost danger" @click="desktop.quit">关闭客户端</button>
      </div>
    </header>

    <p v-if="error" class="alert global-message">{{ error }}</p>
    <p v-if="notice" class="success global-message">{{ notice }}</p>
    <p v-if="restorePhase" class="open-warning global-message" role="status">{{ restoreNotice(restorePhase, restoreElapsed) }}</p>

    <section v-if="!auth?.authenticated" class="card login-card">
      <div class="section-heading"><span class="step">1</span><div><h2>连接企业账号</h2><p>企业入口由客户端预设。密码只用于本次认证，不会保存到磁盘。</p></div></div>
      <p v-if="!securityReady" class="open-warning" role="status">{{ deviceSecurityNotice(deviceSecurity.status) }}</p>
      <form @submit.prevent="submitLogin">
        <div class="origin-confirm"><span>系统预设企业入口</span><strong>{{ inspected?.brand_name || '来客GEO系统' }} · {{ inspected?.host || 'geo.shanxiqilaike.com' }}</strong><small>{{ inspected?.login_url || 'https://geo.shanxiqilaike.com/portal/login' }}</small></div>
        <label>邮箱<input v-model.trim="login.email" type="email" autocomplete="username" required /></label>
        <label>密码<input v-model="login.password" type="password" autocomplete="current-password" required /></label>
        <div class="button-row"><button class="primary" type="submit" :disabled="busy || !securityReady">{{ busy && !restorePhase ? '正在登录…' : '登录' }}</button><button class="secondary" type="button" :disabled="busy || !securityReady" @click="restore">{{ restorePhase ? '正在恢复…' : '恢复本机设备会话' }}</button></div>
      </form>
    </section>

    <template v-else>
    <section :class="['agent-strip', { active: publishAgent?.active, human: publishAgent?.control_mode === 'human_active' || publishAgent?.control_mode === 'manual_final_waiting' }]">
      <div>
        <span class="agent-kicker">桌面发布主 Agent</span>
        <strong>{{ publishStatusLabel(publishAgent?.status, localSimulation, publishAgent?.control_mode) }}</strong>
        <small>{{ !internalCapabilities.queue_publishing ? '验收模拟包：正式发布队列已关闭，仅可运行模拟任务' : (publishAgent?.current_step || '正在等待线上发起的桌面发布任务') }}</small>
        <small v-if="!internalCapabilities.queue_publishing && simulationStep(publishAgent, localSimulation)">{{ simulationStep(publishAgent, localSimulation) }}</small>
        <p v-if="unknownFinalNotice(publishAgent)" class="open-warning">{{ unknownFinalNotice(publishAgent) }}</p>
        <p v-if="finalValidationNotice(publishAgent)" class="open-warning" role="status">{{ finalValidationNotice(publishAgent) }}</p>
        <p v-if="manualFinalNotice(publishAgent)" class="open-warning">{{ manualFinalNotice(publishAgent) }}</p>
        <p v-else-if="autoFinalNotice(publishAgent)" class="open-warning">{{ autoFinalNotice(publishAgent) }}</p>
        <small v-else-if="internalCapabilities.queue_publishing && !publishAgent?.batch_active">点击一次“开始发布”，本轮会逐条领取并自动提交符合门禁的任务；遇到不确定结果不会重试。</small>
      </div>
      <div class="agent-metrics">
        <span>{{ controlModeLabel(publishAgent?.control_mode) }}</span>
        <span v-if="publishAgent?.active && publishAgent.final_submit_mode">{{ publishAgent.final_submit_mode === 'auto_final' ? '本条：自动最终提交' : '本条：人工最终点击' }}</span>
        <span v-if="publishAgent?.current_agent">{{ publishAgent.current_agent }}</span>
        <span v-if="publishAgent?.active">任务 #{{ publishAgent.record_id }} · {{ publishAgent.progress_percent }}%</span>
        <span v-if="publishAgent?.batch_processed">本轮 {{ publishAgent.batch_processed }} 条 · 成功 {{ publishAgent.batch_succeeded }} · 失败 {{ publishAgent.batch_failed }} · 待核验 {{ publishAgent.batch_unknown }}</span>
      </div>
      <div class="agent-controls">
        <button v-if="internalCapabilities.queue_publishing && !publishAgent?.batch_active" class="primary" type="button" :disabled="publishActionBusy || !publishAgent?.can_start" @click="startPublishBatch">{{ publishActionBusy ? '正在启动…' : '开始发布' }}</button>
        <button v-if="publishAgent?.active && publishAgent.control_mode === 'agent'" class="ghost" type="button" @click="pausePublishAgent">暂停 Agent</button>
        <button v-if="publishAgent?.active && publishAgent.control_mode === 'paused'" class="ghost" type="button" @click="resumePublishAgent">校验并恢复</button>
        <button v-if="internalCapabilities.desktop_dry_run && publishAgent?.active && !publishAgent.batch_active && publishAgent.record_id === 0" class="ghost danger" type="button" :disabled="publishActionBusy" @click="cancelInternalDryRun">停止模拟</button>
        <button v-if="publishAgent?.batch_active" class="ghost danger" type="button" :disabled="publishActionBusy" @click="requestCancelPublishAgent">停止本轮</button>
      </div>
      <p v-if="publishAgent?.last_error">{{ publishAgent.last_error }}</p>
    </section>
    <section v-if="!active" class="agent-bar card">
      <div class="agent-meta">
        <strong>AI 自动监测</strong>
        <span :class="['status-badge', metricMonitor?.running ? (metricMonitor.status === 'waiting_human' ? 'expired' : 'healthy') : 'unknown']">{{ metricStatusLabel(metricMonitor?.status) }}</span>
        <span v-if="metricMonitor?.current_task_name">{{ metricMonitor.current_task_name }} · {{ platformName(metricMonitor.current_platform || '') }}</span>
        <span v-if="metricMonitor?.current_question">{{ metricMonitor.current_question }}</span>
        <span v-if="(metricMonitor?.completed_count || 0) > 0 || (metricMonitor?.failed_count || 0) > 0">已完成 {{ metricMonitor?.completed_count || 0 }} 条 · 失败 {{ metricMonitor?.failed_count || 0 }} 条</span>
        <span v-else-if="!metricMonitor?.running">开启后将自动领取本企业待测任务，并在本地浏览器提问后回传服务器评分</span>
      </div>
      <div class="agent-controls">
        <button v-if="!metricMonitor?.running" class="primary" type="button" :disabled="metricActionBusy || !browserState?.available" @click="startMetricMonitor">{{ metricActionBusy ? '正在启动…' : '开启自动监测' }}</button>
        <button v-else class="ghost danger" type="button" :disabled="metricActionBusy" @click="stopMetricMonitor">{{ metricActionBusy ? '正在停止…' : '停止监测' }}</button>
      </div>
      <p v-if="metricMonitor?.hint">{{ metricMonitor.hint }}</p>
      <p v-if="metricMonitor?.last_error" class="alert">{{ metricMonitor.last_error }}</p>
    </section>
      <section v-if="!active" class="workspace card">
        <div class="workspace-head">
          <div><h2>账号管理</h2><p>账号与有效状态来自企业端；刷新列表不会自动检测全部账号。</p></div>
          <div class="button-row">
            <button v-if="!browserState?.available" class="secondary" @click="downloadChrome">下载 Chrome</button>
            <button class="secondary" :disabled="browserChecking || busy" @click="refreshBrowser">{{ browserChecking ? '检测中…' : '检测 Chrome' }}</button>
            <button class="secondary" :disabled="busy" @click="refreshWorkspace">{{ busy ? '刷新中…' : '刷新列表' }}</button>
            <button class="primary" :disabled="busy || !browserState?.available || !canCreateForView" :title="canCreateForView ? '' : '当前类型没有可新建登录的平台'" @click="openLoginDialog('create')">＋ 新增账号</button>
          </div>
        </div>

        <div v-if="!browserState?.available" class="browser-missing inline-warning"><div><strong>未检测到 Google Chrome，请先下载安装</strong><p>打开平台、新增账号和重新登录需要系统 Chrome Stable。</p></div></div>

        <div class="kind-tabs main-tabs"><button :class="{ active: viewKind === 'selfmedia' }" @click="viewKind = 'selfmedia'; selectedPlatform = ''">自媒体账号</button><button :class="{ active: viewKind === 'metric' }" @click="viewKind = 'metric'; selectedPlatform = ''">AI 账号</button></div>

        <div class="management-layout">
          <aside class="platform-sidebar">
            <h3>授权平台</h3>
            <button :class="{ active: selectedPlatform === '' }" @click="selectedPlatform = ''"><span>全部平台</span><em>{{ platformCount('') }}</em></button>
            <button v-for="item in kindPlatforms" :key="`${item.kind}-${item.platform_code}`" :class="{ active: selectedPlatform === item.platform_code }" @click="selectedPlatform = item.platform_code"><span class="platform-dot">{{ item.name.slice(0, 1) }}</span><span>{{ item.name }}</span><em>{{ platformCount(item.platform_code) }}</em></button>
          </aside>

          <div class="account-content">
            <div class="filters"><input v-model.trim="keyword" type="search" placeholder="搜索账号昵称" /><select v-model="statusFilter"><option value="">全部状态</option><option value="healthy">有效</option><option value="expired">登录失效</option><option value="banned">账号异常</option><option value="unknown">尚未检测</option></select><span>共 {{ visibleAccounts.length }} 个账号</span></div>
            <div class="table-wrap">
              <table :class="['account-table', { 'selfmedia-table': viewKind === 'selfmedia' }]">
                <thead><tr><th class="account-name-head">账号名称</th><th class="platform-head">平台</th><th v-if="viewKind === 'selfmedia'" class="ai-source-head">AI 信源</th><th class="status-head">授权状态</th><th class="date-head">最后检测</th><th class="date-head">创建时间</th><th class="actions-head">操作</th></tr></thead>
                <tbody>
                  <tr v-for="account in pagedAccounts" :key="`${account.kind}-${account.id}`">
                    <td><strong>{{ account.account_name }}</strong><small v-if="account.is_public_pool" class="public-badge">公共账号</small></td><td>{{ platformName(account.platform_code) }}</td>
                    <td v-if="viewKind === 'selfmedia'" class="ai-source-cell">{{ formatAiSourceLabels(account.platform_code) }}</td>
                    <td><span :class="['status-badge', account.status || 'unknown']">{{ statusLabel(account.status) }}</span></td>
                    <td>{{ formatDate(account.last_check_at) }}</td><td>{{ formatDate(account.created_at) }}</td>
                    <td class="row-actions">
                      <button class="link primary-link" :disabled="rowBusy === account.id || !account.can_open || !browserState?.available" :title="disabledReason(account, 'open')" @click="requestOpen(account)">打开平台</button>
                      <button v-if="internalCapabilities.desktop_dry_run && account.kind === 'selfmedia' && canDryRunPlatform(account.platform_code)" class="link" :disabled="rowBusy === account.id || !account.can_open || !browserState?.available" @click="requestInternalDryRun(account)">{{ rowBusy === account.id ? '联调中…' : '模拟任务' }}</button>
                      <button v-if="internalCapabilities.target_article_dry_run && account.kind === 'selfmedia' && canDryRunPlatform(account.platform_code)" class="link" :disabled="rowBusy === account.id || !account.can_open || !browserState?.available" @click="requestTargetArticleDryRun(account)">目标文章联调</button>
                      <button class="link" :disabled="rowBusy === account.id || !account.can_check" :title="disabledReason(account, 'check')" @click="checkAccount(account)">{{ rowBusy === account.id ? '处理中…' : '检测' }}</button>
                      <button class="link" :disabled="rowBusy === account.id || !account.can_relogin || !browserState?.available" :title="disabledReason(account, 'relogin')" @click="openLoginDialog('relogin', account)">{{ account.status === 'expired' ? '恢复原账号' : '重登' }}</button>
                      <button class="link" :disabled="rowBusy === account.id || !account.can_rename" :title="disabledReason(account, 'rename')" @click="renameAccount(account)">改名</button>
                      <button class="link delete-link" :disabled="rowBusy === account.id || !account.can_delete" :title="disabledReason(account, 'delete')" @click="requestDelete(account)">删除</button>
                    </td>
                  </tr>
                  <tr v-if="pagedAccounts.length === 0"><td :colspan="viewKind === 'selfmedia' ? 7 : 6" class="empty">暂无符合条件的账号</td></tr>
                </tbody>
              </table>
            </div>
            <div class="pagination"><button :disabled="page <= 1" @click="page--">上一页</button><span>第 {{ page }} / {{ totalPages }} 页</span><button :disabled="page >= totalPages" @click="page++">下一页</button></div>
          </div>
        </div>
      </section>

      <section v-else class="card progress-card">
        <div class="section-heading"><span class="step">{{ activeIsOpen ? '开' : '登' }}</span><div><h2>{{ activeIsOpen ? `${active.account_name || active.manifest.name} · 打开平台` : active.mode === 'relogin' ? `${active.manifest.name} · 恢复原账号 #${active.account_id}` : `${active.manifest.name} 登录` }}</h2><p v-if="activeIsOpen">平台已在独立 Chrome 窗口打开。软件不会自动发布内容或发送 AI 消息。</p><p v-else-if="active.mode === 'relogin'">请在独立 Chrome 登录原账号「{{ active.account_name || `#${active.account_id}` }}」。若看到不同账号，请取消会话；新增账号请返回账号列表另行操作。</p><p v-else>请在独立 Chrome 窗口完成登录；软件会自动识别、同步登录态并关闭窗口。</p></div></div>
        <div v-if="activeIsOpen && !progress?.uploaded" class="open-warning">平台网页仅通过本机 Chrome 和本机网络访问；GEO 服务端不会代为访问第三方平台。</div>
        <div v-if="activeIsOpen && active.is_public_pool && !progress?.uploaded" class="public-warning"><strong>正在操作公共账号</strong><p>平台内的操作会立即生效；如保存新登录态，将对所有使用该公共账号的企业生效。</p></div>
        <div class="status-panel"><div><span>本地阶段</span><strong>{{ progress?.local.phase || progress?.local.status || '正在启动 Chrome' }}</strong></div><div><span>服务端状态</span><strong>{{ progress?.server.status || active.status }}</strong></div><div><span>登录态</span><strong>{{ confirmationRequired ? '候选登录态已暂存，原账号未变更' : (progress?.uploaded ? '已通过本机验活，正在保存' : (activeIsOpen ? '尚未保存' : '尚未上传')) }}</strong></div></div>
        <p v-if="progress?.local.note" class="alert">{{ progress.local.note }}</p><p v-if="progress?.server.error_message && !confirmationRequired" class="alert">{{ progress.server.error_message }}</p><div v-if="confirmationRequired" class="confirmation-warning"><strong>{{ active.manifest.platform_code === 'baijiahao' ? '请核对百家号当前作者后再保存' : '本机验活已完成，但登录态尚未保存' }}</strong><p>{{ progress?.server.error_message || '登录态保存需要人工确认。' }} 如您刚才在 Chrome 中已明确看到账号和可用页面，可人工确认保存；否则请放弃本次数据。</p><p v-if="active.mode === 'relogin'">请再次核对平台作者确实属于原账号 #{{ active.account_id }}「{{ active.account_name }}」。其他账号只能通过“新增账号”保存。</p><p v-if="active.is_public_pool" class="public-confirm-copy">这是公共账号：人工确认后会替换全局共享登录态。</p></div><p v-if="progress?.server.status === 'action_required'" class="alert">桌面同步未生效，原账号登录态保持不变。</p><p v-if="progress?.server.status === 'success'" class="success">登录态已同步完成。</p>
        <div class="button-row">
          <template v-if="confirmationRequired"><button class="primary" :disabled="busy" @click="confirmCandidate">{{ busy ? '正在保存…' : (active.is_public_pool ? '确认并更新公共登录态' : (active.mode === 'relogin' ? '确认是原账号并保存' : '确认登录可用并保存')) }}</button><button class="danger-button" :disabled="busy" @click="cancelSession">放弃本次登录数据</button></template>
          <template v-else-if="activeIsOpen && !terminal"><button class="primary" :disabled="busy || !!progress?.uploaded" @click="saveOpen">{{ busy ? '正在保存…' : (active.is_public_pool ? '保存公共登录态并关闭' : '保存登录态并关闭') }}</button><button class="secondary" :disabled="busy || !!progress?.uploaded" @click="cancelSession">直接关闭</button></template>
          <template v-else-if="!activeIsOpen && !terminal"><button v-if="!progress?.uploaded && !progress?.local.loggedIn" class="secondary" :disabled="busy" @click="confirmLogin">{{ busy ? '正在确认…' : '未自动识别？手动确认' }}</button><button class="danger-button" @click="cancelSession">取消会话</button></template>
          <button v-if="terminal && !activeIsOpen && active.manifest.platform_code === 'sohu' && progress?.server.status !== 'success' && !confirmationRequired" class="danger-button" @click="cancelSession">结束排查并关闭搜狐窗口</button>
          <button v-else-if="terminal" class="primary" @click="returnToAccounts">返回账号管理</button>
        </div>
      </section>
    </template>

    <div v-if="loginDialog" class="modal-backdrop" @click.self="closeLoginDialog">
      <section class="modal-card">
        <div class="modal-head"><div><h2>{{ selection.mode === 'create' ? '新增账号' : '恢复原账号登录' }}</h2><p>将使用独立临时 Chrome 窗口，不读取日常浏览器配置。</p></div><button class="modal-close" :disabled="busy" @click="closeLoginDialog">×</button></div>
        <p v-if="error" class="alert modal-alert">{{ error }}</p>
        <div class="form-grid">
          <label>账号类型<select v-model="selection.kind" :disabled="selection.mode === 'relogin'"><option value="selfmedia">自媒体账号</option><option value="metric">AI 账号</option></select></label>
          <label>平台<select v-model="selection.platform_code" :disabled="selection.mode === 'relogin'"><option v-for="item in dialogPlatforms" :key="`${item.kind}-${item.platform_code}`" :value="item.platform_code">{{ item.name }}</option></select><small v-if="selection.kind === 'selfmedia'" class="ai-source-helper">AI 信源：{{ formatAiSourceLabels(selection.platform_code, '暂无明确映射') }}</small></label>
          <label v-if="selection.mode === 'relogin'" class="full">待恢复的原账号<input :value="selectedAccount ? `#${selectedAccount.id} ${selectedAccount.account_name}` : ''" disabled /></label>
          <p v-if="selection.mode === 'relogin'" class="full open-warning">这会更新上方原账号的登录态。请只登录同一平台账号；若打算换账号测试，请取消并使用“新增账号”。</p>
          <div v-if="selection.mode === 'relogin' && selectedAccount?.is_public_pool" class="full public-warning"><strong>公共账号写回提示</strong><p>重新登录后，若本机验活成功或您人工确认，新登录态会替换全局共享凭据，并对所有使用该账号的企业生效。</p></div>
          <label v-if="selection.mode === 'relogin' && selectedAccount?.requires_subject_confirmation" class="full warning-confirm"><input v-model="selection.confirm_unverifiable_subject" type="checkbox" :disabled="busy" />我将登录原账号，并理解登录错账号可能替换现有登录态；实际作者会在登录完成后再次核对。</label>
          <p v-if="busy && selection.mode === 'create'" class="full route-allocation">正在准备安全登录窗口，请稍候…</p>
        </div>
        <div class="modal-actions"><button class="secondary" :disabled="busy" @click="closeLoginDialog">取消</button><button class="primary" :disabled="busy || !browserState?.available || !selection.platform_code || (selection.mode === 'relogin' && selectedAccount?.requires_subject_confirmation && !selection.confirm_unverifiable_subject)" @click="startLogin">{{ busy ? '正在打开…' : '打开安全登录窗口' }}</button></div>
      </section>
    </div>

    <div v-if="pendingOpen" class="modal-backdrop" @click.self="pendingOpen = null">
      <section class="modal-card compact-modal">
        <div class="modal-head"><div><h2>打开 {{ pendingOpen.account_name }}</h2><p>{{ platformName(pendingOpen.platform_code) }}</p></div><button class="modal-close" @click="pendingOpen = null">×</button></div>
        <div class="open-warning">平台将在独立 Chrome 中使用已保存的登录态打开，全程使用本机网络出口。</div>
        <div v-if="pendingOpen.is_public_pool" class="public-warning"><strong>公共账号共享提示</strong><p>您可打开并操作该账号。平台内的操作立即生效；如保存新登录态，会影响所有使用该账号的企业。</p></div>
        <p class="operation-note">您在平台内进行的发布、发送消息或账号操作会立即生效，客户端不会代替您自动点击。</p>
        <div class="modal-actions"><button class="secondary" @click="pendingOpen = null">取消</button><button class="primary" :disabled="busy" @click="confirmOpen">{{ busy ? '正在打开…' : '继续打开平台' }}</button></div>
      </section>
    </div>

    <div v-if="pendingDryRun" class="modal-backdrop" @click.self="pendingDryRun = null">
      <section class="modal-card compact-modal">
        <div class="modal-head"><div><h2>{{ platformName(pendingDryRun.platform_code) }}桌面模拟任务</h2><p>{{ pendingDryRun.account_name }}</p></div><button class="modal-close" @click="pendingDryRun = null">×</button></div>
        <div class="open-warning"><strong>真实平台填表，仅模拟任务，不正式发布</strong><p>客户端使用该账号的真实登录态，在{{ platformName(pendingDryRun.platform_code) }}编辑器填写题为“桌面发布安全联调（不会正式发布）”的测试内容。<template v-if="pendingDryRun.platform_code === 'toutiao'">头条标题末尾会附加本次测试专属编号。</template>平台可能自动保存草稿。</p></div>
        <p class="operation-note">这会验证桌面 Agent 的编辑器流程，但不会领取或更改线上排队任务，不会创建发布记录、写最终提交检查点或点击最终发布按钮。测试后可自行清理平台草稿。</p>
        <div class="modal-actions"><button class="secondary" @click="pendingDryRun = null">取消</button><button class="primary" @click="runInternalDryRun">开始安全联调</button></div>
      </section>
    </div>

    <div v-if="pendingTargetDryRun" class="modal-backdrop" @click.self="pendingTargetDryRun = null">
      <section class="modal-card compact-modal">
        <div class="modal-head"><div><h2>{{ platformName(pendingTargetDryRun.platform_code) }}目标文章联调</h2><p>{{ pendingTargetDryRun.account_name }}</p></div><button class="modal-close" @click="pendingTargetDryRun = null">×</button></div>
        <div class="open-warning"><strong>真实文章填表，停在最终发布前</strong><p>客户端将读取指定已审核文章及素材，在平台编辑器填表。平台可能自动保存草稿。</p></div>
        <label>目标文章 ID<input v-model.trim="targetArticleID" type="number" min="1" step="1" inputmode="numeric" placeholder="已审核文章 ID" /></label>
        <label class="warning-confirm"><input v-model="targetDeclareAI" type="checkbox" />按平台要求声明 AI 生成内容</label>
        <p class="operation-note">本次不会领取线上发布记录、请求最终提交检查点或点击发布。仅显式编辑器就绪事件与安全完成结果可形成灰度证据。</p>
        <div class="modal-actions"><button class="secondary" @click="pendingTargetDryRun = null">取消</button><button class="primary" @click="runTargetArticleDryRun">开始目标文章联调</button></div>
      </section>
    </div>

    <div v-if="pendingRename" class="modal-backdrop" @click.self="pendingRename = null">
      <section class="modal-card compact-modal">
        <div class="modal-head"><div><h2>修改账号名称</h2><p>{{ platformName(pendingRename.platform_code) }}</p></div><button class="modal-close" @click="pendingRename = null">×</button></div>
        <p v-if="error" class="alert modal-alert">{{ error }}</p>
        <form @submit.prevent="submitRename">
          <label>账号名称<input v-model.trim="renameValue" maxlength="120" autocomplete="off" /></label>
          <div class="modal-actions"><button type="button" class="secondary" @click="pendingRename = null">取消</button><button type="submit" class="primary" :disabled="rowBusy === pendingRename.id || !renameValue.trim() || renameValue.trim() === pendingRename.account_name">保存名称</button></div>
        </form>
      </section>
    </div>

    <div v-if="pendingDelete" class="modal-backdrop" @click.self="closeDeleteDialog">
      <section class="modal-card compact-modal">
        <div class="modal-head"><div><h2>删除账号</h2><p>{{ platformName(pendingDelete.platform_code) }} · {{ pendingDelete.account_name }}</p></div><button class="modal-close" :disabled="rowBusy === pendingDelete.id" @click="closeDeleteDialog">×</button></div>
        <p v-if="error" class="alert modal-alert">{{ error }}</p>
        <div class="open-warning"><strong>确定删除“{{ pendingDelete.account_name }}”吗？</strong><p>此操作仅从企业端移除该账号记录，不会删除第三方平台账号。</p></div>
        <div class="modal-actions"><button type="button" class="secondary" :disabled="rowBusy === pendingDelete.id" @click="closeDeleteDialog">取消</button><button type="button" class="danger-button" :disabled="rowBusy === pendingDelete.id" @click="confirmDelete">{{ rowBusy === pendingDelete.id ? '正在删除…' : '确认删除' }}</button></div>
      </section>
    </div>

    <div v-if="confirmPublicCandidate" class="modal-backdrop" @click.self="closePublicCandidateDialog">
      <section class="modal-card compact-modal">
        <div class="modal-head"><div><h2>确认更新公共账号登录态</h2><p>{{ active?.account_name || active?.manifest.name }}</p></div><button class="modal-close" :disabled="busy" @click="closePublicCandidateDialog">×</button></div>
        <div class="public-warning"><strong>公共账号共享提示</strong><p>这是公共账号。确认保存后，新登录态将对所有使用该账号的企业生效。是否继续？</p></div>
        <div class="modal-actions"><button type="button" class="secondary" :disabled="busy" @click="closePublicCandidateDialog">取消</button><button type="button" class="primary" :disabled="busy" @click="submitCandidateConfirmation">{{ busy ? '正在保存…' : '确认并保存' }}</button></div>
      </section>
    </div>

    <div v-if="confirmStopPublish" class="modal-backdrop" @click.self="confirmStopPublish = false">
      <section class="modal-card compact-modal">
        <div class="modal-head"><div><h2>停止本轮桌面发布</h2><p>停止后不会继续领取任务；当前任务也会安全停止。</p></div><button class="modal-close" @click="confirmStopPublish = false">×</button></div>
        <div class="open-warning"><strong>请确认停止范围</strong><p>最终提交检查点之前会安全取消；如果已经进入最终提交阶段，任务会转为待人工核验，禁止自动重试。</p></div>
        <div class="modal-actions"><button class="secondary" @click="confirmStopPublish = false">返回</button><button class="danger-button" :disabled="publishActionBusy" @click="cancelPublishAgent">确认停止本轮</button></div>
      </section>
    </div>
  </main>
</template>
