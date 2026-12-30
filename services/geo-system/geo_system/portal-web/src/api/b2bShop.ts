import http from './client'

export interface B2BShop {
  id: number
  tenant_id: number
  hy_uid: number
  hy_company_id: number
  user_mobile: string
  status: 'unopened' | 'user_created' | 'active' | 'failed'
  company_name: string
  category_id: number
  area_id: number
  company_payload_json?: Record<string, any> | string
  person_payload_json?: Record<string, any> | string
  seo_title: string
  seo_keyword: string
  seo_description: string
  logo_url: string
  banner_url: string
  personal_cert_status: string
  enterprise_cert_status: string
  open_order_id: number
  opened_at?: string | null
  created_at: string
  updated_at: string
}

export interface B2BOverview {
  enabled: boolean
  balance_cents: number
  open_price_cents: number
  news_price_cents: number
  can_open: boolean
  can_publish_news: boolean
  shop: B2BShop | null
  news_count: number
}

export interface B2BNewsItem {
  id: number
  tenant_id: number
  shop_id: number
  source_article_id: number
  hy_news_id: number
  subject: string
  surface: string
  tags: string
  content: string
  status: 'pending' | 'published' | 'failed' | 'unknown'
  error_msg: string
  order_id: number
  published_at?: string | null
  created_at: string
  updated_at: string
}

export interface B2BOrder {
  id: number
  idem_key: string
  biz_type: string
  gross_cents: number
  status: string
  error_msg: string
  created_at: string
}

export const portalB2bShopApi = {
  overview() {
    return http.get<B2BOverview>('/api/v1/portal/b2b-shop/overview')
  },
  getAreas(pid = 0, refresh = false) {
    return http.get<{ items: any[] }>('/api/v1/portal/b2b-shop/dict/areas', {
      params: { pid, refresh: refresh ? 1 : 0 },
    })
  },
  getCategories(pid = 0, refresh = false) {
    return http.get<{ items: any[] }>('/api/v1/portal/b2b-shop/dict/categories', {
      params: { pid, refresh: refresh ? 1 : 0 },
    })
  },
  getCategoryProperties(cid: number) {
    return http.get<{ items: any[] }>('/api/v1/portal/b2b-shop/dict/category-properties', {
      params: { cid },
    })
  },
  getShop() {
    return http.get<{ shop: B2BShop | null; remote_company: unknown }>('/api/v1/portal/b2b-shop/shop')
  },
  openShop(payload: {
    idem_key: string
    user_mobile: string
    user_password: string
    categoryid: number
    areaid: number
    company: Record<string, any>
  }) {
    return http.post<{ shop: B2BShop; order: B2BOrder }>('/api/v1/portal/b2b-shop/shop/open', payload)
  },
  updateCompany(company: Record<string, any>) {
    return http.put('/api/v1/portal/b2b-shop/shop/company', { company })
  },
  getUser() {
    return http.get<{ data: Record<string, any> }>('/api/v1/portal/b2b-shop/shop/user')
  },
  updateUser(payload: { qq?: string; sinaweibo?: string; qqweibo?: string; user_password?: string }) {
    return http.put('/api/v1/portal/b2b-shop/shop/user', payload)
  },
  getPerson() {
    return http.get<{ data: Record<string, any> }>('/api/v1/portal/b2b-shop/shop/person')
  },
  updatePerson(payload: Record<string, any>) {
    return http.put('/api/v1/portal/b2b-shop/shop/person', payload)
  },
  getCerts() {
    return http.get<{
      personal: any
      enterprise: any
      personal_cert_status: string
      enterprise_cert_status: string
      personal_reject_reason?: string
      enterprise_reject_reason?: string
    }>('/api/v1/portal/b2b-shop/shop/certs')
  },
  submitPersonalCert(payload: { name: string; idcard: string; license_base64: string; license2_base64: string }, isPatch = false) {
    return isPatch
      ? http.put('/api/v1/portal/b2b-shop/shop/certs/personal', payload)
      : http.post('/api/v1/portal/b2b-shop/shop/certs/personal', payload)
  },
  submitEnterpriseCert(payload: { name: string; idcard: string; license_base64: string }, isPatch = false) {
    return isPatch
      ? http.put('/api/v1/portal/b2b-shop/shop/certs/enterprise', payload)
      : http.post('/api/v1/portal/b2b-shop/shop/certs/enterprise', payload)
  },
  listSpecialLicenses() {
    return http.get<{ items: any[] }>('/api/v1/portal/b2b-shop/shop/certs/special')
  },
  uploadSpecialLicense(id: number | string, license_base64: string) {
    return http.post(`/api/v1/portal/b2b-shop/shop/certs/special/${id}`, { license_base64 })
  },
  listAlbums() {
    return http.get<{ items: any[] }>('/api/v1/portal/b2b-shop/shop/albums')
  },
  createAlbum(payload: { name: string; description?: string; isopen?: string }) {
    return http.post('/api/v1/portal/b2b-shop/shop/albums', payload)
  },
  updateAlbum(id: number | string, payload: { name: string; description?: string; isopen?: string }) {
    return http.put(`/api/v1/portal/b2b-shop/shop/albums/${id}`, payload)
  },
  listAlbumImages(albumId: number | string, limit = 20) {
    return http.get<{ items: any[] }>(`/api/v1/portal/b2b-shop/shop/albums/${albumId}/images`, { params: { limit } })
  },
  uploadAlbumImages(albumId: number | string, images: Array<{ data_base64: string; tag: string }>) {
    return http.post(`/api/v1/portal/b2b-shop/shop/albums/${albumId}/images`, { images })
  },
  updateTDK(payload: { seo_title: string; seo_keyword: string; seo_description: string }) {
    return http.put('/api/v1/portal/b2b-shop/shop/tdk', payload)
  },
  updateLook(payload: { url: string; itype: 'logo' | 'image' }) {
    return http.post('/api/v1/portal/b2b-shop/shop/look', payload)
  },
  listNews(params: { page?: number; page_size?: number }) {
    return http.get<{ items: B2BNewsItem[]; total: number }>('/api/v1/portal/b2b-shop/news', { params })
  },
  getNews(id: number) {
    return http.get<{ item: B2BNewsItem; remote: unknown }>(`/api/v1/portal/b2b-shop/news/${id}`)
  },
  publishNews(payload: {
    idem_key: string
    source_article_id?: number
    subject: string
    surface?: string
    tags?: string
    content: string
  }) {
    return http.post<{ item: B2BNewsItem; order: B2BOrder }>('/api/v1/portal/b2b-shop/news', payload)
  },
  updateNews(id: number, payload: { subject: string; surface?: string; tags?: string; content: string }) {
    return http.put(`/api/v1/portal/b2b-shop/news/${id}`, payload)
  },
  listOrders(params: { page?: number; page_size?: number }) {
    return http.get<{ items: B2BOrder[]; total: number }>('/api/v1/portal/b2b-shop/orders', { params })
  },
}
