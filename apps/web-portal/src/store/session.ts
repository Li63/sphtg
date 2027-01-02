import { reactive } from 'vue'
import { api, getBrandHost, getStoredToken, setBrandHost, setStoredToken } from '@/api/client'

export interface UserInfo {
  id: number
  username: string
  role: 'admin' | 'agent' | 'merchant'
  display_name: string
  agent_type?: 'normal' | 'oem' | null
  merchant_id?: number | null
  agent_id?: number | null
  impersonated_by?: string | null
}

export interface BrandConfig {
  brand_name: string
  domain: string
  icp_no: string
  login_title: string
  brand_logo_url: string
  login_logo_url: string
  favicon_url: string
  login_banner_url: string
  login_image_url?: string
  login_bg_url: string
  bg_opacity: number
  portal_hint?: string
  demo_mode?: boolean
}

export interface OpenTab {
  path: string
  title: string
}

export interface ToastItem {
  id: number
  kind: 'info' | 'success' | 'warn' | 'error'
  message: string
}

const BACKUP_TOKEN_KEY = 'laike_parent_token'

export const session = reactive({
  user: null as UserInfo | null,
  brand: {
    brand_name: '来客营销伴侣',
    domain: 'localhost',
    icp_no: '晋ICP备演示号',
    login_title: '企业营销增长伴侣工作台',
    brand_logo_url: '',
    login_logo_url: '',
    favicon_url: '',
    login_banner_url: '',
    login_bg_url: '',
    bg_opacity: 0.15,
    demo_mode: false,
  } as BrandConfig,
  merchantSummary: null as any,
  tabs: [] as OpenTab[],
  dark: localStorage.getItem('laike_dark') === '1',
  sidebarCollapsed: false,
  toasts: [] as ToastItem[],
  loadingMe: false,
})

let toastSeq = 1

export function pushToast(message: string, kind: ToastItem['kind'] = 'info') {
  const id = toastSeq++
  session.toasts.push({ id, kind, message })
  setTimeout(() => {
    const idx = session.toasts.findIndex((t) => t.id === id)
    if (idx >= 0) session.toasts.splice(idx, 1)
  }, 3600)
}

export function applyDark(dark: boolean) {
  session.dark = dark
  localStorage.setItem('laike_dark', dark ? '1' : '0')
  document.documentElement.classList.toggle('dark', dark)
}

applyDark(session.dark)

export async function loadBrandConfig(host?: string) {
  if (host !== undefined) setBrandHost(host)
  const targetHost = getBrandHost()
  try {
    const data = await api.get<BrandConfig>('/api/v1/public/brand-config', { host: targetHost })
    if (data) {
      Object.assign(session.brand, data)
      document.title = `${data.brand_name || '来客营销伴侣'} · 工作台`
      if (data.favicon_url) {
        let link = document.querySelector("link[rel~='icon']") as HTMLLinkElement | null
        if (!link) {
          link = document.createElement('link')
          link.rel = 'icon'
          document.head.appendChild(link)
        }
        link.href = data.favicon_url
      }
    }
  } catch {
    // keep default brand if API unreachable
  }
}

export async function fetchMe(): Promise<UserInfo | null> {
  if (!getStoredToken()) {
    session.user = null
    return null
  }
  session.loadingMe = true
  try {
    const data = await api.get<any>('/api/v1/auth/me')
    session.user = data.user || data
    if (session.user?.role === 'merchant') {
      await refreshMerchantSummary()
    } else {
      session.merchantSummary = null
    }
    return session.user
  } catch {
    setStoredToken('')
    session.user = null
    return null
  } finally {
    session.loadingMe = false
  }
}

export async function refreshMerchantSummary() {
  if (session.user?.role !== 'merchant') return
  try {
    session.merchantSummary = await api.get('/api/v1/merchant/workspace')
  } catch {
    // ignore
  }
}

export async function login(username: string, password: string, portal?: string) {
  const data = await api.post<{ access_token: string; user: UserInfo }>('/api/v1/auth/login', {
    username,
    password,
    portal,
  })
  setStoredToken(data.access_token)
  localStorage.removeItem(BACKUP_TOKEN_KEY)
  session.user = data.user
  session.tabs = []
  if (data.user.role === 'merchant') {
    await refreshMerchantSummary()
  }
  return data.user
}

export async function startImpersonate(target_type: 'agent' | 'merchant', target_id: number, reason: string) {
  const curToken = getStoredToken()
  if (curToken && !localStorage.getItem(BACKUP_TOKEN_KEY)) {
    localStorage.setItem(BACKUP_TOKEN_KEY, curToken)
  }
  const data = await api.post<{ access_token: string; user?: UserInfo }>('/api/v1/auth/impersonate', {
    target_type,
    target_id,
    reason,
  })
  setStoredToken(data.access_token)
  session.tabs = []
  await fetchMe()
  pushToast(`已进入一键代查模式（请勿提交未授权收费任务）`, 'warn')
}

export async function exitImpersonate() {
  const parent = localStorage.getItem(BACKUP_TOKEN_KEY)
  if (parent) {
    setStoredToken(parent)
    localStorage.removeItem(BACKUP_TOKEN_KEY)
    session.tabs = []
    await fetchMe()
    pushToast('已退出代查模式，返回原后台账号', 'success')
  }
}

export function logout() {
  api.post('/api/v1/auth/logout', {}).catch(() => {})
  setStoredToken('')
  localStorage.removeItem(BACKUP_TOKEN_KEY)
  session.user = null
  session.merchantSummary = null
  session.tabs = []
}

export function registerTab(path: string, title: string) {
  if (!path || path === '/login') return
  if (!session.tabs.some((t) => t.path === path)) {
    session.tabs.push({ path, title })
  }
}

export function closeTab(path: string) {
  const idx = session.tabs.findIndex((t) => t.path === path)
  if (idx >= 0) session.tabs.splice(idx, 1)
}
