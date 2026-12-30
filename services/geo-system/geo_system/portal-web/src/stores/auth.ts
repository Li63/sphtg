import { defineStore } from 'pinia'
import { authApi, type LoginResp, type PortalPermissions, type TenantInfo } from '@/api/auth'

interface State {
  user: LoginResp['user'] | null
  expiresAt: string | null
  tenant: TenantInfo | null
  /** 超管代入身份时的标记;非空表示当前 portal 会话是 impersonation */
  impersonator: { user_id: number } | null
  permissions: PortalPermissions | null
}

export const useAuthStore = defineStore('auth', {
  state: (): State => ({ user: null, expiresAt: null, tenant: null, impersonator: null, permissions: null }),
  getters: {
    isImpersonating: (s) => !!s.impersonator,
    /** 企业认证是否已通过(verified)。 */
    certVerified: (s) => s.tenant?.cert_status === 'verified',
    /** 认证未通过且状态已知(unverified/pending/rejected):发布/投放受限。状态未知时不视为受限,避免误锁。 */
    certBlocked: (s) => !!s.tenant?.cert_status && s.tenant.cert_status !== 'verified',
    /** 企业是否开通「AI 生图」(默认关闭)。关闭时门户隐藏一切生图入口,配图来源只剩图库选图。 */
    imageGenEnabled: (s) => s.tenant?.image_gen_enabled === 1,
    /** org_user 的角色兜底很重要：旧后端未返回 permissions 时也不能短暂显示写入口。 */
    readOnly: (s) => s.user?.role === 'org_user' || s.permissions?.read_only === true,
    canManage: (s) => s.user?.role === 'org_admin' && s.permissions?.read_only !== true,
    canManageMembers: (s) => s.user?.role === 'org_admin' && s.permissions?.read_only !== true && (s.permissions?.manage_members ?? true),
    canBindSelfMedia: (s) => s.permissions?.bind_selfmedia ?? ['org_admin', 'org_user'].includes(s.user?.role || ''),
    canViewFinance: (s) => s.user?.role === 'org_admin' && s.permissions?.read_only !== true && (s.permissions?.view_finance ?? true),
    canViewMediaSquare: (s) => s.user?.role === 'org_admin' && s.permissions?.read_only !== true && (s.permissions?.view_media_square ?? true),
  },
  actions: {
    async login(email: string, password: string) {
      const { data } = await authApi.login(email, password)
      this.user = data.user
      this.expiresAt = data.expires_at
      // 登录后立刻拉一次完整 me(含 tenant 服务期)
      await this.fetchMe().catch(() => undefined)
    },
    async fetchMe() {
      const { data } = await authApi.me()
      this.user = {
        id: data.user_id,
        tenant_id: data.tenant_id,
        username: this.user?.username || '',
        email: this.user?.email || '',
        role: data.role,
        display_name: this.user?.display_name || '',
        avatar_url: this.user?.avatar_url || '',
      }
      this.expiresAt = data.expires_at
      this.tenant = data.tenant || null
      this.impersonator = data.impersonator || null
      this.permissions = data.permissions || null
    },
    async logout() {
      try {
        await authApi.logout()
      } finally {
        this.user = null
        this.expiresAt = null
        this.tenant = null
        this.impersonator = null
        this.permissions = null
      }
    },
  },
})
