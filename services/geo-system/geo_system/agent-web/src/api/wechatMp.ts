import http from './client'

// 代理微信公众号配置 — 运营学堂下发渠道(旗下企业客户关注本号绑定接收通知/知识)。
// 密钥不回传,只回 has_secret / has_aes_key。
export interface WechatMpAccount {
  id: number
  owner_type: string
  agent_tenant_id: number
  app_id: string
  mp_token: string
  account_type: string // service=认证服务号 / subscription=订阅号
  name: string
  qr_image_url: string
  enabled: number
  has_secret: boolean
  has_aes_key: boolean
  callback_url: string
}

export interface WechatMpSavePayload {
  app_id: string
  app_secret?: string // 空=不修改
  mp_token: string
  encoding_aes_key?: string // 空=不修改
  account_type: string
  name: string
  qr_image_url?: string
  enabled: number
}

// 关注者(已绑定的旗下企业运营者)。
export interface WechatMpFollower {
  id: number
  open_id: string
  nickname: string
  subscribed: number // 1=已关注 / 0=已取关
  bound_tenant_id: number
  scene_value: string
  subscribed_at: string
}

// 自定义菜单:menu_json 是微信 {"button":[...]} 结构。
export interface WechatMpMenu {
  id: number
  mp_account_id: number
  menu_json: string
  status: 'draft' | 'published' | 'failed'
  last_error: string
  last_synced_at?: string | null
  updated_at: string
}

// 自动回复。
export interface WechatMpAutoReply {
  id: number
  mp_account_id: number
  reply_type: 'subscribe' | 'keyword' | 'default'
  keyword: string
  match_mode: 'equal' | 'contains'
  content_type: 'text'
  content: string
  priority: number
  enabled: 0 | 1
}

export interface WechatMpAutoReplyPayload {
  id?: number
  reply_type: 'subscribe' | 'keyword' | 'default'
  keyword: string
  match_mode: 'equal' | 'contains'
  content: string
  priority: number
  enabled: 0 | 1
}

// 推送规则:某事件是否推送 + 已审核 template_id + 字段内容(field_map)+ 阈值(仅告警类)。
export interface WechatMpPushRule {
  id?: number
  mp_account_id?: number
  event_type: string
  enabled: 0 | 1
  template_id: string
  field_map?: string // 模板字段→内容模板JSON(含{变量});空=用内置默认
  threshold_int: number
}

export interface WechatMpPushRulePayload {
  event_type: string
  enabled: 0 | 1
  template_id: string
  field_map?: string
  threshold_int: number
}

// 事件可用变量 + 默认字段(后端单一事实源,供字段编辑器预填默认 + 渲染变量标签)。
export interface WechatMpEventVar {
  key: string
  desc: string
}
export interface WechatMpEventMeta {
  event_type: string
  vars: WechatMpEventVar[]
  default_fields: Record<string, string>
}

// 微信后台已申请的模板(供下拉选择)。content 含字段占位 {{first.DATA}} 等,用于解析字段名 + 实时预览骨架。
export interface WechatMpTemplate {
  template_id: string
  title: string
  primary_industry: string
  deputy_industry: string
  content: string
  example: string
}

const BASE = '/api/v1/agent/wechat-mp'

export const wechatMpApi = {
  get() {
    return http.get<{ account: WechatMpAccount | null }>(BASE)
  },
  save(payload: WechatMpSavePayload) {
    return http.put<{ account: WechatMpAccount }>(BASE, payload)
  },
  followers(params?: { page?: number; page_size?: number }) {
    return http.get<{ items: WechatMpFollower[]; total: number }>(`${BASE}/followers`, { params })
  },

  // ── 自定义菜单 ──
  getMenu() {
    return http.get<{ menu: WechatMpMenu | null }>(`${BASE}/menu`)
  },
  saveMenu(menuJSON: string) {
    return http.put<{ menu: WechatMpMenu }>(`${BASE}/menu`, { menu_json: menuJSON })
  },
  publishMenu() {
    return http.post<{ menu: WechatMpMenu }>(`${BASE}/menu/publish`)
  },
  pullMenu() {
    return http.post<{ menu: WechatMpMenu | null; imported: number; need_fix: number }>(`${BASE}/menu/pull`)
  },
  deleteMenu() {
    return http.delete<{ ok: boolean }>(`${BASE}/menu`)
  },

  // ── 自动回复 ──
  listAutoReplies() {
    return http.get<{ items: WechatMpAutoReply[] }>(`${BASE}/auto-replies`)
  },
  saveAutoReply(payload: WechatMpAutoReplyPayload) {
    return http.put<{ reply: WechatMpAutoReply }>(`${BASE}/auto-replies`, payload)
  },
  deleteAutoReply(id: number) {
    return http.delete<{ ok: boolean }>(`${BASE}/auto-replies/${id}`)
  },

  // ── 推送规则 ──
  listPushRules() {
    return http.get<{ items: WechatMpPushRule[]; events: string[]; event_meta: WechatMpEventMeta[] }>(
      `${BASE}/push-rules`,
    )
  },
  savePushRule(payload: WechatMpPushRulePayload) {
    return http.put<{ rule: WechatMpPushRule }>(`${BASE}/push-rules`, payload)
  },
  // 拉取微信已申请模板列表(非认证号/失败时后端回 4xx,前端回落手填 template_id)。
  listTemplates() {
    return http.get<{ items: WechatMpTemplate[] }>(`${BASE}/templates`)
  },
}
