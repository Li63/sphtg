<!--
  SelfMediaBrowserViewer.vue — 自媒体发文用的远程浏览器画面。

  改编自 metric/MetricInteractiveBrowser.vue,帧协议 / canvas 渲染 / 坐标换算与之逐字
  保持一致(后端 viewer.go 是同一套协议)。两点差异:
    1. wsUrl 由 prop 传入(登录画面 / 发布画面用不同 viewer 端点)
    2. readonly prop:
       - false(登录):转发鼠标/键盘/滚轮/粘贴(用户在画面里自助登录)
       - true(发布):只渲染帧,绝不挂输入监听、绝不发任何输入消息(只读旁观)

  架构(对应后端 prober/viewer.go):
    本组件 <WebSocket> Go 后端 <CDP screencast/Input> chromium
    收 JPEG 帧 → drawImage 到 canvas;(非只读时)捕鼠标键盘 → 转 CDP 协议 JSON 发回

  坐标系:canvas 显示尺寸可任意(撑满容器),服务端 viewport 固定分辨率,鼠标事件按比例
  还原到 device 尺寸再发(drawImage 时记下「上一帧的 device_width/height」)。
-->
<template>
  <div ref="rootRef" class="sm-browser" :class="{ disconnected: !connected, readonly, 'has-route': !!networkRoute }">
    <div v-if="networkRoute" class="connection-route" :class="`connection-route--${connectionState}`">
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
    <!-- 可滚动容器:适应窗口模式画布填满(无滚动);实际大小模式画布按原生像素溢出 → 滚动条/滚轮/中键拖动平移。 -->
    <div
      ref="scrollRef"
      class="screen-scroll"
      :class="{ pannable: viewMode === 'actual', panning }"
      :style="{ aspectRatio: `${deviceW} / ${deviceH}` }"
    >
      <canvas
        ref="canvasRef"
        class="screen"
        :class="{ 'screen--readonly': readonly }"
        :tabindex="readonly ? -1 : 0"
        width="1280"
        height="720"
        :style="canvasStyle"
        @mousedown="onMouseDown"
        @mousemove="onMouseMove"
        @mouseup="onMouseUp"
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
      <span v-if="readonly" class="muted readonly-hint">· 只读画面</span>
      <span v-else class="interactive-hint">· 可交互操作</span>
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
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import type { NetworkRoute } from '@/api/selfMedia'

const props = withDefaults(
  defineProps<{
    /** viewer WebSocket 地址(ws:/wss:// 开头),由调用方按登录/发布端点构造 */
    wsUrl: string
    /** true=只读(发布旁观,不转发输入);false=可交互(登录/人工介入) */
    readonly?: boolean
    networkRoute?: NetworkRoute
  }>(),
  { readonly: false },
)

const emit = defineEmits<{
  (e: 'modeChange', readonly: boolean): void
}>()

const rootRef = ref<HTMLDivElement | null>(null)
const scrollRef = ref<HTMLDivElement | null>(null)
const canvasRef = ref<HTMLCanvasElement | null>(null)
// Canvas backing buffer 只在收到帧时直接更新 DOM。不能再把 width/height 绑定到响应式
// 状态：screencast 与截图兜底帧可能相差几个像素，Vue 在绘制后的属性 patch 会清空画布，
// 表现为状态栏持续有 fps、画面却始终全黑。
const deviceW = ref(1280)
const deviceH = ref(720)
// 同一 viewer 会话的逻辑视口必须稳定。screencast/截图兜底偶尔会回传
// 不同尺寸，若每帧都改 aspect-ratio，用户会看到窗口不断放大缩小。
// 因此锁定本会话首个有效尺寸；只在 wsUrl 切换到新会话时重置。
let geometryLocked = false
const fps = ref(0)
const connected = ref(false)
const errorMsg = ref('')
const connectionState = ref<'connecting' | 'connected' | 'reconnecting'>('connecting')
const connectionText = computed(() => {
  const route = props.networkRoute
  if (!route) return '正在建立远程连接'
  if (route.mode === 'direct') return '服务器直连（未使用代理）'
  const ip = route.proxy?.ip || '未知'
  if (connectionState.value === 'connected') return `远程连接已建立 · 代理 IP：${ip}`
  if (connectionState.value === 'reconnecting') return `代理 IP：${ip} · 画面连接中断，正在重连`
  return `正在通过代理 ${ip} 建立远程连接`
})

// 视图模式:fit=适应窗口(整页缩放进容器,看全局);actual=实际大小(原生 1:1,滚动平移看清细节)。
// 平移(中键/滚轮/滚动条)是纯查看操作,只读旁观与可交互登录都适用;左键在只读下本就不透传,无 captcha 冲突。
const viewMode = ref<'fit' | 'actual'>('fit')
const panning = ref(false) // 实际大小模式下按住中键拖动平移中
let panStart = { x: 0, y: 0, sl: 0, st: 0 }

// 画布 CSS 显示尺寸:actual → 原生 device 像素(超出容器即出现滚动条平移);
// fit → 撑满容器(容器已锁真实设备宽高比),不再硬压 16:9 → 消除纵向压扁。
const canvasStyle = computed(() =>
  viewMode.value === 'actual'
    ? { width: `${deviceW.value}px`, height: `${deviceH.value}px`, maxWidth: 'none' }
    : { width: '100%', height: 'auto' }
)

let ws: WebSocket | null = null
let frameCount = 0
let fpsTimer: ReturnType<typeof setInterval> | null = null
let lastMoveSent = 0

// 自动重连:会话刚创建时,服务端 chromium 还在打开登录页(数秒),viewer handler 会先回 409
// → ws 早期关闭。此时静默重试,不打扰用户;网络抖动断开也复用同一套重试。收到首帧即视为健康。
let retryTimer: ReturnType<typeof setTimeout> | null = null
let retryCount = 0
// ~1.2s/次,约 72s:除 chromium 启动 + 登录页加载外,还要覆盖发布记录刚转 running 时
// 「先做图片本地化、后开浏览器页面」的窗口(viewer 在页面就绪前会一直收到 409)。
const maxRetries = 400
let stopped = false

// 显示尺寸 → 设备尺寸的换算:鼠标事件用 canvas 的 client rect 拿到 px,再除以 client size
// 拿到归一化坐标,乘 device size 还原。
function toDeviceCoords(e: MouseEvent): { x: number; y: number } {
  const c = canvasRef.value
  if (!c) return { x: 0, y: 0 }
  const rect = c.getBoundingClientRect()
  const nx = (e.clientX - rect.left) / rect.width
  const ny = (e.clientY - rect.top) / rect.height
  return { x: nx * deviceW.value, y: ny * deviceH.value }
}

// CDP Input.dispatchKeyEvent 的 modifiers bitmask:1=Alt 2=Ctrl 4=Meta 8=Shift。
function modifierBits(e: KeyboardEvent | MouseEvent): number {
  let m = 0
  if (e.altKey) m |= 1
  if (e.ctrlKey) m |= 2
  if (e.metaKey) m |= 4
  if (e.shiftKey) m |= 8
  return m
}

// CDP InputMouseButton 字符串:left/right/middle/none。MouseEvent.button: 0=left,1=middle,2=right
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
  // 只读模式绝不发输入;非 OPEN 也直接丢弃
  if (props.readonly) return
  if (!ws || ws.readyState !== WebSocket.OPEN) return
  try {
    ws.send(JSON.stringify(msg))
  } catch (e) {
    console.warn('[sm-viewer] send input failed', e)
  }
}

function onMouseDown(e: MouseEvent) {
  // 实际大小模式:中键(button=1)按住拖动 = 平移容器(纯查看,只读/可交互都支持;不转发给页面)。
  // ⭐左键永远留给页面(可交互时透传拖拽点选验证码/滑块;只读时本就不转发),平移绝不抢左键。
  if (viewMode.value === 'actual' && e.button === 1) {
    e.preventDefault()
    const sc = scrollRef.value
    if (sc) {
      panning.value = true
      panStart = { x: e.clientX, y: e.clientY, sl: sc.scrollLeft, st: sc.scrollTop }
    }
    return
  }
  if (props.readonly) return
  e.preventDefault()
  // canvas tabindex=0 后,mousedown 自动让 canvas focus,后续 key 事件能拿到
  canvasRef.value?.focus()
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
  if (props.readonly) return
  e.preventDefault()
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
  // 中键平移中:按容器滚动平移,不转发 move。中键在画布外松开也能自恢复(buttons 第3位=4)。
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
  if (props.readonly) return
  e.preventDefault()
  // 节流 16ms ≈ 60fps;不节流会把 ws 队列打爆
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
  // 实际大小模式:让滚动容器吃掉滚轮做原生平移(只读/可交互都适用),不 preventDefault、不转发。
  if (viewMode.value === 'actual') return
  if (props.readonly) return
  e.preventDefault()
  const { x, y } = toDeviceCoords(e)
  sendInput({
    type: 'wheel',
    x,
    y,
    delta_x: e.deltaX,
    delta_y: e.deltaY,
    modifiers: modifierBits(e),
  })
}

// 是否是剪贴板组合键(Ctrl/Cmd + C/V/X):这些键不能当普通按键透传到远端,
// 否则会触发远端浏览器对"服务端剪贴板"的复制/粘贴(服务端剪贴板为空或陈旧)造成错乱。
function clipboardCombo(e: KeyboardEvent): '' | 'copy' | 'cut' | 'paste' {
  if (!(e.ctrlKey || e.metaKey)) return ''
  const k = e.key.toLowerCase()
  if (k === 'c') return 'copy'
  if (k === 'x') return 'cut'
  if (k === 'v') return 'paste'
  return ''
}

function onKeyDown(e: KeyboardEvent) {
  if (props.readonly) return
  const combo = clipboardCombo(e)
  if (combo === 'copy' || combo === 'cut') {
    // 复制/剪切:不透传按键,改让后端读远端选区回灌本地剪贴板。
    e.preventDefault()
    sendInput({ type: combo })
    return
  }
  if (combo === 'paste') {
    // 粘贴:不 preventDefault、不透传按键,让浏览器原生 paste 事件触发 → onPaste 读剪贴板发 text。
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
  if (props.readonly) return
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
function onPaste(e: ClipboardEvent) {
  if (props.readonly) return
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
  if (!geometryLocked && dw > 0 && dh > 0) {
    deviceW.value = dw
    deviceH.value = dh
    geometryLocked = true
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
  // 回退逻辑尺寸(旧行为)。直接更新 DOM backing buffer，模板只提供初始尺寸，避免 Vue
  // 在绘制后再次 patch width/height 清空画布。CSS 显示尺寸由 canvasStyle 控制、不随
  // backing 变 =「高分辨率压缩进当前框」。
  const nw = img.naturalWidth || dw
  const nh = img.naturalHeight || dh
  if (nw > 0 && nh > 0 && (c.width !== nw || c.height !== nh)) {
    c.width = nw
    c.height = nh
  }
  ctx.drawImage(img, 0, 0, c.width, c.height)
  frameCount++
}

// scheduleRetry 异常断开后延时重连(静默)。
function scheduleRetry() {
  if (retryTimer) clearTimeout(retryTimer)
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

  const url = props.wsUrl
  if (!url) {
    errorMsg.value = '缺少连接地址'
    return
  }
  try {
    ws = new WebSocket(url)
  } catch (e) {
    errorMsg.value = '无法建立连接,请刷新页面重试'
    console.error('[sm-viewer] ws ctor failed', e)
    return
  }

  ws.onopen = () => {
    // 可交互模式下让 canvas 默认 focus,用户上来就能用键盘
    if (!props.readonly) canvasRef.value?.focus()
  }
  ws.onmessage = (ev) => {
    try {
      const msg = JSON.parse(ev.data) as
        | { type: 'frame'; data: string; device_width: number; device_height: number }
        | { type: 'status'; status: string; message?: string; readonly?: boolean }
        | { type: 'clipboard'; text: string }
      if (msg.type === 'frame') {
        drawFrame(msg.data, msg.device_width, msg.device_height)
      } else if (msg.type === 'status') {
        console.debug('[sm-viewer] status', msg)
        if (msg.status === 'mode_changed') {
          emit('modeChange', Boolean(msg.readonly))
        }
      } else if (msg.type === 'clipboard') {
        // 远端选区回程:写入本地剪贴板(需安全上下文 + 用户手势,portal 同源满足)。
        if (msg.text) {
          navigator.clipboard?.writeText(msg.text).catch((e) => console.debug('[sm-viewer] clipboard write failed', e))
        }
      }
    } catch (e) {
      console.warn('[sm-viewer] parse message failed', e)
    }
  }
  ws.onerror = (ev) => {
    console.warn('[sm-viewer] ws error', ev)
  }
  ws.onclose = (ev) => {
    connected.value = false
    if (stopped) return
    // 组件仍挂载时持续恢复；会话终态或弹窗关闭会卸载/停止组件。
    if (retryCount < maxRetries) {
      retryCount++
      scheduleRetry()
    } else {
      errorMsg.value = `连接已断开 (code=${ev.code}),可点击重新连接`
    }
  }
}

// readonly 变化(如人工介入暂停/恢复)时动态同步焦点:切为可交互自动聚焦,切回只读释放焦点。
watch(
  () => props.readonly,
  (ro, prevRo) => {
    if (ro) {
      canvasRef.value?.blur()
    } else if (prevRo) {
      nextTick(() => {
        canvasRef.value?.focus()
      })
    }
  },
)

// wsUrl 变化(切换会话 / 记录)时重连。
watch(
  () => props.wsUrl,
  () => {
    retryCount = 0
    geometryLocked = false
    deviceW.value = 1280
    deviceH.value = 720
    connect()
  },
)

onMounted(() => {
  connect()
  // 每秒结算一次 fps
  fpsTimer = setInterval(() => {
    fps.value = frameCount
    frameCount = 0
  }, 1000)
})

onBeforeUnmount(() => {
  stopped = true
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
.sm-browser {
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
/* 可滚动容器:锁真实设备宽高比(inline aspectRatio)避免 layout shift,切换模式时外层高度不跳变。 */
.screen-scroll {
  width: 100%;
  overflow: auto;
  background: #1a1a1a;
  line-height: 0; /* 去掉 canvas inline 底部基线间隙 */
}
.screen-scroll.pannable {
  cursor: grab;
}
.screen-scroll.panning {
  cursor: grabbing;
}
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
.screen--readonly {
  cursor: default;
}
.screen:focus {
  outline: 2px solid var(--g-primary, #1677ff);
  outline-offset: -2px;
}
.screen--readonly:focus {
  outline: none;
}
.overlay {
  position: absolute;
  inset: 0;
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
.has-route .overlay {
  inset: 36px 0 0;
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
.readonly-hint {
  font-style: normal;
}
.interactive-hint {
  color: var(--g-primary, #1677ff);
  font-weight: var(--g-fw-medium, 500);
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
