import http from './client'

export interface AgentBranding {
  brand_name: string
  logo_url: string
  primary_color: string
  subdomain: string
  custom_domain: string
  domain_verified_at: string | null
  icp_number: string // ICP 备案号(代理白标域名访问时页脚展示)
  gongan_beian: string // 公安网备号
}

export interface BrandingResp {
  branding: AgentBranding
  base_domain: string
  cname_target: string
  // 是否已手动上传该自有域名的证书(已上传则走手动证书,平台不再自动签/不覆盖)
  custom_cert_uploaded: boolean
}

export interface VerifyResp {
  ok: boolean
  error?: string
  cname?: string
  ips?: string[]
}

// PublicBranding 公开按 host 解析的品牌(登录页/主题白标用,无需登录)。
// 备案字段按"访问域名归属"解析:代理自有已验证域名→代理备案;二级域名/平台主域→平台备案。
// 链接由后端预生成(icp 链工信部、公安从号里抽数字链查询页),前端直接渲染。
export interface PublicBranding {
  matched: boolean
  brand_name: string
  logo_url: string
  primary_color: string
  icp_number: string
  icp_link: string
  gongan_beian: string
  gongan_link: string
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

export const brandingApi = {
  get() {
    return http.get<BrandingResp>('/api/v1/agent/branding')
  },
  // 公开品牌解析:按当前 host 命中代理品牌则返回其品牌,否则回落平台默认。
  resolvePublic(host?: string) {
    return http.get<PublicBranding>('/api/v1/public/branding', {
      params: host ? { host } : undefined,
      headers: { 'X-Silent': '1' },
    })
  },
  save(payload: {
    brand_name: string
    logo_url: string
    primary_color: string
    icp_number?: string
    gongan_beian?: string
  }) {
    return http.put('/api/v1/agent/branding', payload)
  },
  // uploadLogo 安全上传品牌 Logo,返回可直接写回 logo_url 的 URL。
  uploadLogo(form: FormData) {
    return http.post<{ url: string }>('/api/v1/agent/branding/logo', form, {
      headers: { 'Content-Type': 'multipart/form-data' },
    })
  },
  setSubdomain(subdomain: string) {
    return http.put('/api/v1/agent/branding/subdomain', { subdomain })
  },
  setCustomDomain(custom_domain: string) {
    return http.put('/api/v1/agent/branding/custom-domain', { custom_domain })
  },
  verifyCustomDomain() {
    return http.post<VerifyResp>('/api/v1/agent/branding/custom-domain/verify')
  },
  // 自有域名 HTTPS 证书签发状态(签发中/已签发/有效期/预计等待);前端可轮询。
  tlsStatus() {
    return http.get<DomainTLSStatus>('/api/v1/agent/branding/tls-status', {
      headers: { 'X-Silent': '1' },
    })
  },
  // 手动上传自有域名证书(与平台自动签二选一;上传后即用上传的证书)。
  uploadCustomCert(payload: { fullchain: string; key: string }) {
    return http.post('/api/v1/agent/branding/custom-domain/cert', payload)
  },
  // 移除手动上传的证书,改回平台自动签。
  deleteCustomCert() {
    return http.delete('/api/v1/agent/branding/custom-domain/cert')
  },
}
