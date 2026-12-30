import http from './client'

export interface ChromiumStatus {
  state: 'idle' | 'probing' | 'downloading' | 'ready' | 'failed'
  message: string
  bin_path: string
  /** explicit / system / npm / google / downloaded */
  source: string
  /** RFC3339 时间字符串,空 = 还未启动过 */
  started_at: string
}

// 内置 embedding 模型(bge-small-zh + onnxruntime)安装状态。
//
// 跟 Chromium 同形态:state 五种,UI 渲染逻辑可复用;新增 progress 字段反映
// 当前活跃资产(model / runtime)的字节级下载进度。
export interface EmbedderStatus {
  /** needs_config = 缺必要 admin 配置(如国内场景缺 model_url);跟 failed 区分,前端不报红 */
  state: 'idle' | 'probing' | 'downloading' | 'ready' | 'failed' | 'needs_config'
  message?: string
  model_id: string
  model_dim: number
  model_dir?: string
  runtime_path?: string
  /** 实际命中的镜像 Label */
  source?: string
  started_at?: string
  updated_at?: string
  /** 当前活跃 asset 的进度;ready/failed 时通常为 null */
  progress?: {
    asset_id: string
    asset_name: string
    source: string
    received: number
    total: number
    percent: number
  } | null
  /** 当前 GOOS/GOARCH 是否在支持列表 */
  supported_platform: boolean
  platform: string
  /** 当前 admin 配置的 GitHub 加速器 host;空 = 用默认 */
  gh_proxy_host?: string
  /** 服务端硬编码的默认值,前端 placeholder/重置用 */
  gh_proxy_host_default?: string
  /** admin 配置的自定义模型 URL;空 = 用 Qdrant GCS 官方源 */
  model_url?: string
  /** admin 配置的自定义 onnxruntime URL;空 = 用 GitHub release + 加速器 */
  onnxruntime_url?: string
}

export interface SysStatusResp {
  version: { version: string; build_tag: string; commit: string; build_time: string }
  time: string
  schema: { version?: number; dirty?: boolean; error?: string }
  db: { ok: boolean; error?: string; open?: number; in_use?: number; idle?: number; wait_dur?: string }
  redis: { ok: boolean; error?: string }
  worker: { current_concurrency: number }
  platforms: string[]
  chromium?: ChromiumStatus
  embedder?: EmbedderStatus
}

export interface MissingLib {
  so_name: string
  apt_package?: string
  yum_package?: string
  apk_package?: string
  /** 备注,如 Windows 上的 VC++ Redistributable 下载链接 */
  note?: string
}
export interface DistroInfo {
  id: string
  package_manager: string
  pretty_name: string
  needs_sudo: boolean
}
export interface ChromiumPreflight {
  ok: boolean
  distro: DistroInfo
  missing: MissingLib[]
  install_cmd: string
  can_auto_fix: boolean
  checked_at: string
  ld_output?: string
}
// EmbedderPreflight 结构与 ChromiumPreflight 完全同构(missing 多个 note 字段)。
export type EmbedderPreflight = ChromiumPreflight

export interface InstallProgress {
  running: boolean
  success: boolean
  started_at?: string
  ended_at?: string
  command?: string
  output?: string
  error?: string
}

// ── 自有域名 HTTPS 一键装置 ──────────────────────────────
export interface CustomDomainCheck {
  key: string
  label: string
  ok: boolean
  detail: string
  /** true = 一键配置能自动修这项 */
  fixable: boolean
}
export interface CustomDomainPreflight {
  os: string
  baota: boolean
  root: boolean
  nginx_bin: string
  include_dir: string
  acme_email: string
  cname_target: string
  checks: CustomDomainCheck[]
  all_ready: boolean
  checked_at: string
}
export interface CustomDomainProvisionResp {
  ok: boolean
  notes: string[]
  reconcile_running: boolean
  acme_setup_started: boolean
  cname_target: string
  error?: string
}

export const sysStatusApi = {
  get() {
    return http.get<SysStatusResp>('/api/v1/admin/sys/status')
  },

  // ── Chromium ─────────────────────────────────────
  reinstallChromium() {
    return http.post<{ ok: boolean }>('/api/v1/admin/sys/chromium/reinstall')
  },
  preflightChromium() {
    return http.get<ChromiumPreflight>('/api/v1/admin/sys/chromium/preflight')
  },
  installChromiumDeps() {
    return http.post<{ ok: boolean; command?: string; note?: string }>('/api/v1/admin/sys/chromium/install-deps')
  },
  installDepsProgress() {
    return http.get<InstallProgress>('/api/v1/admin/sys/chromium/install-deps/progress')
  },

  // ── Embedder(内置 embedding 模型) ──────────────
  reinstallEmbedder() {
    return http.post<{ ok: boolean }>('/api/v1/admin/sys/embedder/reinstall')
  },
  preflightEmbedder() {
    return http.get<EmbedderPreflight>('/api/v1/admin/sys/embedder/preflight')
  },
  installEmbedderDeps() {
    return http.post<{ ok: boolean; command?: string; note?: string }>('/api/v1/admin/sys/embedder/install-deps')
  },
  embedderInstallDepsProgress() {
    return http.get<InstallProgress>('/api/v1/admin/sys/embedder/install-deps/progress')
  },
  /**
   * 修改任意 embedder setting(空 value = 重置为默认值)。
   *
   * 可改 key:
   *   - "gh_proxy_host"    GitHub 加速器,默认 https://cdn.gh-proxy.org
   *   - "model_url"        自定义模型 .tar.gz URL,空 = 用 Qdrant GCS
   *   - "onnxruntime_url"  自定义 onnxruntime 归档 URL,空 = 用 GitHub release + 加速器
   *
   * 立即生效;通常改完点"重新安装"复试下载。
   */
  setEmbedderSetting(key: 'gh_proxy_host' | 'model_url' | 'onnxruntime_url', value: string) {
    return http.post<{
      ok: boolean
      key: string
      value: string
      effective: string
      /** model_url 由空→非空时后端会自动 Reinstall;前端据此 toast 不同提示 */
      auto_triggered?: boolean
    }>('/api/v1/admin/sys/embedder/setting', { key, value })
  },

  // ── 自有域名 HTTPS 一键装置(stock nginx 变量证书 + acme 自动签 + 对账) ──
  preflightCustomDomain() {
    return http.get<CustomDomainPreflight>('/api/v1/admin/sys/customdomain/preflight')
  },
  /** 一键配置:同步装 nginx 站点/目录/权限 + 热启用对账,异步装 acme。body 可带邮箱/靶点先落库。 */
  provisionCustomDomain(body?: { acme_email?: string; cname_target?: string }) {
    return http.post<CustomDomainProvisionResp>('/api/v1/admin/sys/customdomain/provision', body || {})
  },
  customDomainProvisionProgress() {
    return http.get<InstallProgress>('/api/v1/admin/sys/customdomain/provision/progress')
  },
  setCNAMETarget(target: string) {
    return http.post<{ ok: boolean; target: string }>('/api/v1/admin/sys/customdomain/cname-target', { target })
  },
  setACMEEmail(email: string) {
    return http.post<{ ok: boolean; email: string }>('/api/v1/admin/sys/customdomain/acme-email', { email })
  },
}
