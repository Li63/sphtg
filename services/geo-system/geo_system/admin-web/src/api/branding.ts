import http from './client'

// PublicBranding 公开按 host 解析的品牌(白标:登录页/侧栏/标题/页脚备案用,无需登录)。
// 命中代理/节点自有域名 → 返回其品牌;未命中 → 回落本机 systemsettings
// (node 上即该节点自身的站点设置,正是节点代理自己的品牌应落点)。
// 备案字段按"访问域名归属"解析,链接由后端预生成,前端直接渲染。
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

export const brandingApi = {
  // resolvePublic 按当前 host 公开解析品牌(命中代理/节点品牌则返回其品牌,否则回落本机平台默认)。
  resolvePublic(host?: string) {
    return http.get<PublicBranding>('/api/v1/public/branding', {
      params: host ? { host } : undefined,
      headers: { 'X-Silent': '1' },
    })
  },
}
