<!--
  MetricLoginModal — 运营方自有 AI 账号的交互式登录弹窗(售前 GEO 体检用)。

  与 portal 的 MetricLoginScanModal 同源(三份同源惯例),仅 api 换 metricOpsApi、
  文案换运营方口径(这里登录的是运营方自己的账号,不是某个企业的):
    1. 选要登录的 AI 平台 → createLoginSession,服务器起 chromium 打开登录页
    2. modal 内嵌 <MetricInteractiveBrowser>,把服务端 chromium 画面实时桥到前端,
       操作人【自己】在画面里登录(手机号验证码 / 密码 / 扫码),并自己完成人机验证
    3. worker 根据登录证据和可编辑输入框连续判定成功(点"我已登录"可请求重新检查)→ 处理已有的人机验证/收尾
    4. status=success → 提示并自动关闭;expired/failed → 允许重试

  视图按 phase 切换:interactive_login → probing → captcha_pending → finalizing。
-->
<template>
  <a-modal
    :open="open"
    :title="null"
    :footer="null"
    :width="modalWidth"
    :mask-closable="false"
    wrap-class-name="metric-login-modal"
    @update:open="(v: boolean) => $emit('update:open', v)"
  >
    <div class="ml-login">
      <header class="ml-login__head">
        <div class="ml-login__head-icon"><i class="i-mdi-robot-outline" /></div>
        <div>
          <div class="ml-login__title">
            {{ session && !isTerminal ? '正在登录 AI 账号' : isRelogin ? '重新登录账号' : '登录 AI 账号' }}
          </div>
          <div class="ml-login__sub">
            {{ isRelogin
              ? '重新登录该账号以刷新登录态,不会新建账号。'
              : '在下方画面里自助登录您自己的 AI 平台账号;登录态加密保存,后续售前体检自动复用,与企业客户的账号完全隔离。' }}
          </div>
        </div>
      </header>

      <!-- 平台选择 / 重登确认 -->
      <section v-if="!session" class="ml-pick">
        <!-- 出口 IP:让操作人知道登录用的是哪个 IP,与后续体检执行同源 -->
        <div class="ml-proxy" :class="{ 'ml-proxy--empty': !currentProxy }">
          <i class="i-mdi-ip-network-outline" />
          <template v-if="currentProxy">
            <span class="ml-proxy__label">系统出口 IP</span>
            <span class="ml-proxy__value">{{ currentProxy.ip }}</span>
            <span v-if="currentProxy.location" class="ml-proxy__loc">· {{ currentProxy.location }}</span>
          </template>
          <span v-else class="muted">当前没有可用代理 IP，开始登录时将明确报错</span>
        </div>

        <!-- 重新登录:目标账号已定,跳过选平台,登录成功只刷新该账号登录态 -->
        <template v-if="isRelogin">
          <div class="ml-relogin">
            <i class="i-mdi-refresh" />
            <div>
              <div class="ml-relogin__title">
                {{ platformNameOf(reloginAccount!.platform_code) }} · {{ reloginAccount!.account_name }}
              </div>
              <div class="ml-relogin__sub">登录成功后仅更新该账号的登录态,不会新建账号</div>
            </div>
          </div>
          <div class="ml-pick__actions">
            <a-button @click="confirmClose(closeModal)">取消</a-button>
            <a-button type="primary" :loading="creating" @click="onStart">开始登录</a-button>
          </div>
        </template>

        <!-- 新增账号:每次登录/粘贴 Cookie 都新建一个账号,同平台可多账号 -->
        <template v-else>
          <a-segmented v-model:value="addMode" :options="addModeOptions" block class="ml-pick__mode" />

          <!-- 方式一:自助登录(选平台 → 浏览器登录) -->
          <template v-if="addMode === 'login'">
            <div class="ml-pick__hint">
              请选择要登录的 AI 平台;同平台可登录多个账号,体检时随机选号、失败自动换号
            </div>
            <div class="ml-plat-grid">
              <button
                v-for="p in platforms"
                :key="p.code"
                type="button"
                class="ml-plat"
                :class="{ active: selectedPlatform === p.code }"
                @click="selectedPlatform = p.code"
              >
                <span class="ml-plat__ic" :style="{ background: platformColor(p.code) }">
                  <img v-if="platformIcon(p.code)" :src="platformIcon(p.code)" :alt="p.name" />
                  <span v-else class="ml-plat__ic-fallback">{{ p.name.charAt(0) }}</span>
                </span>
                <span class="ml-plat__name">{{ p.name }}</span>
                <span
                  v-if="platStatus(p)"
                  class="ml-plat__chip"
                  :class="`ml-plat__chip--${platStatus(p)!.cls}`"
                  :title="p.bindable_reason || ''"
                >
                  {{ platStatus(p)!.label }}
                </span>
              </button>
            </div>
            <a-empty v-if="!platforms.length" description="暂无可登录的平台" />

            <div class="ml-pick__actions">
              <a-button @click="confirmClose(closeModal)">取消</a-button>
              <a-button type="primary" :disabled="!selectedPlatform" :loading="creating" @click="onStart">
                开始登录
              </a-button>
            </div>
          </template>

          <!-- 方式二:粘贴 Cookie 添加 -->
          <CookiePasteForm
            v-else
            :platforms="platforms"
            :submitting="cookieSubmitting"
            :initial-platform="selectedPlatform"
            @cancel="closeModal"
            @submit="onCookieSubmit"
          />
        </template>
      </section>

      <!-- 登录中 / 终态 -->
      <section v-else class="ml-live">
        <template v-if="isTerminal">
          <a-result
            v-if="session.status === 'success'"
            status="success"
            title="登录成功"
            sub-title="账号已保存,可以关闭本窗口并发起体检"
          />
          <a-result
            v-else
            status="warning"
            :title="session.status === 'expired' ? '登录已超时' : '登录失败'"
            :sub-title="session.note || '请重试,或确认账号状态正常后再登录'"
          >
            <template #extra>
              <a-button v-if="canRetry" type="primary" @click="reset">重新登录</a-button>
              <a-button @click="confirmClose(closeModal)">关闭</a-button>
            </template>
          </a-result>
        </template>

        <!-- 进行中:始终展示交互式浏览器,顶部按 phase 给引导 -->
        <template v-else>
          <div class="ml-banner" :class="{ 'ml-banner--warn': bannerType === 'warning' }">
            <i :class="bannerType === 'warning' ? 'i-mdi-shield-alert-outline' : 'i-mdi-information-outline'" />
            <div>
              <div class="ml-banner__t">{{ bannerTitle }}</div>
              <div class="ml-banner__d">{{ bannerDesc }}</div>
            </div>
          </div>
          <!-- 豆包专属:登录阶段提示注意页面已有的人机验证 -->
          <div
            v-if="isDoubao && (phase === 'interactive_login' || phase === 'probing')"
            class="ml-banner ml-banner--warn"
          >
            <i class="i-mdi-alert-outline" />
            <div>
              <div class="ml-banner__t">豆包人机验证提示</div>
              <div class="ml-banner__d">
                系统只会被动检查登录状态和可编辑输入框,不会自动发送任何消息。请留意下方画面中页面本身可能出现的滑块 / 点选验证并亲自完成,完成后系统会自动继续。
              </div>
            </div>
          </div>

          <MetricInteractiveBrowser
            :session-id="session.id"
            :network-route="session.network_route"
          />

          <div class="ml-bar">
            <div class="ml-bar__left">
              <a-tag :color="statusColor">{{ statusLabel }}</a-tag>
              <span v-if="countdownMin > 0" class="muted">剩余约 {{ countdownMin }} 分钟</span>
            </div>
            <a-space>
              <a-popconfirm
                v-if="phase === 'interactive_login'"
                title="确认下方画面里已经登录成功?提交后系统会保存当前登录态;若实际未登录,后续体检提问会失败。"
                ok-text="确认已登录"
                cancel-text="再看一下"
                @confirm="onManualConfirm"
              >
                <a-button :loading="confirming">我已登录</a-button>
              </a-popconfirm>
              <a-popconfirm
                v-if="phase === 'captcha_pending'"
                title="确认在下方画面里已经看到验证已通过?提交后系统将保存登录态,失败将无法继续。"
                ok-text="确认已通过"
                cancel-text="再看一下"
                @confirm="onCaptchaSolved"
              >
                <a-button type="primary" :loading="captchaConfirming">我已通过验证</a-button>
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
  metricOpsApi,
  type LoginSession,
  type LoginSessionPhase,
  type PlatformInfo,
  type ProxyDisplay,
} from '@/api/metricOps'
import MetricInteractiveBrowser from './MetricInteractiveBrowser.vue'
import CookiePasteForm from './CookiePasteForm.vue'
import { platformIcon, platformColor } from '@/utils/aiPlatform'

const props = defineProps<{
  open: boolean
  platforms: PlatformInfo[]
  // 可选:重新登录模式 —— 平台/账号已定,跳过选平台,登录成功只刷新该账号的登录态(不新建)。
  // 为空 = 新增模式:每次登录/粘贴 Cookie 都新建一个账号(同平台可多账号)。
  reloginAccount?: { id: number; platform_code: string; account_name: string } | null
}>()
const emit = defineEmits<{ (e: 'update:open', v: boolean): void }>()

const selectedPlatform = ref<string>('')
const creating = ref(false)
const isRelogin = computed(() => !!props.reloginAccount)
function platformNameOf(code: string): string {
  return props.platforms.find((p) => p.code === code)?.name || code
}
// 添加方式:login=自助浏览器登录,cookie=粘贴 Cookie 文本。
const addMode = ref<'login' | 'cookie'>('login')
const addModeOptions = [
  { label: '自助登录', value: 'login' },
  { label: '粘贴 Cookie', value: 'cookie' },
]
const cookieSubmitting = ref(false)
const session = ref<LoginSession | null>(null)
const countdownMin = ref(0)
const confirming = ref(false)
const captchaConfirming = ref(false)

const phase = computed<LoginSessionPhase>(() => session.value?.phase || 'interactive_login')
const isDoubao = computed(() => session.value?.platform_code === 'doubao')

// 平台卡片右上角状态 chip:仅该平台已绑定过账号时显示。
function platStatus(p: PlatformInfo): { label: string; cls: string } | null {
  if (!p.bound) return null
  switch (p.health) {
    case 'healthy':
      return { label: '已登录', cls: 'ok' }
    case 'expired':
      return { label: '登录过期', cls: 'warn' }
    case 'banned':
      return { label: '已封禁', cls: 'err' }
    default:
      return { label: '待检测', cls: 'muted' }
  }
}

const isTerminal = computed(() => {
  const st = session.value?.status
  return st === 'success' || st === 'expired' || st === 'failed' || st === 'cancelled'
})

// modal 宽度:进行中需要 ~1180 装下 viewer;平台选择紧凑 560
const modalWidth = computed(() => {
  if (session.value && !isTerminal.value) return '1180px'
  return '560px'
})

let pollTimer: ReturnType<typeof setInterval> | null = null
let countdownTimer: ReturnType<typeof setInterval> | null = null

const bannerType = computed<'info' | 'warning'>(() => (phase.value === 'captcha_pending' ? 'warning' : 'info'))
const bannerTitle = computed(() => {
  switch (phase.value) {
    case 'probing':
      return '正在验证登录态…'
    case 'captcha_pending':
      return '检测到平台人机验证'
    case 'finalizing':
      return '正在保存登录信息…'
    default:
      return '请在下方画面中登录'
  }
})
const bannerDesc = computed(() => {
  switch (phase.value) {
    case 'probing':
      return '系统正在被动确认登录状态和可编辑输入框,不会发送任何消息,请稍候。'
    case 'captcha_pending':
      return '请在下方浏览器画面里完成滑块 / 点选验证,通过后点击下方"我已通过验证"。鼠标键盘操作会实时传给服务端浏览器。'
    case 'finalizing':
      return '登录成功,正在保存登录信息,马上完成。'
    default:
      return '请在下方浏览器画面里自行登录该 AI 平台:可输入手机号获取短信验证码登录,或用微信扫描画面中出现的二维码。登录成功后系统会自动识别并继续;若长时间未自动识别,可点下方"我已登录"。'
  }
})

const statusLabel = computed(() => {
  if (!session.value) return ''
  const m: Record<string, string> = {
    waiting: '登录中',
    scanned: '已操作,等待确认',
    success: '登录成功',
    expired: '已过期',
    failed: '失败',
    cancelled: '已取消',
  }
  return m[session.value.status] || session.value.status
})

const statusColor = computed(() => {
  if (!session.value) return 'default'
  const m: Record<string, string> = {
    waiting: 'blue',
    scanned: 'gold',
    success: 'green',
    expired: 'default',
    failed: 'red',
    cancelled: 'default',
  }
  return m[session.value.status] || 'default'
})

const canRetry = computed(
  () => session.value?.status === 'expired' || session.value?.status === 'failed',
)

async function onStart() {
  const platformCode = props.reloginAccount?.platform_code || selectedPlatform.value
  if (!platformCode) return
  creating.value = true
  try {
    const { data } = await metricOpsApi.createLoginSession(platformCode, props.reloginAccount?.id || 0)
    session.value = data
    startPolling()
    startCountdown()
  } catch (e) {
    console.error('[metric-ops] create login session failed', e)
  } finally {
    creating.value = false
  }
}

// 粘贴 Cookie 添加账号(永远新建一行):后台自动用浏览器验证并抓昵称。成功后关闭。
async function onCookieSubmit(payload: { platformCode: string; cookieText: string; accountName: string }) {
  cookieSubmitting.value = true
  try {
    await metricOpsApi.addAccountByCookie(payload.platformCode, payload.cookieText, payload.accountName)
    message.success('账号已添加,正在后台用浏览器验证 Cookie 有效性并获取昵称…')
    closeModal()
  } catch (e) {
    console.error('[metric-ops] add account by cookie failed', e)
  } finally {
    cookieSubmitting.value = false
  }
}

async function onManualConfirm() {
  if (!session.value) return
  confirming.value = true
  try {
    await metricOpsApi.confirmLoginSession(session.value.id)
    message.success('已发送确认,稍候系统会保存登录态')
  } catch (e) {
    console.error('[metric-ops] manual confirm failed', e)
    message.error('确认失败,请检查会话状态')
  } finally {
    confirming.value = false
  }
}

async function onCaptchaSolved() {
  if (!session.value) return
  captchaConfirming.value = true
  try {
    await metricOpsApi.notifyCaptchaSolved(session.value.id)
    message.success('已发送确认,正在保存登录信息…')
  } catch (e) {
    console.error('[metric-ops] captcha solved notify failed', e)
    message.error('确认失败,请检查会话状态')
  } finally {
    captchaConfirming.value = false
  }
}

function startPolling() {
  stopPolling()
  pollTimer = setInterval(async () => {
    if (!session.value) return
    try {
      const { data } = await metricOpsApi.getLoginSession(session.value.id)
      session.value = data
      if (data.status === 'success') {
        message.success('登录成功!')
        stopPolling()
        setTimeout(() => closeModal(), 2000)
      } else if (data.status === 'expired' || data.status === 'failed') {
        stopPolling()
      }
    } catch (e) {
      console.debug('[metric-ops] poll login session failed (will retry)', e)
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
}

// 关闭/重置时,会话未到终态就主动通知后端停止 chromium,不让 worker 继续占资源。
function cancelIfPending() {
  const s = session.value
  if (!s) return
  if (s.status === 'success' || s.status === 'failed' || s.status === 'expired' || s.status === 'cancelled') {
    return
  }
  metricOpsApi.cancelLoginSession(s.id).catch(() => {})
}

function closeModal() {
  cancelIfPending()
  reset()
  emit('update:open', false)
}

// 当前分配的代理 IP(modal 展示用)
const currentProxy = ref<ProxyDisplay | null>(null)
async function loadProxy() {
  try {
    const { data } = await metricOpsApi.myProxy()
    currentProxy.value = data?.proxy ?? null
  } catch (e) {
    console.error('[metric-ops] load my-proxy failed', e)
    currentProxy.value = null
  }
}

// open=false 时清理(组件保留,DOM 不卸载);open=true 时拉代理 IP 展示
watch(
  () => props.open,
  (v) => {
    if (v) {
      loadProxy()
      addMode.value = 'login'
      // 每次打开都无条件复位,避免组件常驻导致上次的平台/模式状态跨次泄漏。
      selectedPlatform.value = props.reloginAccount?.platform_code || ''
    } else {
      cancelIfPending()
      reset()
    }
  },
)

onBeforeUnmount(() => {
  stopPolling()
  stopCountdown()
})
</script>

<style scoped>
.ml-login {
  padding: 4px 2px;
}
.muted {
  font-size: 12px;
  color: var(--g-text-3, #8c8c8c);
}

/* ── 头部徽标 ── */
.ml-login__head {
  display: flex;
  align-items: center;
  gap: 12px;
  margin-bottom: 18px;
}
.ml-login__head-icon {
  width: 40px;
  height: 40px;
  border-radius: 8px;
  background: var(--g-primary-bg, #eef2ff);
  color: var(--g-primary, #535bf2);
  display: flex;
  align-items: center;
  justify-content: center;
  font-size: 22px;
  flex-shrink: 0;
}
.ml-login__title {
  font-size: 16px;
  font-weight: 700;
  color: var(--g-text-1, #1f1f1f);
}
.ml-login__sub {
  font-size: 12px;
  color: var(--g-text-3, #8c8c8c);
  margin-top: 2px;
  line-height: 1.5;
}

/* ── 出口 IP 细条 ── */
.ml-proxy {
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 7px 11px;
  margin-bottom: 14px;
  background: var(--g-tone-surface);
  border-radius: 8px;
  font-size: 12px;
}
.ml-proxy i {
  color: var(--g-text-3, #8c8c8c);
  font-size: 15px;
}
.ml-proxy--empty {
  background: transparent;
  padding-left: 0;
}
.ml-proxy__label {
  color: var(--g-text-3, #8c8c8c);
}
.ml-proxy__value {
  font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
  color: var(--g-text-1, #1f1f1f);
  font-weight: 600;
}
.ml-proxy__loc {
  color: var(--g-text-2, #595959);
}

/* ── 平台选择 ── */
.ml-pick__mode {
  margin-bottom: 16px;
}
.ml-pick__hint {
  font-size: 13px;
  color: var(--g-text-2, #595959);
  margin-bottom: 10px;
}
.ml-plat-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(160px, 1fr));
  gap: 10px;
}
.ml-plat {
  position: relative;
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 11px 12px;
  border: 1px solid var(--g-border-light, #e5e7eb);
  border-radius: 8px;
  background: var(--g-tone-card);
  cursor: pointer;
  text-align: left;
  transition: border-color 0.15s, box-shadow 0.15s, background 0.15s;
}
.ml-plat:hover {
  border-color: var(--g-primary, #535bf2);
}
.ml-plat.active {
  border-color: var(--g-primary, #535bf2);
  background: var(--g-primary-bg-2, #f5f6ff);
  box-shadow: 0 0 0 2px var(--g-primary-bg, #eef2ff);
}
.ml-plat__ic {
  width: 30px;
  height: 30px;
  border-radius: 8px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
  box-shadow: inset 0 0 0 1px rgba(0, 0, 0, 0.08);
}
.ml-plat__ic img {
  width: 18px;
  height: 18px;
  object-fit: contain;
}
.ml-plat__ic-fallback {
  color: #fff;
  font-weight: 700;
  font-size: 14px;
  line-height: 1;
}
.ml-plat__name {
  flex: 1 1 auto;
  min-width: 0;
  font-weight: 600;
  color: var(--g-text-1, #1f1f1f);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
.ml-plat__chip {
  flex-shrink: 0;
  font-size: 11px;
  line-height: 1.2;
  padding: 2px 7px;
  border-radius: 999px;
  font-weight: 500;
}
.ml-plat__chip--ok {
  background: var(--g-success-bg, #e8f7ee);
  color: var(--g-success, #18a058);
}
.ml-plat__chip--warn {
  background: var(--g-warning-bg, #fdf3e6);
  color: var(--g-warning, #d98613);
}
.ml-plat__chip--err {
  background: var(--g-error-bg, #fdeaea);
  color: var(--g-error, #d03050);
}
.ml-plat__chip--muted {
  background: var(--g-bg-2, #f2f3f5);
  color: var(--g-text-3, #8c8c8c);
}
/* ── 重新登录卡片 ── */
.ml-relogin {
  display: flex;
  align-items: flex-start;
  gap: 10px;
  padding: 14px 16px;
  background: var(--g-primary-bg-2, #f5f6ff);
  border: 1px solid var(--g-primary-bg, #e6e8ff);
  border-radius: 8px;
}
.ml-relogin i {
  color: var(--g-primary, #535bf2);
  font-size: 20px;
  margin-top: 1px;
  flex-shrink: 0;
}
.ml-relogin__title {
  font-weight: 600;
  color: var(--g-text-1, #1f1f1f);
  font-size: 14px;
}
.ml-relogin__sub {
  margin-top: 2px;
  font-size: 12px;
  color: var(--g-text-3, #8c8c8c);
  line-height: 1.5;
}
.ml-pick__actions {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
  margin-top: 20px;
}

/* ── 进行中横幅 ── */
.ml-banner {
  display: flex;
  align-items: flex-start;
  gap: 8px;
  padding: 10px 12px;
  margin-bottom: 12px;
  background: var(--g-primary-bg-2, #f5f6ff);
  border: 1px solid var(--g-primary-bg, #e6e8ff);
  border-radius: 8px;
}
.ml-banner i {
  color: var(--g-primary, #535bf2);
  font-size: 17px;
  margin-top: 1px;
  flex-shrink: 0;
}
.ml-banner--warn {
  background: var(--g-warning-bg, #fdf3e6);
  border-color: var(--g-warning-border, #f7d9a8);
}
.ml-banner--warn i {
  color: var(--g-warning, #d98613);
}
.ml-banner__t {
  font-weight: 600;
  color: var(--g-text-1, #1f1f1f);
  font-size: 13px;
}
.ml-banner__d {
  font-size: 12px;
  color: var(--g-text-2, #595959);
  line-height: 1.6;
  margin-top: 2px;
}

/* ── 底部操作条 ── */
.ml-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  margin-top: 14px;
}
.ml-bar__left {
  display: flex;
  align-items: center;
  gap: 8px;
}
@media (max-width: 520px) {
  .ml-plat-grid { grid-template-columns: 1fr; }
  .ml-pick__actions, .ml-bar { align-items: stretch; flex-direction: column; }
  .ml-pick__actions :deep(.ant-btn), .ml-bar :deep(.ant-btn) { width: 100%; }
  .ml-bar__left { flex-wrap: wrap; }
}
</style>
