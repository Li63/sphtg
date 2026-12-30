// stores/aiReadiness.ts
//
// 缓存"AI 上下文准备度":企业资料 / 知识库的完备情况。
// 文章详情、站点编辑器等多个 AI 入口共用,避免每个入口都重复请求。
//
// 失效策略:
//   - 首次按需懒加载;
//   - 用户去「企业认证」保存后 / 「知识库」上传完后,显式调 invalidate() 让下次访问重拉;
//   - 不做定时刷新 — 企业资料是低频写,重复拉浪费。

import { defineStore } from 'pinia'
import { aiHelpersApi, type AIReadiness } from '@/api/aiHelpers'
import { useAuthStore } from '@/stores/auth'

interface State {
  data: AIReadiness | null
  loading: boolean
  loadedAt: number
  /** 上一次失败的时间戳;短间隔内不重试,避免页面挂时打满 */
  lastFailedAt: number
}

// 失败重试节流:网络抖时 5 秒内不再连发
const FAIL_BACKOFF_MS = 5000

export const useAIReadinessStore = defineStore('ai-readiness', {
  state: (): State => ({ data: null, loading: false, loadedAt: 0, lastFailedAt: 0 }),
  getters: {
    // 任意核心信息缺失 → 在徽章上飙红/黄;display_name 不算核心(纯展示用)
    hasAnyGap: (s) => {
      if (!s.data) return false
      return !s.data.has_logo || !s.data.has_industry || s.data.knowledge_items === 0
    },
    // 给徽章 tooltip 用,把"已就绪"的项罗列出来
    readyList(): string[] {
      if (!this.data) return []
      const list: string[] = []
      if (this.data.has_logo) list.push('企业 Logo')
      if (this.data.has_industry) list.push(`行业:${this.data.industry}`)
      if (this.data.has_description) list.push('企业简介')
      if (this.data.knowledge_items > 0) list.push(`知识库 ${this.data.knowledge_items} 条`)
      return list
    },
    // 给徽章 tooltip 用,把"缺失"的项罗列出来 + 跳转目标(view 名)
    gapList(): Array<{ label: string; route: string }> {
      if (!this.data) return []
      const list: Array<{ label: string; route: string }> = []
      // 未开通 AI 生图(默认关闭)的企业,Logo 缺失提示不再提"生图"字样(该功能对其不可见)。
      const logoLabel = useAuthStore().imageGenEnabled ? '企业 Logo(影响 AI 生图)' : '企业 Logo'
      if (!this.data.has_logo) list.push({ label: logoLabel, route: '/enterprise-cert' })
      if (!this.data.has_industry) list.push({ label: '行业(影响 AI 文案贴合度)', route: '/enterprise-cert' })
      if (!this.data.has_description) list.push({ label: '企业简介', route: '/enterprise-cert' })
      if (this.data.knowledge_items === 0) list.push({ label: '知识库(影响 AI 文案具体度)', route: '/knowledge' })
      return list
    },
  },
  actions: {
    // ensureLoaded 任意入口都可以直接 await,首次去拉、后续走缓存。
    async ensureLoaded() {
      if (this.data) return
      if (this.loading) return
      if (Date.now() - this.lastFailedAt < FAIL_BACKOFF_MS) return
      this.loading = true
      try {
        const { data } = await aiHelpersApi.readiness()
        this.data = data
        this.loadedAt = Date.now()
        this.lastFailedAt = 0
      } catch {
        // 静默 — 徽章本身就是辅助提示,失败时不打扰主流程
        this.lastFailedAt = Date.now()
      } finally {
        this.loading = false
      }
    },
    // invalidate 用户改完企业资料 / 知识库后主动调,下次访问重拉
    invalidate() {
      this.data = null
      this.loadedAt = 0
    },
  },
})
