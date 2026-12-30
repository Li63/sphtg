import { defineStore } from 'pinia'
import { computed, ref } from 'vue'

import http from '@/api/client'
import { agentApi, type AgentMe } from '@/api/agent'

export const useAuthStore = defineStore('auth', () => {
  const me = ref<AgentMe | null>(null)

  // 当前 agent 会话是否为超管「代入代理端」(中心托管):AgentMe.impersonator 非空即是。
  const isImpersonating = computed(() => !!me.value?.impersonator)

  async function fetchMe() {
    const { data } = await agentApi.me()
    me.value = data
    return data
  }

  async function logout() {
    try {
      await http.post('/api/v1/public/agent/logout')
    } catch {
      /* 忽略:cookie 失效也算登出成功 */
    }
    me.value = null
  }

  return { me, isImpersonating, fetchMe, logout }
})
