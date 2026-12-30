import http from './client'

// 自定义站点接入类型(设计稿 docs/custom-site-publish-design.md)。
// pbootcms/eyoucms = 我方官方 PHP 接入插件(下载后上传到网站根目录),传输协议同 webhook。
export type CustomSiteType = 'wordpress' | 'pbootcms' | 'eyoucms' | 'webhook' | 'city_cluster'

// CMS 插件类型(共用「插件地址 + 通信密钥 + 默认栏目」表单形态)。
export function isCmsType(t: string): t is 'pbootcms' | 'eyoucms' {
  return t === 'pbootcms' || t === 'eyoucms'
}

// SiteConfig 一行 = 企业配置的一个自有网站。凭据密文绝不下发;has_credential 派生指示是否已配置。
export interface CustomSite {
  id: number
  seq_no: number
  name: string
  home_url: string
  site_type: CustomSiteType
  cluster_environment?: 'preview' | 'production'
  cluster_sites?: string[]
  publish_status: 'publish' | 'draft'
  image_mode: 'upload' | 'link'
  daily_limit: number
  enabled: number
  wp_base_url: string
  wp_username: string
  wp_category_id: number
  wp_tags: string
  wh_url: string
  wh_format: 'html' | 'markdown'
  wh_headers?: Record<string, string> | null
  wh_timeout_sec: number
  cms_category_id: string
  cms_category_name: string
  last_test_at?: string
  last_test_ok: number
  last_test_error: string
  has_credential: boolean
  created_at: string
  updated_at: string
}

// 建/改站点请求体:凭据传明文由服务端加密;改站点时留空 = 不改凭据。
export interface CustomSiteSaveReq {
  id?: number
  name: string
  home_url?: string
  site_type: CustomSiteType
  cluster_environment?: 'preview' | 'production'
  cluster_sites?: string[]
  publish_status: 'publish' | 'draft'
  image_mode: 'upload' | 'link'
  daily_limit?: number
  enabled?: number
  wp_base_url?: string
  wp_username?: string
  wp_app_password?: string
  wp_category_id?: number
  wp_tags?: string
  wh_url?: string
  wh_secret?: string
  wh_format?: 'html' | 'markdown'
  wh_headers?: Record<string, string>
  wh_timeout_sec?: number
  cms_category_id?: string
  cms_category_name?: string
}

// 测试连接结果;WordPress 凭据通过后附远端分类列表(默认分类下拉用);
// pbootcms/eyoucms 插件及支持栏目查询的通用 webhook ping 通过后附远端栏目列表(id 为字符串)。
export interface CustomSiteTestResult {
  ok: boolean
  detail: string
  cluster_sites?: {value: string; label: string}[]
  categories?: { id: number; name: string }[]
  cms_categories?: { id: string; name: string }[]
}

// 发布记录(publish_records 投影;account_id 借位存站点配置 id)。
export interface ArticleWebsiteLink {
  id: number
  article_id: number
  site_name: string
  status: 'pending' | 'running' | 'success' | 'failed'
  published_url: string
  preview: boolean
}

export interface CustomSiteRecord {
  article_title?: string
  id: number
  article_id: number
  account_id: number // = 站点配置 id
  status: 'pending' | 'running' | 'success' | 'failed'
  published_url: string
  platform_post_id: string
  error_code: string
  error_message: string
  published_at?: string
  extra?: {
    site_name?: string
    site_type?: string
    cluster?: { publishedUrl?: string; status?: string; siteName: string; siteKey: string; matchReason: string; environment: string; jobId: number }
    attempts?: number
    next_retry_at?: string
    last_error?: string
  }
  created_at: string
}

export interface CustomSiteDispatchResult {
  created: unknown[]
  skipped: {
    article_id?: number
    article_title?: string
    site_id: number
    site_name: string
    reasons: string[]
  }[]
}

export const RECORD_STATUS_LABELS: Record<string, string> = {
  pending: '排队中',
  running: '发布中',
  success: '已发布',
  failed: '失败',
}

const BASE = '/api/v1/portal/customsite'

export interface ClusterPlatform {
  environment: 'preview' | 'production'
  categories: { id: number; name: string; slug: string }[]
  preference: { category_id: number; sites: string[] }
}

export const customSitesApi = {
  clusterChoices() {
    return http.get<{choices: {label:string; value:string}[]}>(BASE + '/cluster/choices')
  },
  setPreference(preference: ClusterPlatform['preference']) {
    return http.put(BASE + '/cluster/preferences', preference)
  },
  list() {
    return http.get<{ items: CustomSite[]; cluster?:ClusterPlatform }>(`${BASE}/sites`)
  },
  save(payload: CustomSiteSaveReq) {
    if (payload.id) {
      return http.put<CustomSite>(`${BASE}/sites/${payload.id}`, payload)
    }
    return http.post<CustomSite>(`${BASE}/sites`, payload)
  },
  remove(id: number) {
    return http.delete(`${BASE}/sites/${id}`)
  },
  setEnabled(id: number, enabled: 0 | 1) {
    return http.patch(`${BASE}/sites/${id}/enabled`, { enabled })
  },
  test(id: number) {
    return http.post<CustomSiteTestResult>(`${BASE}/sites/${id}/test`)
  },
  testPublish(id: number) {
    return http.post<CustomSiteTestResult>(`${BASE}/sites/${id}/test-publish`)
  },
  // 下载 CMS 接入插件(pbootcms/eyoucms;服务端已注入该站点的通信密钥,上传到网站根目录即用)。
  downloadPlugin(id: number) {
    return http.get<ArrayBuffer>(`${BASE}/sites/${id}/plugin`, { responseType: 'arraybuffer', timeout: 30000 })
  },
  dispatch(body: { article_id?: number; article_ids?: number[]; site_ids: number[] }) {
    return http.post<CustomSiteDispatchResult>(`${BASE}/dispatch`, body)
  },
  articleLinks(ids: number[]) {
    return http.get<{ items: ArticleWebsiteLink[] }>(BASE + '/article-links', { params: { article_ids: ids.join(',') } })
  },
  listRecords(params?: { site_id?: number; status?: string; article_id?: number; page?: number; page_size?: number }) {
    return http.get<{ items: CustomSiteRecord[]; total: number }>(`${BASE}/records`, { params })
  },
  retryRecord(id: number) {
    return http.post(`${BASE}/records/${id}/retry`)
  },
}
