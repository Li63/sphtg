import 'virtual:uno.css'
import 'ant-design-vue/dist/reset.css'
import './styles/tokens.css'

import { createApp } from 'vue'
import { createPinia } from 'pinia'
import Antd from 'ant-design-vue'

import App from './App.vue'
import router from './router'
import { installCloseGuard } from './plugins/guardClose'

const LS_KEY = 'geo:last-reload'

export function safeReload(reason: string): boolean {
  try {
    const last = Number(sessionStorage.getItem(LS_KEY) || '0')
    const now = Date.now()
    if (now - last < 5000) {
      console.warn('[geo-admin] safeReload throttled, last reload', now - last, 'ms ago. reason:', reason)
      return false
    }
    sessionStorage.setItem(LS_KEY, String(now))
    console.warn('[geo-admin] safeReload triggered:', reason)
    window.location.reload()
    return true
  } catch {
    return false
  }
}

function isChunkLoadErr(err: unknown): boolean {
  const s = err instanceof Error ? err.message + (err.stack || '') : String(err)
  return /Failed to fetch dynamically imported module|Loading chunk.*failed|Importing a module script failed/i.test(s)
}

// isBenignBrowserNoise:ResizeObserver loop 等良性警告,antd 组件会偶发触发。
function isBenignBrowserNoise(err: unknown): boolean {
  const s = err instanceof Error ? err.message : String(err)
  return /ResizeObserver loop|Script error\.?$|Non-Error promise rejection captured/i.test(s)
}

// isHandledHttpError:axios 抛出的 HTTP 错误已被响应拦截器统一处理(toast/跳登录),属业务错误,
// 绝不能因某个调用方漏了 .catch 就被全局 unhandledrejection 升级成整页「页面加载失败」白屏。
function isHandledHttpError(err: unknown): boolean {
  if (!err || typeof err !== 'object') return false
  const e = err as Record<string, unknown>
  return e.isAxiosError === true || (!!e.config && (!!e.request || !!e.response))
}

function renderFatal(err: unknown) {
  if (isBenignBrowserNoise(err)) {
    console.debug('[geo-admin] benign noise (ignored):', err)
    return
  }
  if (isChunkLoadErr(err)) {
    if (safeReload('chunk load failed: ' + String(err))) return
  }
  const el = document.getElementById('app')
  const msg = err instanceof Error ? err.stack || err.message : String(err)
  if (el && !el.querySelector('.fatal-panel')) {
    const escape = (s: string) =>
      s.replace(/[<>&]/g, (c) => ({ '<': '&lt;', '>': '&gt;', '&': '&amp;' })[c] || c)
    el.innerHTML = `
      <div class="fatal-panel" style="padding:32px;max-width:900px;margin:40px auto;font-family:sans-serif;color:#0f172a;">
        <h2 style="color:#dc2626;margin-bottom:16px;">页面加载失败</h2>
        <p style="color:#334155;margin-bottom:16px;">浏览器可能缓存了旧版本前端文件。先点「清缓存并刷新」一次,如果仍失败请用浏览器硬刷(Ctrl+Shift+R / Cmd+Shift+R)。</p>
        <pre style="background:#fef2f2;padding:16px;overflow:auto;border:1px solid #fecaca;border-radius:8px;font-size:12px;">${escape(msg)}</pre>
        <div style="margin-top:16px;display:flex;gap:8px;">
          <button onclick="sessionStorage.clear(); location.reload()" style="padding:8px 16px;background:#1e40af;color:#fff;border:0;border-radius:8px;cursor:pointer;">清缓存并刷新</button>
          <button onclick="location.href='/admin/login'" style="padding:8px 16px;background:#fff;color:#334155;border:1px solid #cbd5e1;border-radius:8px;cursor:pointer;">回登录页</button>
        </div>
      </div>`
  }
  console.error('[geo-admin] fatal:', err)
}

window.addEventListener('error', (e) => {
  if (typeof e.message === 'string' && isBenignBrowserNoise(e.message)) {
    e.stopImmediatePropagation()
    return
  }
  renderFatal(e.error || e.message)
})
window.addEventListener('unhandledrejection', (e) => {
  if (isHandledHttpError(e.reason)) {
    console.debug('[geo-admin] ignored handled HTTP rejection:', e.reason)
    return
  }
  renderFatal(e.reason)
})

try {
  const app = createApp(App)
  app.config.errorHandler = (err) => console.error('[geo-admin] vue error:', err)
  app.use(createPinia())
  app.use(router)
  app.use(Antd)
  // 全局防误触:弹窗遮罩不可点关 + 关闭动作二次确认(须在 use(Antd) 之后覆盖注册)
  installCloseGuard(app)
  app.mount('#app')
  // eslint-disable-next-line no-console
  console.log('[geo-admin] mounted ok')
} catch (e) {
  renderFatal(e)
}
