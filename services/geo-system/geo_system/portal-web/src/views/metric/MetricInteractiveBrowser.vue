<!--
  MetricInteractiveBrowser.vue — chromium 远程操控面板。

  用途:登录过程中平台页面出现人机验证(滑块/点选)时,客户在这里看到服务端
  chromium 的实时画面,用鼠标键盘完成验证。验证通过后点上层 modal 的"我已通过"按钮。

  架构(对应后端 prober/viewer.go):
    本组件 <WebSocket> Go 后端 <CDP screencast/Input> chromium
    ──────                  ────────────────────────────
    收 JPEG 帧 → drawImage 到 canvas
    捕鼠标/键盘事件 → 转 CDP 协议 JSON → 发回

  性能预期:8-12fps、200-400ms 端到端延迟,够拖滑块,边界场景(点选/旋转)欠丝滑。
  不够时考虑升级到 WebRTC(部署侧大改,先观察再说)。

  坐标系:
    canvas 显示尺寸可任意(撑满容器),但服务端 chromium viewport 固定 1280×720
    (后端 ViewerOpts.MaxWidth/Height)。鼠标事件 x/y 必须按 chromium 实际分辨率发,
    不是 canvas 像素 — drawImage 时记下"上一帧的 device_width/height",鼠标按
    比例还原。
-->
<template>
  <div ref="rootRef" class="interactive-browser" :class="{ disconnected: !connected }">
    <div class="connection-route" :class="`connection-route--${connectionState}`">
      <i class="i-mdi-ip-network-outline" />
      <span>{{ connectionText }}</span>
      <span v-if="networkRoute.proxy?.location" class="connection-route__location">· {{ networkRoute.proxy.location }}</span>
    </div>
    <div v-if="!connected && !errorMsg" class="overlay">
      <a-spin tip="正在连接远程浏览器…" />
    </div>
    <div v-if="errorMsg" class="overlay error">
      <div>{{ errorMsg }}</div>
      <a-button class="mt-2" size="small" @click="reconnect">重新连接</a-button>
    </div>
    <!-- 可滚动容器:适应窗口模式画布填满(无滚动);实际大小模式画布按原生像素溢出 → 滚动条/滚轮/中键拖动平移。
         容器锁真实设备宽高比,切换模式时外层高度不跳变。 -->
    <div
      ref="scrollRef"
      class="screen-scroll"
      :class="{ pannable: viewMode === 'actual', panning }"
      :style="{ aspectRatio: `${deviceW} / ${deviceH}` }"
    >
      <canvas
        ref="canvasRef"
        class="screen"
        tabindex="0"
        :width="canvasW"
        :height="canvasH"
        :style="canvasStyle"
        @mousedown.prevent="onMouseDown"
        @mousemove.prevent="onMouseMove"
        @mouseup.prevent="onMouseUp"
        @contextmenu.prevent
        @wheel="onWheel"
        @keydown="onKeyDown"
        @keyup="onKeyUp"
        @paste="onPaste"
      />
    </div>
    <div class="status">
      <a-tag :color="connected ? 'green' : 'default'">
        {{ connected ? '已连接' : '未连接' }}
      </a-tag>
      <span class="muted">{{ fps }} fps · {{ deviceW }}×{{ deviceH }}</span>
      <span class="spacer" />
      <span v-if="viewMode === 'actual'" class="muted hint">滚轮 / 拖滚动条 / 按住中键可平移</span>
      <a-radio-group v-model:value="viewMode" size="small" button-style="solid" class="view-toggle">
        <a-radio-button value="fit">适应窗口</a-radio-button>
        <a-radio-button value="actual">实际大小</a-radio-button>
      </a-radio-group>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import type { NetworkRoute } from '@/api/metric'

const props = defineProps<{
  sessionId: number
  networkRoute: NetworkRoute
  /** 同一远程浏览器画布可用于来客官方登录页。 */
  viewerPath?: string
}>()

const rootRef = ref<HTMLDivElement | null>(null)
const scrollRef = ref<HTMLDivElement | null>(null)
const canvasRef = ref<HTMLCanvasElement | null>(null)
// canvasW/H 是 canvas 的 backing buffer 尺寸,跟后端 device_width/height 保持一致;
// CSS 显示尺寸由 canvasStyle 控制(适应窗口=撑满容器宽度;实际大小=原生 device 像素),
// 不修改 backing 分辨率否则会模糊。初值用登录视口 1280×800 减小首帧跳变。
const canvasW = ref(1280)
const canvasH = ref(800)
const deviceW = ref(1280)
const deviceH = ref(800)
const fps = ref(0)
const connected = ref(false)
const errorMsg = ref('')
const connectionState = ref<'connecting' | 'connected' | 'reconnecting'>('connecting')
const connectionText = computed(() => {
  const route = props.networkRoute
  if (route.mode === 'direct') return '服务器直连（未使用代理）'
  const ip = route.proxy?.ip || '未知'
  if (connectionState.value === 'connected') return `远程连接已建立 · 代理 IP：${ip}`
  if (connectionState.value === 'reconnecting') return `代理 IP：${ip} · 画面连接中断，正在重连`
  return `正在通过代理 ${ip} 建立远程连接`
})

// 视图模式:fit=适应窗口(整页缩放进容器,看全局);actual=实际大小(原生 1:1,滚动平移看清二维码/验证码)。
// 默认 fit:开局看全局便于定位,需要看清细节时一键切 actual。
const viewMode = ref<'fit' | 'actual'>('fit')
const panning = ref(false) // 实际大小模式下按住中键拖动平移中
let panStart = { x: 0, y: 0, sl: 0, st: 0 }

// 画布 CSS 显示尺寸:
//   actual → 原生 device 像素(width:1280px 等),超出容器即出现滚动条,用户平移查看细节;
//   fit    → 撑满容器(容器已锁真实设备宽高比),按真实比例显示,不再硬压 16:9 → 消除纵向压扁。
const canvasStyle = computed(() =>
  viewMode.value === 'actual'
    ? { width: `${deviceW.value}px`, height: `${deviceH.value}px`, maxWidth: 'none' }
    : { width: '100%', height: 'auto' }
)

let ws: WebSocket | null = null
let frameCount = 0
let fpsTimer: ReturnType<typeof setInterval> | null = null
let lastMoveSent = 0

// 自动重连:交互式登录刚创建时,服务端 chromium 还在打开登录页(数秒),
// viewer handler 会先回 409(登录页准备中)→ ws 早期关闭。此时静默重试,不打扰用户;
// 网络抖动断开也复用同一套重试。收到首帧即视为健康,重置计数。
let retryTimer: ReturnType<typeof setTimeout> | null = null
let connectionTimeoutTimer: ReturnType<typeof setTimeout> | null = null
let retryCount = 0
const maxRetries = 400
let stopped = false

function armConnectionTimeout() {
  if (connectionTimeoutTimer) clearTimeout(connectionTimeoutTimer)
  connectionTimeoutTimer = setTimeout(() => {
    if (!connected.value && !stopped) {
      errorMsg.value = '登录浏览器暂时无法打开。请点击“重新连接”；仍失败请取消后重试，或联系管理员检查浏览器服务。'
    }
  }, 20000)
}

function clearConnectionTimeout() {
  if (connectionTimeoutTimer) {
    clearTimeout(connectionTimeoutTimer)
    connectionTimeoutTimer = null
  }
}

// 显示尺寸 → 设备尺寸的换算系数。
// drawImage 时记的是后端实际 viewport 大小(可能 1280×720 或更小,移动端模拟时不同),
// 鼠标事件用 canvas 的 client rect 拿到 px,再除以 client size 拿到归一化坐标,乘 device
// size 还原。
function toDeviceCoords(e: MouseEvent): { x: number; y: number } {
  const c = canvasRef.value
  if (!c) return { x: 0, y: 0 }
  const rect = c.getBoundingClientRect()
  const nx = (e.clientX - rect.left) / rect.width
  const ny = (e.clientY - rect.top) / rect.height
  return { x: nx * deviceW.value, y: ny * deviceH.value }
}

// CDP Input.dispatchKeyEvent 的 modifiers 是一个 bitmask:
//   1=Alt, 2=Ctrl, 4=Meta(Cmd), 8=Shift
// 这里从 KeyboardEvent / MouseEvent 还原出来,跟服务端透传
function modifierBits(e: KeyboardEvent | MouseEvent): number {
  let m = 0
  if (e.altKey) m |= 1
  if (e.ctrlKey) m |= 2
  if (e.metaKey) m |= 4
  if (e.shiftKey) m |= 8
  return m
}

// CDP InputMouseButton 的字符串值:left/right/middle/none。
// MouseEvent.button: 0=left, 1=middle, 2=right
function mouseButtonName(b: number): string {
  switch (b) {
    case 1:
      return 'middle'
    case 2:
      return 'right'
    default:
      return 'left'
  }
}

function sendInput(msg: Record<string, unknown>) {
  if (!ws || ws.readyState !== WebSocket.OPEN) return
  try {
    ws.send(JSON.stringify(msg))
  } catch (e) {
    console.warn('[viewer] send input failed', e)
  }
}

function onMouseDown(e: MouseEvent) {
  // canvas tabindex=0 后,mousedown 自动让 canvas focus,后续 key 事件能拿到
  canvasRef.value?.focus()
  // 实际大小模式:中键(button=1)按住拖动 = 平移容器,绝不转发给页面。
  // ⭐左键(button=0)永远透传给远端页面 —— 拖拽点选验证码 / 滑块全靠左键拖,平移绝不能抢左键。
  if (viewMode.value === 'actual' && e.button === 1) {
    const sc = scrollRef.value
    if (sc) {
      panning.value = true
      panStart = { x: e.clientX, y: e.clientY, sl: sc.scrollLeft, st: sc.scrollTop }
    }
    return
  }
  const { x, y } = toDeviceCoords(e)
  sendInput({
    type: 'mouse',
    action: 'down',
    x,
    y,
    button: mouseButtonName(e.button),
    click_count: e.detail || 1, // dblclick 时 detail=2
    modifiers: modifierBits(e),
  })
}

function onMouseUp(e: MouseEvent) {
  if (panning.value) {
    panning.value = false
    return
  }
  const { x, y } = toDeviceCoords(e)
  sendInput({
    type: 'mouse',
    action: 'up',
    x,
    y,
    button: mouseButtonName(e.button),
    modifiers: modifierBits(e),
  })
}

function onMouseMove(e: MouseEvent) {
  // 中键平移中:按容器滚动平移,不转发 move 给页面。中键在画布外松开也能自恢复(buttons 第3位=4)。
  if (panning.value) {
    if ((e.buttons & 4) === 0) {
      panning.value = false
      return
    }
    const sc = scrollRef.value
    if (sc) {
      sc.scrollLeft = panStart.sl - (e.clientX - panStart.x)
      sc.scrollTop = panStart.st - (e.clientY - panStart.y)
    }
    return
  }
  // 节流 16ms ≈ 60fps;CDP roundtrip 大约 1-3ms,但浏览器 mousemove
  // 触发频率太高(120Hz+),不节流会把 ws 队列打爆
  const now = performance.now()
  if (now - lastMoveSent < 16) return
  lastMoveSent = now
  const { x, y } = toDeviceCoords(e)
  sendInput({
    type: 'mouse',
    action: 'move',
    x,
    y,
    button: 'none',
    modifiers: modifierBits(e),
  })
}

function onWheel(e: WheelEvent) {
  // 实际大小模式:让滚动容器吃掉滚轮做原生平移(不 preventDefault、不转发给页面)。
  if (viewMode.value === 'actual') return
  // 适应窗口模式:整页已可见,滚轮透传给远端页面滚动内容。
  e.preventDefault()
  const { x, y } = toDeviceCoords(e)
  sendInput({
    type: 'wheel',
    x,
    y,
    // CDP wheel 的 delta 单位是像素,跟原生 WheelEvent.deltaY 同义(deltaMode=0 时)
    delta_x: e.deltaX,
    delta_y: e.deltaY,
    modifiers: modifierBits(e),
  })
}

// 是否是剪贴板组合键(Ctrl/Cmd + C/V/X):不能当普通按键透传到远端,否则会触发远端浏览器
// 对"服务端剪贴板"的复制/粘贴造成错乱;改走专门的剪贴板路径。
function clipboardCombo(e: KeyboardEvent): '' | 'copy' | 'cut' | 'paste' {
  if (!(e.ctrlKey || e.metaKey)) return ''
  const k = e.key.toLowerCase()
  if (k === 'c') return 'copy'
  if (k === 'x') return 'cut'
  if (k === 'v') return 'paste'
  return ''
}

function onKeyDown(e: KeyboardEvent) {
  const combo = clipboardCombo(e)
  if (combo === 'copy' || combo === 'cut') {
    // 复制/剪切:不透传按键,改让后端读远端选区回灌本地剪贴板。
    e.preventDefault()
    sendInput({ type: combo })
    return
  }
  if (combo === 'paste') {
    // 粘贴:不 preventDefault、不透传按键,让原生 paste 事件触发 → onPaste 读剪贴板发 text。
    return
  }
  e.preventDefault()
  // 只对可打印字符设置 text,功能键留空(后端按虚拟键码 + rawKeyDown 处理)
  const printable = e.key.length === 1 && !e.ctrlKey && !e.metaKey
  sendInput({
    type: 'key',
    action: 'down',
    key: e.key,
    code: e.code,
    key_code: e.keyCode || 0, // 透传 e.keyCode(= Windows 虚拟键码),退格/回车/方向键/快捷键必需
    text: printable ? e.key : '',
    modifiers: modifierBits(e),
  })
}

function onKeyUp(e: KeyboardEvent) {
  if (clipboardCombo(e)) return // 剪贴板组合键的 keydown 已特殊处理,对应 keyup 不透传
  e.preventDefault()
  sendInput({
    type: 'key',
    action: 'up',
    key: e.key,
    code: e.code,
    key_code: e.keyCode || 0,
    modifiers: modifierBits(e),
  })
}

// 粘贴:把剪贴板文本整段发给服务端(后端走 CDP Input.insertText 直接插入聚焦的输入框)。
// 用户登录常需粘贴密码 / 短信验证码,逐字 keydown 派发不可靠 — insertText 更稳。
function onPaste(e: ClipboardEvent) {
  e.preventDefault()
  const text = e.clipboardData?.getData('text') ?? ''
  if (text) {
    sendInput({ type: 'text', text })
  }
}

// 帧解码单槽(latest-wins):解码/绘制慢于到帧时只解最新一帧。消除两类病征:①HiDPI 大帧
// 解码积压 → 画面延迟越滚越大;②多个 Image onload 竞速 → 旧帧后画、画面回跳。
// 用 img.decode()(异步、H/W 加速、promise 化可 await 保序);坏帧 decode 抛错直接丢弃。
let pendingFrame: { b64: string; dw: number; dh: number } | null = null
let painting = false

function drawFrame(b64: string, dw: number, dh: number) {
  clearConnectionTimeout()
  connected.value = true
  connectionState.value = 'connected'
  retryCount = 0
  errorMsg.value = ''
  pendingFrame = { b64, dw, dh }
  if (!painting) void paintLoop()
}

async function paintLoop() {
  painting = true
  try {
    while (pendingFrame) {
      const f = pendingFrame
      pendingFrame = null
      await paintFrame(f.b64, f.dw, f.dh)
    }
  } finally {
    painting = false
  }
}

async function paintFrame(b64: string, dw: number, dh: number) {
  const c = canvasRef.value
  if (!c) return
  // 坐标基准 = 帧的逻辑尺寸(device_width/height,CSS 像素),仅更新 deviceW/H;canvas backing
  // buffer 按 JPEG 真实像素设。二者分离以支持 HiDPI:登录 viewer 后端以 DPR=2 出帧时真实像素
  // (如 2560×…)> 逻辑尺寸(1280×…),backing 用真实像素→CSS 缩回当前框显示更清晰;
  // 坐标仍按逻辑尺寸换算(toDeviceCoords 乘 deviceW/H),点击/滑块坐标不受 DPR 影响。
  if (dw > 0 && dh > 0 && (deviceW.value !== dw || deviceH.value !== dh)) {
    deviceW.value = dw
    deviceH.value = dh
  }
  // 收到帧 = 连接健康:清掉错误提示并重置重连计数
  if (retryCount !== 0 || errorMsg.value) {
    retryCount = 0
    errorMsg.value = ''
  }
  // 后端 frame.data 是裸 base64(无 data: 前缀),前端拼 JPEG MIME
  const img = new Image()
  img.src = `data:image/jpeg;base64,${b64}`
  try {
    await img.decode()
  } catch {
    return // 坏帧丢弃,下一帧自愈
  }
  const ctx = c.getContext('2d')
  if (!ctx) return
  // backing buffer 跟随 JPEG 真实像素:高 DPR 帧→更大 backing→更清晰;取不到 natural 尺寸
  // 回退逻辑尺寸(旧行为)。直接写 c.width/height(不只改 ref):等 Vue flush 会让本帧用旧
  // backing;直接同步 DOM 保证本帧即用新尺寸。CSS 显示尺寸由 canvasStyle 控制、
  // 不随 backing 变 =「高分辨率压缩进当前框」。
  const nw = img.naturalWidth || dw
  const nh = img.naturalHeight || dh
  if (nw > 0 && nh > 0 && (canvasW.value !== nw || canvasH.value !== nh)) {
    canvasW.value = nw
    canvasH.value = nh
    c.width = nw
    c.height = nh
  }
  ctx.drawImage(img, 0, 0, c.width, c.height)
  frameCount++
}

// 建 WebSocket 连接到后端 viewer 路由。
// 路径必须以 `ws:` 或 `wss:` 开头;同源时浏览器自动带 cookie,middleware.Auth 解 JWT。
function buildWsUrl(): string {
  const loc = window.location
  const proto = loc.protocol === 'https:' ? 'wss:' : 'ws:'
  return `${proto}//${loc.host}${props.viewerPath || `/api/v1/portal/metric/login-sessions/${props.sessionId}/viewer`}`
}

// scheduleRetry 在异常断开后延时重连(静默,不打扰用户)。
function scheduleRetry() {
  if (retryTimer) clearTimeout(retryTimer)
  // 首次连接共用 onMounted 启动的计时器；已经出过画面后若断线，则从首次断线开始重新计时。
  if (!connectionTimeoutTimer) armConnectionTimeout()
  connectionState.value = 'reconnecting'
  const base = Math.min(3000, 500 * Math.pow(1.5, Math.min(retryCount, 5)))
  const delay = Math.min(3000, Math.max(500, Math.round(base * (0.8 + Math.random() * 0.4))))
  retryTimer = setTimeout(() => {
    if (!stopped) connect()
  }, delay)
}

// reconnect 手动重连(错误态下用户点按钮):重置计数后立即连。
function reconnect() {
  retryCount = 0
  errorMsg.value = ''
  armConnectionTimeout()
  connect()
}

function connect() {
  if (retryTimer) {
    clearTimeout(retryTimer)
    retryTimer = null
  }
  if (ws) {
    try {
      ws.close()
    } catch {
      /* noop */
    }
    ws = null
  }
  stopped = false
  connected.value = false
  connectionState.value = retryCount > 0 ? 'reconnecting' : 'connecting'

  const url = buildWsUrl()
  try {
    ws = new WebSocket(url)
  } catch (e) {
    clearConnectionTimeout()
    errorMsg.value = '无法建立浏览器连接。请点击“重新连接”；仍失败请取消后重试，或联系管理员检查浏览器服务。'
    console.error('[viewer] ws ctor failed', e)
    return
  }

  ws.onopen = () => {
    // 让 canvas 默认 focus,客户上来就能用键盘
    canvasRef.value?.focus()
  }
  ws.onmessage = (ev) => {
    try {
      const msg = JSON.parse(ev.data) as
        | { type: 'frame'; data: string; device_width: number; device_height: number }
        | { type: 'status'; status: string; message?: string }
        | { type: 'clipboard'; text: string }
      if (msg.type === 'frame') {
        drawFrame(msg.data, msg.device_width, msg.device_height)
      } else if (msg.type === 'status') {
        // captcha_cleared / closing 等,目前不展开 UI 提示,modal 层会感知 phase 变化自动切走
        console.debug('[viewer] status', msg)
      } else if (msg.type === 'clipboard') {
        // 远端选区回程:写入本地剪贴板(需安全上下文 + 用户手势,portal 同源满足)。
        if (msg.text) {
          navigator.clipboard?.writeText(msg.text).catch((e) => console.debug('[viewer] clipboard write failed', e))
        }
      }
    } catch (e) {
      console.warn('[viewer] parse message failed', e)
    }
  }
  ws.onerror = (ev) => {
    console.warn('[viewer] ws error', ev)
  }
  ws.onclose = (ev) => {
    connected.value = false
    if (stopped) return
    // 组件仍挂载时，任何关闭都可能是 Python 页面重建或网络抖动；由会话终态卸载组件来停止。
    if (retryCount < maxRetries) {
      retryCount++
      scheduleRetry()
    } else {
      errorMsg.value = `连接已断开 (code=${ev.code}),可点击重新连接`
    }
  }
}

onMounted(() => {
  armConnectionTimeout()
  connect()
  // 每秒结算一次 fps;不用 requestAnimationFrame,JPEG 帧到达频率本就低于 60Hz,
  // setInterval 简单够用
  fpsTimer = setInterval(() => {
    fps.value = frameCount
    frameCount = 0
  }, 1000)
})

onBeforeUnmount(() => {
  stopped = true
  clearConnectionTimeout()
  if (retryTimer) {
    clearTimeout(retryTimer)
    retryTimer = null
  }
  if (fpsTimer) {
    clearInterval(fpsTimer)
    fpsTimer = null
  }
  if (ws) {
    try {
      ws.close(1000)
    } catch {
      /* noop */
    }
    ws = null
  }
})
</script>

<style scoped>
.interactive-browser {
  position: relative;
  width: 100%;
  background: #1a1a1a;
  border: 1px solid var(--g-border-light, #d9d9d9);
  border-radius: var(--g-radius-md, 8px);
  overflow: hidden;
}
.connection-route {
  display: flex;
  align-items: center;
  gap: 6px;
  min-height: 36px;
  padding: 7px 12px;
  background: #e6f4ff;
  color: #0958d9;
  border-bottom: 1px solid #91caff;
  font-size: 13px;
}
.connection-route--connected {
  background: #f6ffed;
  color: #237804;
  border-bottom-color: #b7eb8f;
}
.connection-route--reconnecting {
  background: #fffbe6;
  color: #ad6800;
  border-bottom-color: #ffe58f;
}
.connection-route__location {
  opacity: 0.75;
}
/* 可滚动容器:锁真实设备宽高比(inline aspectRatio),避免首帧前高度塌陷引起 layout shift,
   且切换模式时外层高度不跳变。实际大小模式画布溢出 → 显示滚动条平移。 */
.screen-scroll {
  width: 100%;
  overflow: auto;
  background: #1a1a1a;
  line-height: 0; /* 去掉 canvas 作为 inline 元素的底部基线间隙 */
}
.screen-scroll.pannable {
  cursor: grab;
}
.screen-scroll.panning {
  cursor: grabbing;
}
/* 自定义滚动条:深色面板上更协调 */
.screen-scroll::-webkit-scrollbar {
  width: 10px;
  height: 10px;
}
.screen-scroll::-webkit-scrollbar-thumb {
  background: rgba(255, 255, 255, 0.28);
  border-radius: 6px;
}
.screen-scroll::-webkit-scrollbar-thumb:hover {
  background: rgba(255, 255, 255, 0.42);
}
.screen-scroll::-webkit-scrollbar-track {
  background: transparent;
}
.screen {
  display: block;
  /* 显示尺寸由 canvasStyle(inline)控制:fit=撑满容器,actual=原生 device 像素 */
  cursor: crosshair;
  outline: none;
}
.screen:focus {
  outline: 2px solid var(--g-primary, #1677ff);
  outline-offset: -2px;
}
.overlay {
  position: absolute;
  inset: 36px 0 0;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  background: rgba(0, 0, 0, 0.6);
  color: #fff;
  z-index: 2;
  text-align: center;
  padding: 16px;
}
.overlay.error {
  color: #ff7875;
}
.disconnected .screen {
  filter: grayscale(60%) brightness(0.5);
  cursor: default;
}
.status {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 6px 10px;
  background: #f4f6fa;
  border-top: 1px solid var(--g-border-light, #d9d9d9);
  font-size: var(--g-fs-sm, 12px);
}
.muted {
  color: var(--g-text-3, #999);
}
.spacer {
  flex: 1 1 auto;
}
.hint {
  font-size: var(--g-fs-sm, 12px);
}
.view-toggle {
  flex: 0 0 auto;
}
.mt-2 {
  margin-top: 8px;
}
</style>
