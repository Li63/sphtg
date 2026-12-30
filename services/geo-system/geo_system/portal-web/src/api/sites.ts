import type { AxiosRequestConfig } from 'axios'
import http from './client'

// 站点级"风格"枚举,与后端 site.StylePresetCode 一一对应。
// 与 theme_id(颜色基调)正交:主题决定颜色,风格决定字体粗细 / 圆角 / 阴影 / 分隔等"质感"。
export type SiteStylePreset =
  | 'business_gray'  // 默认:实色重字重,商务沉稳
  | 'tech_blue'      // 科技感:加大字重 + 软阴影 + 渐变
  | 'minimal'        // 极简:细字重 + 无阴影 + 直角分隔
  | 'warm'           // 温暖:中等字重 + 大圆角 + 暖阴影
  | 'illustration'   // 插画:重圆角 + 强阴影 + 多分隔

// 文章详情页布局 variant,对应 G-1 计划。
export type SiteArticleLayout =
  | 'narrow' | 'wide' | 'sidebar_right' | 'magazine' | 'card_stack'

export interface Site {
  id: number
  tenant_id: number
  slug: string
  name: string
  template_code: string
  theme_id: number
  custom_domain: string
  domain_verified_at?: string
  icp_number: string
  gongan_beian: string // 公安网备号(企业自有域名访问其 AI 官网时页脚展示)
  settings?: Record<string, unknown>
  status: 'draft' | 'published' | 'suspended'
  published_at?: string
  published_version: number
  created_at: string
  updated_at: string
}

// DomainTLSStatus 自有域名 HTTPS 证书「签发状态 + 预计签发时间 + 有效期」(后端据 DB 资格 + 证书落盘推导)。
export interface DomainTLSStatus {
  domain: string
  // unbound 未绑定 / awaiting 待满足条件 / issuing 签发中 / issued 已签发 / manual 手动上传 / delayed 签发偏慢
  state: 'unbound' | 'awaiting' | 'issuing' | 'issued' | 'manual' | 'delayed'
  label: string
  hint: string
  eligible: boolean
  blockers?: string[]
  cert_issued: boolean
  manual: boolean
  not_after?: string
  days_remaining?: number
  waited_secs?: number
  eta_secs?: number
  cron_interval_secs: number
}

export interface Page {
  id: number
  site_id: number
  path: string
  name: string
  template_code: string
  layout: unknown[]
  seo_title: string
  seo_description: string
  og_image_url: string
  // schema_jsonld:页面 schema.org 结构化数据。读取时是后端原始 JSON(对象/数组),
  // 保存时前端传 JSON 字符串(后端 string/对象皆可入库)。空 = 无。手写或 AI 生成。
  schema_jsonld?: unknown
  sort_order: number
  status: 'draft' | 'published'
  is_home: number
  created_at: string
  updated_at: string
}

export interface Theme {
  id: number
  owner_tenant_id: number
  code: string
  name: string
  industry: string
  tokens: Record<string, string>
  preview_url: string
  is_system: number
  enabled: number
  sort_order: number
}

export interface ArticleCollection {
  id: number
  tenant_id: number
  site_id: number
  name: string
  description: string
  filter?: Record<string, unknown>
  manual_ids?: number[]
  sort: 'newest' | 'oldest' | 'manual'
}

export interface SiteTemplate {
  code: string
  name: string
  industry: string
  description: string
  theme_code: string
  page_count: number
}

export type FieldType = 'text' | 'textarea' | 'url' | 'image' | 'color' | 'number' | 'select' | 'bool' | 'list'

export interface PropField {
  key: string
  label: string
  type: FieldType
  default?: unknown
  required?: boolean
  help?: string
  options?: string[]
  item_fields?: PropField[]
  max?: number
}

export interface BlockSchema {
  type: string
  label: string
  description: string
  variants?: string[]
  fields: PropField[]
}

export const sitesApi = {
  list(params?: { status?: string; keyword?: string; page?: number; page_size?: number }) {
    return http.get<{ items: Site[]; total: number }>('/api/v1/portal/sites', { params })
  },
  get(id: number) {
    return http.get<Site>(`/api/v1/portal/sites/${id}`)
  },
  create(payload: Partial<Site>) {
    return http.post<Site>('/api/v1/portal/sites', payload)
  },
  aiGenerate(payload: {
    hint?: string
    template_code?: string
    name?: string
    slug?: string
    goal_id?: number
  }) {
    return http.post<{ site: Site; template_code: string }>(
      '/api/v1/portal/sites/ai-generate', payload,
    )
  },
  update(id: number, payload: Partial<Site>) {
    return http.put(`/api/v1/portal/sites/${id}`, payload)
  },
  // patchSettings:部分更新 Site.Settings 子字段(style_preset / article_layout / 等),
  // 不覆盖其他已有 settings 内容。
  patchSettings(id: number, patch: {
    style_preset?: SiteStylePreset | ''
    article_layout?: SiteArticleLayout | ''
    article_style_override?: SiteStylePreset | ''
  }) {
    return http.patch<{ ok: boolean; applied: number; settings: Record<string, unknown> }>(
      `/api/v1/portal/sites/${id}/settings`, patch,
    )
  },
  remove(id: number) {
    return http.delete(`/api/v1/portal/sites/${id}`)
  },
  verifyDomain(siteId: number) {
    return http.post<{ ok: boolean; cname?: string; ips?: string[]; error?: string }>(
      `/api/v1/portal/sites/${siteId}/verify-domain`,
    )
  },
  // 自有域名 HTTPS 证书签发状态(签发中/已签发/有效期/预计等待);前端可轮询。
  tlsStatus(siteId: number) {
    return http.get<DomainTLSStatus>(`/api/v1/portal/sites/${siteId}/tls-status`, {
      headers: { 'X-Silent': '1' },
    })
  },
  publish(siteId: number, note?: string, config?: AxiosRequestConfig) {
    return http.post<{ ok: boolean; site: Site }>(`/api/v1/portal/sites/${siteId}/publish`, { note }, config)
  },
  unpublish(siteId: number, status: 'draft' | 'suspended' = 'draft') {
    return http.post(`/api/v1/portal/sites/${siteId}/unpublish`, { status })
  },
  storefrontStatus() {
    return http.get<{ enabled: boolean; cname_target?: string }>('/api/v1/portal/me/storefront-status', {
      headers: { 'X-Silent': '1' },
    })
  },
  // pages
  listPages(siteId: number) {
    return http.get<{ items: Page[] }>(`/api/v1/portal/sites/${siteId}/pages`)
  },
  getPage(siteId: number, pageId: number) {
    return http.get<Page>(`/api/v1/portal/sites/${siteId}/pages/${pageId}`)
  },
  createPage(siteId: number, payload: Partial<Page>) {
    return http.post<Page>(`/api/v1/portal/sites/${siteId}/pages`, payload)
  },
  updatePage(siteId: number, pageId: number, payload: Partial<Page>) {
    return http.put(`/api/v1/portal/sites/${siteId}/pages/${pageId}`, payload)
  },
  removePage(siteId: number, pageId: number) {
    return http.delete(`/api/v1/portal/sites/${siteId}/pages/${pageId}`)
  },
  // themes / templates
  listThemes() {
    return http.get<{ items: Theme[] }>('/api/v1/portal/themes')
  },
  listTemplates() {
    return http.get<{ items: SiteTemplate[] }>('/api/v1/portal/site-templates')
  },
  listBlockSchemas() {
    return http.get<{ items: BlockSchema[] }>('/api/v1/portal/block-schemas')
  },
  // 编辑器实时预览:接受未入库的 layout,后端用同一渲染管线产出 HTML,不写 DB
  previewPage(siteId: number, payload: { path?: string; layout: unknown[]; seo_title?: string; seo_description?: string }) {
    return http.post<string>(`/api/v1/portal/sites/${siteId}/preview-page`, payload, {
      responseType: 'text',
      transformResponse: (v) => v, // 不做 JSON.parse,后端返回的是 HTML 文本
      headers: { 'X-Silent': '1' },
    })
  },
  // collections
  listCollections(siteId: number) {
    return http.get<{ items: ArticleCollection[] }>(`/api/v1/portal/sites/${siteId}/collections`)
  },
  createCollection(siteId: number, payload: Partial<ArticleCollection>) {
    return http.post<ArticleCollection>(`/api/v1/portal/sites/${siteId}/collections`, payload)
  },
  updateCollection(id: number, payload: Partial<ArticleCollection>) {
    return http.put(`/api/v1/portal/collections/${id}`, payload)
  },
  removeCollection(id: number) {
    return http.delete(`/api/v1/portal/collections/${id}`)
  },
}

export interface Lead {
  id: number
  seq_no: number // 每租户展示序号(列表展示用,业务仍用 id)
  tenant_id: number
  site_id: number
  page_path: string
  goal_id: number
  source: 'form' | 'chat' | 'api'
  name: string
  phone: string
  email: string
  message: string
  visitor_id: string
  source_ip: string
  user_agent: string
  referer: string
  utm_source: string
  utm_medium: string
  utm_campaign: string
  status: 'new' | 'contacted' | 'closed' | 'invalid'
  assignee_id: number
  note?: string
  created_at: string
  updated_at: string
}

export const leadsApi = {
  list(params?: { status?: string; source?: string; site_id?: number; keyword?: string; page?: number; page_size?: number }) {
    return http.get<{ items: Lead[]; total: number }>('/api/v1/portal/leads', { params })
  },
  get(id: number) {
    return http.get<Lead>(`/api/v1/portal/leads/${id}`)
  },
  update(id: number, payload: { status?: string; assignee_id?: number; note?: string }) {
    return http.patch(`/api/v1/portal/leads/${id}`, payload)
  },
}
