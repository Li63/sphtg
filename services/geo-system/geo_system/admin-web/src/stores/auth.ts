import { defineStore } from 'pinia'
import { authApi, type LoginResp } from '@/api/auth'

interface State {
  user: LoginResp['user'] | null
  expiresAt: string | null
}

export const useAuthStore = defineStore('auth', {
  state: (): State => ({ user: null, expiresAt: null }),
  actions: {
    async login(email: string, password: string) {
      const { data } = await authApi.login(email, password)
      this.user = data.user
      this.expiresAt = data.expires_at
    },
    async fetchMe() {
      const { data } = await authApi.me()
      // me 接口返回的是 claims 子集,我们补一份占位 user
      this.user = {
        id: data.user_id,
        tenant_id: data.tenant_id,
        username: '',
        email: '',
        role: data.role,
        display_name: '',
        avatar_url: '',
      }
      this.expiresAt = data.expires_at
    },
    async logout() {
      try {
        await authApi.logout()
      } finally {
        this.user = null
        this.expiresAt = null
      }
    },
  },
})
