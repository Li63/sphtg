import http from './client'

// geo-pybrowser 池统计(透传子进程 /v1/pool/stats);系统状态页 + 浏览器引擎页共用。
export interface PoolSlot {
  id: number
  state: string // launching | ready | draining | dead
  contexts: number
}
export interface PoolStats {
  available: boolean
  driver: string | null // patchright | playwright
  slots: PoolSlot[]
  slot_count: number
  context_count: number
  max_slots: number
  max_total_contexts: number
}

// chromium 状态(透传子进程 /v1/chromium/status)。
export interface PyChromiumStatus {
  chromium_path: string
  pool_available: boolean
}

// /sys/pybrowser/stats 汇总:子进程未启用/不健康时只回 enabled/healthy(不报 500)。
export interface PyBrowserStats {
  enabled: boolean
  healthy: boolean
  pool?: PoolStats
  pool_error?: string
  chromium?: PyChromiumStatus
  chromium_error?: string
}

// geo-pybrowser 二进制「运行期获取/更新」状态机(节点从中心拉取 Python 引擎的进度)。
// json key 对齐后端 pybrowser.DistStatus。
export type PyDistState = 'idle' | 'checking' | 'downloading' | 'verifying' | 'extracting' | 'ready' | 'failed'
export interface PyDistStatus {
  state: PyDistState
  message: string
  /** explicit | cache | local_archive | central | dist_url | external */
  source: string
  bin_path: string
  /** 当前缓存所用 archive 的 sha256(短展示用前 12 位) */
  sha256: string
  /** 已下载字节(downloading 阶段) */
  received: number
  /** 总字节(0=未知) */
  total: number
  /** 0~100;total 未知时为 0 */
  percent: number
  /** 周期复检发现中心有新版、但尚未应用(常因有活跃任务) */
  update_available: boolean
  started_at: string
  updated_at: string
}
// /sys/pybrowser/dist-status:dist 为状态机,外层带 enabled/healthy 便于前端裁剪。
export interface PyBrowserDistResp {
  enabled: boolean
  healthy: boolean
  dist: PyDistStatus
}

// browser_engine flag(动作×租户×平台 + 影子)。items 的 key 见后端 browserengine.settings。
export interface BrowserEngineFlags {
  category: string
  items: Record<string, string>
}

// 自媒体平台 code→中文名(引擎路由覆盖面板下拉源;来自后端静态 spec)。
export interface PlatformOption {
  code: string
  name: string
}

export const browserApi = {
  /** geo-pybrowser 子进程健康 + 池统计 + chromium 状态。 */
  stats() {
    return http.get<PyBrowserStats>('/api/v1/admin/sys/pybrowser/stats')
  },
  /** geo-pybrowser 二进制「运行期获取/更新」状态机(拉取进度/来源/版本/失败原因)。 */
  distStatus() {
    return http.get<PyBrowserDistResp>('/api/v1/admin/sys/pybrowser/dist-status')
  },
  /** 主动检查中心新版并按需重拉 + 热重启(异步;轮询 distStatus 看进度)。 */
  refreshDist() {
    return http.post<{ ok: boolean }>('/api/v1/admin/sys/pybrowser/refresh')
  },
  /** browser_engine 全部 flag 当前值。 */
  getFlags() {
    return http.get<BrowserEngineFlags>('/api/v1/admin/sys/browser-engine')
  },
  /** 写单个 flag(热刷新,resolver 5s 内生效);value 取值/JSON 形态后端校验。 */
  setFlag(key: string, value: string) {
    return http.put<{ ok: boolean; key: string; value: string }>('/api/v1/admin/sys/browser-engine', {
      key,
      value,
    })
  },
  /** 自媒体平台 code→中文名(引擎覆盖下拉源;测评平台另走 /admin/metric/rules)。 */
  selfmediaPlatforms() {
    return http.get<{ items: PlatformOption[] }>('/api/v1/admin/sys/selfmedia-platforms')
  },
}

// flag key 常量(与后端 browserengine.settings.go 一一对应)。
export const ENGINE_KEYS = {
  metricDefault: 'metric_default',
  selfmediaDefault: 'selfmedia_default',
  metricShadow: 'metric_shadow',
  metricPlatform: 'metric_platform_overrides',
  selfmediaPlatform: 'selfmedia_platform_overrides',
  metricTenant: 'metric_tenant_overrides',
  selfmediaTenant: 'selfmedia_tenant_overrides',
  metricTenantPlatform: 'metric_tenant_platform_overrides',
  selfmediaTenantPlatform: 'selfmedia_tenant_platform_overrides',
} as const
