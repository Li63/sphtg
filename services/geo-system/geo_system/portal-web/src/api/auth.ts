import http from './client'

export interface TenantInfo {
  id: number
  name: string
  display_name: string
  service_plan: string
  service_started_at?: string | null
  service_expires_at?: string | null
  days_left: number // -1 = 永久;0 = 已过期;其他 = 剩余天数
  cert_status?: 'unverified' | 'pending' | 'verified' | 'rejected' // 企业认证状态;非 verified 时发布/投放受限
  storefront_enabled?: number // 1=开通「05 立门面」(AI官网/留资/AI客服)0=未开通;控制菜单显隐与子页空态
  metric_enabled?: number // 1=开通 AI 测评 0=未开通;未开通时测评页展示空态
  selfmedia_enabled?: number // 1=开通自媒体发文 0=未开通;控制菜单与页面门禁
  custom_site_enabled?: number // 1=开通自定义站点发布 0=未开通;控制菜单与页面门禁(迁移0169)
  custom_site_limit?: number // 每企业可配自定义站点数上限;0=不限,默认10;新建站点表单配额提示用
  article_review_required?: number // 1=媒体广场投放需平台审核 0=免审即发;用于投放页文案
  llm_provider_id?: number // 企业选用的 LLM 模型(api_providers.id);0=平台默认(按优先级自动)。模型切换器回显用
  image_auto_annotate?: number // 上传图片后是否自动用多模态模型标注(按图片AI操作计费);1=自动(默认) 0=手动
  image_gen_enabled?: number // 1=开通 AI 生图 0=关闭(默认);关闭时隐藏一切 AI 生图入口(图库 AI 生成/封面插图「AI 生成」选项/详情页生图按钮)
  wechat_ops_enabled?: boolean // 上级(代理/中心)是否已开启公众号(运营学堂)功能;false/缺省=不显示运营学堂菜单与页面
  station_group_enabled?: boolean // 企业是否被分配站群(且级联闸通过);false/缺省=不显示「站群发布」菜单(迁移0167)
  b2b_shop_enabled?: number // 1=开通「B2B 店铺」(黄页88)主菜单与接口;0=隐藏
}

export interface MeResp {
  user_id: number
  tenant_id: number
  role: string
  expires_at: string
  permissions?: PortalPermissions
  tenant?: TenantInfo
  /** 超管代入会话才有,值为超管 user_id */
  impersonator?: { user_id: number }
}

/**
 * 服务端下发的企业端能力。字段保持可选以兼容后端滚动发布期间的旧响应；
 * auth store 会以角色提供安全默认值（org_user 永远按只读处理）。
 */
export interface PortalPermissions {
  read_only: boolean
  manage_members: boolean
  bind_selfmedia: boolean
  view_finance: boolean
  view_media_square: boolean
}

export interface LoginResp {
  token: string
  expires_at: string
  user: {
    id: number
    tenant_id: number
    username: string
    email: string
    role: string
    display_name: string
    avatar_url: string
  }
}

export const authApi = {
  login(email: string, password: string) {
    return http.post<LoginResp>('/api/v1/public/portal/login', { email, password })
  },
  logout() {
    return http.post('/api/v1/public/portal/logout')
  },
  me() {
    return http.get<MeResp>('/api/v1/portal/me')
  },
}
