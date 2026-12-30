<!--
  SelfMediaLoginModal — 登录自媒体账号。

  复用 AI 测评的「交互式浏览器」登录机制(实时桥接服务端 chromium 画面,用户自助登录),
  但 UI 是独立的一套(不模仿测评 modal)。

  流程:
    1. 选平台(仅已接入平台可选,灰显平台显示说明)
    2. POST /login-sessions {platform_code} → 拿 session id
    3. 内嵌 <SelfMediaBrowserViewer readonly=false> 桥接登录画面(组件内置自动重连,
       服务端起浏览器需数秒)
    4. 每 1.5s 轮询 GET /login-sessions/:id
    5. 「我已完成登录」按钮 → /confirm
    6. status=success → 提示成功并刷新账号列表,弹窗保持打开由用户关闭
    7. status=failed/expired → 显示 note
    关闭 modal → DELETE /login-sessions/:id 取消会话
-->
<template>
  <a-modal
    :open="open"
    :footer="null"
    :width="modalWidth"
    :mask-closable="false"
    :title="null"
    wrap-class-name="sm-login-modal"
    @update:open="(v: boolean) => emit('update:open', v)"
  >
    <div class="sm-login">
      <header class="sm-login__head">
        <div class="sm-login__head-icon"><i class="i-mdi-account-key-outline" /></div>
        <div>
          <div class="sm-login__title">{{ isRelogin ? '重新登录账号' : '登录自媒体账号' }}</div>
          <div class="sm-login__sub">
            {{ isRelogin
              ? '重新登录以刷新账号登录态；抖音的图文与文章入口会同步更新'
              : '在下方画面里自助登录，登录态将加密保存；抖音登录会生成图文与文章两个入口' }}
          </div>
        </div>
      </header>

      <!-- 步骤一:重新登录(平台/账号已定,跳过选平台)或 选平台(新增账号) -->
      <section v-if="!session" class="sm-login__pick">
        <!-- 重新登录:目标账号已知,直接开始,只刷新该账号登录态 -->
        <template v-if="isRelogin">
          <a-alert
            v-if="!onlinePublishAllowed"
            type="warning"
            show-icon
            class="mb-3"
            message="当前不支持线上浏览器登录"
            :description="disabledReasonText"
          />
          <div class="sm-login__relogin">
            <i class="i-mdi-refresh" />
            <div>
              <div class="sm-login__relogin-title">{{ reloginPlatformName }} · {{ reloginAccount?.account_name }}</div>
              <div class="sm-login__relogin-source">
                AI 信源：{{ formatAISourceLabels(reloginAccount?.platform_code || '', '暂无明确映射') }}
              </div>
              <div class="sm-login__relogin-sub">登录成功后更新账号登录态；旧的抖音单入口会补齐另一入口</div>
            </div>
          </div>
          <div class="sm-login__pick-actions">
            <a-button @click="confirmClose(closeModal)">取消</a-button>
            <a-button type="primary" :disabled="!canStart || !onlinePublishAllowed" :loading="creating" @click="onStart">
              开始登录
            </a-button>
          </div>
        </template>

        <!-- 新增账号:两种方式 —— 自助登录 / 粘贴 Cookie -->
        <template v-else>
          <a-alert
            v-if="!onlinePublishAllowed"
            type="warning"
            show-icon
            class="mb-3"
            message="当前不支持线上扫码/浏览器登录，请使用桌面客户端登录或下方「粘贴 Cookie」添加账号"
            :description="disabledReasonText"
          />
          <a-segmented v-model:value="addMode" :options="addModeOptions" block class="sm-login__mode" />

          <!-- 方式一:自助登录(选平台 → 浏览器登录) -->
          <template v-if="addMode === 'login'">
            <div class="sm-login__pick-hint">请选择要登录的平台</div>
            <div class="sm-plat-grid">
              <button
                v-for="p in platforms"
                :key="p.code"
                type="button"
                class="sm-plat"
                :class="{ active: selectedPlatform === p.code, disabled: !canLoginPlatform(p) || !onlinePublishAllowed }"
                :disabled="!canLoginPlatform(p) || !onlinePublishAllowed"
                @click="canLoginPlatform(p) && onlinePublishAllowed && (selectedPlatform = p.code)"
              >
                <span class="sm-plat__name">{{ p.name }}</span>
                <span class="sm-plat__source">
                  AI 信源：{{ formatAISourceLabels(p.code, '暂无明确映射') }}
                </span>
                <a-tag v-if="!canLoginPlatform(p)" color="default" :bordered="false" class="sm-plat__tag">未接入</a-tag>
                <a-tag v-else-if="!p.enabled" color="orange" :bordered="false" class="sm-plat__tag">仅登录</a-tag>
                <span v-if="platformPublishHint(p.code)" class="sm-plat__warning">
                  {{ platformPublishHint(p.code) }}
                </span>
                <span v-if="p.note" class="sm-plat__note" :title="p.note">{{ p.note }}</span>
              </button>
            </div>
            <a-empty v-if="!platforms.length" description="暂无可登录的平台" />

            <div class="sm-login__pick-actions">
              <a-button @click="confirmClose(closeModal)">取消</a-button>
              <a-button type="primary" :disabled="!canStart || !onlinePublishAllowed" :loading="creating" @click="onStart">
                开始登录
              </a-button>
            </div>
          </template>

          <!-- 方式二:粘贴 Cookie 添加 -->
          <CookiePasteForm
            v-else
            :platforms="cookiePlatforms"
            :submitting="cookieSubmitting"
            :initial-platform="selectedPlatform"
            @cancel="closeModal"
            @submit="onCookieSubmit"
          />
        </template>
      </section>

      <!-- 步骤二:登录中 / 终态 -->
      <section v-else class="sm-login__live">
        <!-- 终态 -->
        <template v-if="isTerminal">
          <a-result
            v-if="session.status === 'success' && accountVerified"
            status="success"
            title="登录成功"
            sub-title="账号已保存,可以关闭本窗口去发文了"
          />
          <a-result
            v-else-if="session.status === 'success'"
            status="warning"
            title="正在核对账号保存结果"
            :sub-title="verificationNote || '正在读取账号列表，请勿重复添加账号'"
          />
          <a-result
            v-else
            status="warning"
            :title="session.status === 'expired' ? '登录已超时' : '登录失败'"
            :sub-title="session.note || '请重试,或确认账号状态正常后再登录'"
          >
            <template #extra>
              <a-button type="primary" @click="reset">重新登录</a-button>
              <a-button @click="confirmClose(closeModal)">关闭</a-button>
            </template>
          </a-result>
        </template>

        <!-- 进行中 -->
        <template v-else>
          <div class="sm-login__banner">
            <i class="i-mdi-information-outline" />
            <span>
              请在下方画面里登录所选平台(可输手机号取验证码,或用微信扫描画面中的二维码)。
              鼠标键盘操作会实时传给服务端浏览器,登录成功后系统会自动识别并继续。
            </span>
          </div>

          <SelfMediaBrowserViewer
            :ws-url="loginWsUrl"
            :readonly="false"
            :network-route="session.network_route"
          />

          <div class="sm-login__bar">
            <div class="sm-login__bar-left">
              <a-tag :color="statusColor">{{ statusLabel }}</a-tag>
              <span v-if="countdownMin > 0" class="muted">剩余约 {{ countdownMin }} 分钟</span>
            </div>
            <a-space>
              <a-popconfirm
                title="确认下方画面里已经登录成功?提交后系统会保存当前登录态;若实际未登录,后续发文会失败。"
                ok-text="确认已登录"
                cancel-text="再看一下"
                @confirm="onManualConfirm"
              >
                <a-button type="primary" :loading="confirming">我已完成登录</a-button>
              </a-popconfirm>
              <a-button @click="confirmClose(closeModal, { title: '确认取消登录?', content: '登录尚未完成,取消后本次登录进度将丢失。', okText: '确认取消' })">取消</a-button>
            </a-space>
          </div>
        </template>
      </section>
    </div>
  </a-modal>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { message } from 'ant-design-vue'
import { confirmClose } from '@/plugins/guardClose'
import {
  selfMediaApi,
  buildLoginViewerWsUrl,
  type LoginSession,
  type Platform,
} from '@/api/selfMedia'
import SelfMediaBrowserViewer from './SelfMediaBrowserViewer.vue'
import { platformPublishHint } from './platformPublishHints'
import CookiePasteForm from '@/components/CookiePasteForm.vue'
import { aiSourceLabelsForPlatform, formatAISourceLabels } from './aiSources'
import { DEFAULT_ONLINE_PUBLISH_DISABLED_REASON } from './onlinePublishPolicy'

/** 重新登录目标:由账号列表「重新登录」传入(已知平台/账号,跳过选平台,只刷新该账号登录态) */
interface ReloginAccount {
  id: number
  platform_code: string
  account_name: string
}

const props = defineProps<{
  open: boolean
  platforms: Platform[]
  /** 打开时预选某平台(账号列表「登录添加账号」选中平台后传入) */
  initialPlatform?: string
  /** 非空=重新登录该账号(刷新登录态,不新建);空=新增账号 */
  reloginAccount?: ReloginAccount | null
  /** 是否允许线上浏览器登录；默认 true */
  onlinePublishEnabled?: boolean
  onlinePublishDisabledReason?: string
}>()
const emit = defineEmits<{
  (e: 'update:open', v: boolean): void
  /** 登录成功:父组件据此刷新账号列表 */
  (e: 'logged-in'): void
}>()

const selectedPlatform = ref<string>('')
const creating = ref(false)
const onlinePublishAllowed = computed(() => props.onlinePublishEnabled !== false)
const disabledReasonText = computed(
  () => (props.onlinePublishDisabledReason || '').trim() || DEFAULT_ONLINE_PUBLISH_DISABLED_REASON,
)
// 新增账号的两种方式:login=自助浏览器登录,cookie=粘贴 Cookie 文本。
const addMode = ref<'login' | 'cookie'>('login')
const addModeOptions = computed(() => [
  { label: '自助登录', value: 'login', disabled: !onlinePublishAllowed.value },
  { label: '粘贴 Cookie', value: 'cookie' },
])
const cookieSubmitting = ref(false)
const session = ref<LoginSession | null>(null)
const countdownMin = ref(0)
const confirming = ref(false)
const accountVerified = ref(false)
const verificationNote = ref('')
let verificationFailures = 0
let polling = false

// 重新登录模式:平台/账号已定,跳过选平台,createLoginSession 带 target_account_id 刷新该账号。
const isRelogin = computed(() => !!props.reloginAccount)
const reloginPlatformName = computed(() => {
  const code = props.reloginAccount?.platform_code
  return props.platforms.find((p) => p.code === code)?.name || code || ''
})
const canLoginPlatform = (platform: Platform) => platform.login_enabled ?? platform.enabled
const cookiePlatforms = computed(() => props.platforms.map((platform) => ({
  ...platform,
  enabled: canLoginPlatform(platform),
  aiSourceLabels: aiSourceLabelsForPlatform(platform.code),
})))
// 新增和重新登录都必须经过独立登录开关，不能用发布开关替代。
const canStart = computed(() => {
  const code = props.reloginAccount?.platform_code || selectedPlatform.value
  return !!code && props.platforms.some((platform) => platform.code === code && canLoginPlatform(platform))
})

const loginWsUrl = computed(() => (session.value ? buildLoginViewerWsUrl(session.value.id) : ''))

const isTerminal = computed(() => {
  const st = session.value?.status
  return st === 'success' || st === 'expired' || st === 'failed' || st === 'cancelled'
})

// 进行中需要 ~1100 装下 16:9 viewer;平台选择 / 终态紧凑 560
const modalWidth = computed(() => (session.value && !isTerminal.value ? '1120px' : '560px'))

let pollTimer: ReturnType<typeof setInterval> | null = null
let countdownTimer: ReturnType<typeof setInterval> | null = null

const statusLabel = computed(() => {
  if (!session.value) return ''
  const m: Record<string, string> = {
    waiting: '登录中',
    success: '登录成功',
    expired: '已超时',
    failed: '失败',
    cancelled: '已取消',
  }
  return m[session.value.status] || session.value.status
})

const statusColor = computed(() => {
  if (!session.value) return 'default'
  const m: Record<string, string> = {
    waiting: 'blue',
    success: 'green',
    expired: 'default',
    failed: 'red',
    cancelled: 'default',
  }
  return m[session.value.status] || 'default'
})

async function onStart() {
  if (!onlinePublishAllowed.value) {
    message.warning(disabledReasonText.value)
    return
  }
  // 重新登录用目标账号的平台;新增账号用所选平台。
  const platformCode = props.reloginAccount?.platform_code || selectedPlatform.value
  if (!platformCode) return
  creating.value = true
  try {
    const { data } = await selfMediaApi.createLoginSession(platformCode, props.reloginAccount?.id || 0)
    session.value = data
    startPolling()
    startCountdown()
  } catch (e) {
    console.error('[selfmedia] create login session failed', e)
  } finally {
    creating.value = false
  }
}

// 粘贴 Cookie 添加账号:调后端智能解析 + 落库,后台自动验证并抓昵称。成功后刷新列表并关闭。
async function onCookieSubmit(payload: { platformCode: string; cookieText: string; accountName: string }) {
  cookieSubmitting.value = true
  try {
    const { data } = await selfMediaApi.addAccountByCookie(payload.platformCode, payload.cookieText, payload.accountName)
    let verified = false
    try {
      verified = await verifyAccountRows(data.account_ids || [data.account_id], payload.platformCode, true)
    } catch (e) {
      console.error('[selfmedia] verify cookie accounts failed', e)
    }
    if (!verified) {
      message.warning('账号已提交保存，但列表暂未查到全部入口，请刷新列表核对，勿重复添加')
      emit('logged-in')
      closeModal()
      return
    }
    message.success('账号已添加,正在后台用浏览器验证 Cookie 有效性并获取昵称…')
    emit('logged-in')
    closeModal()
  } catch (e) {
    console.error('[selfmedia] add account by cookie failed', e)
  } finally {
    cookieSubmitting.value = false
  }
}

async function verifyAccountRows(ids: number[], platformCode: string, requirePair: boolean): Promise<boolean> {
  if (!ids.length || ids.some((id) => !Number.isInteger(id) || id <= 0)) return false
  const douyin = platformCode === 'douyin' || platformCode === 'douyin_article'
  if (douyin && requirePair && ids.length !== 2) return false
  const { data } = await selfMediaApi.listAccounts()
  const rows = (data.items || []).filter((account) => ids.includes(account.id))
  if (rows.length !== ids.length) return false
  if (douyin && requirePair) {
    return rows.some((account) => account.platform_code === 'douyin')
      && rows.some((account) => account.platform_code === 'douyin_article')
  }
  return true
}

// 客户在画面里看到已登录但系统判不出来时点「我已完成登录」。
async function onManualConfirm() {
  if (!session.value) return
  confirming.value = true
  try {
    await selfMediaApi.confirmLoginSession(session.value.id)
    message.success('已发送确认,稍候系统会保存登录态')
  } catch (e) {
    console.error('[selfmedia] manual confirm failed', e)
    message.error('确认失败,请检查会话状态')
  } finally {
    confirming.value = false
  }
}

function startPolling() {
  stopPolling()
  pollTimer = setInterval(async () => {
    if (!session.value || polling) return
    polling = true
    try {
      const sessionID = session.value.id
      const { data } = await selfMediaApi.getLoginSession(sessionID)
      if (!props.open || session.value?.id !== sessionID) return
      session.value = data
      if (data.status === 'success') {
        try {
          accountVerified.value = await verifyAccountRows(data.account_ids || [data.account_id], data.platform_code, !isRelogin.value)
        } catch (e) {
          console.error('[selfmedia] verify saved accounts failed', e)
          accountVerified.value = false
        }
        if (!props.open || session.value?.id !== sessionID) return
        if (accountVerified.value) {
          message.success('登录成功，账号已保存!')
          stopPolling()
          emit('logged-in')
        } else if (++verificationFailures >= 5) {
          verificationNote.value = '账号列表未查到本次保存的全部入口，请刷新列表核对，勿重复添加'
          stopPolling()
        }
      } else if (data.status === 'expired' || data.status === 'failed') {
        stopPolling()
      }
    } catch (e) {
      // 静默,继续轮询
      console.debug('[selfmedia] poll login session failed (will retry)', e)
    } finally {
      polling = false
    }
  }, 1500)
}

function stopPolling() {
  if (pollTimer) {
    clearInterval(pollTimer)
    pollTimer = null
  }
}

function startCountdown() {
  if (!session.value) return
  const deadline = +new Date(session.value.expires_at)
  const tick = () => {
    const leftSec = Math.max(0, Math.floor((deadline - Date.now()) / 1000))
    countdownMin.value = Math.ceil(leftSec / 60)
    if (leftSec <= 0 && countdownTimer) {
      clearInterval(countdownTimer)
      countdownTimer = null
    }
  }
  tick()
  countdownTimer = setInterval(tick, 1000)
}

function stopCountdown() {
  if (countdownTimer) {
    clearInterval(countdownTimer)
    countdownTimer = null
  }
}

function reset() {
  stopPolling()
  stopCountdown()
  session.value = null
  countdownMin.value = 0
  accountVerified.value = false
  verificationNote.value = ''
  verificationFailures = 0
}

// 关闭/重置时,会话还没到终态就主动通知后端停止浏览器。
function cancelIfPending() {
  const s = session.value
  if (!s) return
  if (s.status === 'success' || s.status === 'failed' || s.status === 'expired' || s.status === 'cancelled') {
    return
  }
  selfMediaApi.cancelLoginSession(s.id).catch(() => {})
}

function closeModal() {
  cancelIfPending()
  reset()
  emit('update:open', false)
}

watch(
  () => props.open,
  (v) => {
    if (v) {
      // 重新登录:平台已由目标账号决定;新增账号:用预选平台(可空)。
      selectedPlatform.value = props.reloginAccount?.platform_code || props.initialPlatform || ''
      addMode.value = onlinePublishAllowed.value ? 'login' : 'cookie'
    } else {
      cancelIfPending()
      reset()
    }
  },
)

onBeforeUnmount(() => {
  cancelIfPending()
  stopPolling()
  stopCountdown()
})
</script>

<style scoped>
.sm-login {
  padding: 4px 2px;
}
.mb-3 {
  margin-bottom: 12px;
}
.sm-login__head {
  display: flex;
  align-items: center;
  gap: 12px;
  margin-bottom: 18px;
}
.sm-login__head-icon {
  width: 40px;
  height: 40px;
  border-radius: var(--g-radius-md, 8px);
  background: var(--g-primary-bg, #eef2ff);
  color: var(--g-primary, #535bf2);
  display: flex;
  align-items: center;
  justify-content: center;
  font-size: 22px;
  flex-shrink: 0;
}
.sm-login__title {
  font-size: var(--g-fs-lg, 16px);
  font-weight: var(--g-fw-bold, 700);
  color: var(--g-text-1, #1f1f1f);
}
.sm-login__sub {
  font-size: var(--g-fs-sm, 12px);
  color: var(--g-text-3, #8c8c8c);
  margin-top: 2px;
}
.sm-login__mode {
  margin-bottom: 16px;
}
.sm-login__pick-hint {
  font-size: var(--g-fs-sm, 13px);
  color: var(--g-text-2, #595959);
  margin-bottom: 10px;
}
.sm-login__relogin {
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 14px 16px;
  background: var(--g-primary-bg-2, #f5f6ff);
  border: 1px solid var(--g-primary-bg, #e6e8ff);
  border-radius: var(--g-radius-md, 8px);
}
.sm-login__relogin i {
  font-size: 24px;
  color: var(--g-primary, #535bf2);
  flex-shrink: 0;
}
.sm-login__relogin-title {
  font-weight: var(--g-fw-semibold, 600);
  color: var(--g-text-1, #1f1f1f);
}
.sm-login__relogin-sub {
  font-size: var(--g-fs-sm, 12px);
  color: var(--g-text-3, #8c8c8c);
  margin-top: 2px;
}
.sm-login__relogin-source {
  margin-top: 3px;
  color: var(--g-text-2, #595959);
  font-size: var(--g-fs-sm, 12px);
  line-height: 1.45;
}
.sm-plat-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(150px, 1fr));
  gap: 10px;
}
.sm-plat {
  position: relative;
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 4px;
  padding: 12px 14px;
  border: 1px solid var(--g-border-light, #e5e7eb);
  border-radius: var(--g-radius-md, 8px);
  background: var(--g-bg-card);
  cursor: pointer;
  text-align: left;
  transition: all var(--g-trans-fast, 0.15s);
}
.sm-plat:hover:not(.disabled) {
  border-color: var(--g-primary, #535bf2);
}
.sm-plat.active {
  border-color: var(--g-primary, #535bf2);
  background: var(--g-primary-bg-2, #f5f6ff);
  box-shadow: 0 0 0 2px var(--g-primary-bg, #eef2ff);
}
.sm-plat.disabled {
  cursor: not-allowed;
  background: var(--g-bg-2, #f7f8fa);
  opacity: 0.7;
}
.sm-plat__name {
  font-weight: var(--g-fw-semibold, 600);
  color: var(--g-text-1, #1f1f1f);
}
.sm-plat__source {
  padding-right: 2px;
  color: var(--g-text-3, #8c8c8c);
  font-size: 11px;
  line-height: 1.45;
  overflow-wrap: anywhere;
}
.sm-plat.disabled .sm-plat__name {
  color: var(--g-text-3, #8c8c8c);
}
.sm-plat__tag {
  position: absolute;
  top: 8px;
  right: 8px;
}
.sm-plat__note {
  font-size: 11px;
  color: var(--g-text-4, #8c8c8c);
  line-height: 1.4;
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
  overflow: hidden;
}
.sm-plat__warning {
  color: var(--g-error, #cf1322);
  font-size: 11px;
  line-height: 1.4;
}
.sm-login__pick-actions {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
  margin-top: 20px;
}
.sm-login__banner {
  display: flex;
  align-items: flex-start;
  gap: 8px;
  padding: 10px 12px;
  margin-bottom: 12px;
  background: var(--g-primary-bg-2, #f5f6ff);
  border: 1px solid var(--g-primary-bg, #e6e8ff);
  border-radius: var(--g-radius-md, 8px);
  font-size: var(--g-fs-sm, 13px);
  color: var(--g-text-2, #595959);
  line-height: 1.6;
}
.sm-login__banner i {
  color: var(--g-primary, #535bf2);
  font-size: 16px;
  margin-top: 2px;
  flex-shrink: 0;
}
.sm-login__bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  margin-top: 14px;
}
.sm-login__bar-left {
  display: flex;
  align-items: center;
  gap: 8px;
}
.muted {
  font-size: var(--g-fs-sm, 12px);
  color: var(--g-text-3, #8c8c8c);
}
@media (max-width: 480px) {
  .sm-login__head { align-items: flex-start; }
  .sm-plat-grid { grid-template-columns: 1fr 1fr; gap: 8px; }
  .sm-login__bar { align-items: stretch; flex-direction: column; }
  .sm-login__bar-left { flex-wrap: wrap; }
  .sm-login__bar > :deep(.ant-btn) { width: 100%; }
}
@media (max-width: 360px) {
  .sm-plat-grid { grid-template-columns: 1fr; }
}
</style>
