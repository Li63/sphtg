import http from './client'

// 公开按 host 解析的代理套牌品牌(未命中 matched=false,前端回落平台默认)。
// 备案字段按"访问域名归属"解析:代理自有已验证域名→代理备案;二级域名/平台主域→平台备案。
// 链接由后端预生成,前端直接渲染。
// NavOverride 单个控制台栏目的平台级名称/描述覆盖;字段空 = 不覆盖、回落默认。
export interface NavOverride {
  name?: string
  desc?: string
}

export interface ResolvedBranding {
  matched: boolean
  brand_name?: string
  logo_url?: string
  primary_color?: string
  theme_tokens?: Record<string, string>
  icp_number?: string
  icp_link?: string
  gongan_beian?: string
  gongan_link?: string
  // portal_nav:平台对所有企业统一配置的编号栏目名称/描述(按 section key)。缺失=默认。
  portal_nav?: Record<string, NavOverride>
}

export const brandingApi = {
  resolve(host: string) {
    return http.get<ResolvedBranding>('/api/v1/public/branding', { params: { host } })
  },
}
