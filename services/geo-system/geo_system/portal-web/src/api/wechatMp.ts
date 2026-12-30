import http from './client'

// 「运营学堂」企业客户侧微信公众号 API。
// 公众号由服务方(白标:中心或代理,前端绝不暴露归属)配置后下发;企业客户只「关注+绑定」并设置通知偏好。
// 企业自有「获客号」已废弃,相关配置接口已下线。

// 关注上级公众号 + 绑定本企业 带参二维码。available=false 表示服务方未开通(前端不渲染关注卡)。
export interface WechatBindQR {
  available: boolean
  name?: string // 公众号品牌名(白标,不含归属信息)
  qr_url?: string
  dynamic?: boolean // true=带参二维码(可自动绑定);false=静态图回落
}

// 企业通知偏好(减法开关:缺省=默认开)。
export interface WechatTenantPref {
  tenant_id: number
  event_type: string
  enabled: 0 | 1
}

export const wechatMpApi = {
  // 关注 + 绑定带参二维码。
  bindQrcode() {
    return http.get<WechatBindQR>('/api/v1/portal/wechat-mp/bind-qrcode')
  },
  // 通知偏好:items=已存偏好(缺省=默认开),events=全部事件枚举。
  getPushPrefs() {
    return http.get<{ items: WechatTenantPref[]; events: string[] }>('/api/v1/portal/wechat-mp/push-prefs')
  },
  // 开/关某类通知(减法)。
  savePushPref(eventType: string, enabled: 0 | 1) {
    return http.put<{ ok: boolean }>('/api/v1/portal/wechat-mp/push-prefs', {
      event_type: eventType,
      enabled,
    })
  },
}
