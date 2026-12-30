// 三类审核「待办计数」共享 store。
// 侧栏菜单角标 + 仪表盘"待我审核"卡共用同一份数据,登录后轮询刷新。
import { defineStore } from 'pinia'
import { ref } from 'vue'
import { dashboardApi, type AdminPendingCounts } from '@/api/dashboard'

const EMPTY: AdminPendingCounts = { automation: 0, media_square: 0, metric: 0, total: 0 }

export const useReviewStore = defineStore('review', () => {
  const counts = ref<AdminPendingCounts>({ ...EMPTY })
  let timer: ReturnType<typeof setInterval> | null = null
  let started = false

  async function refresh() {
    try {
      const { data } = await dashboardApi.pendingCounts()
      counts.value = data
    } catch {
      // 静默:角标拉取失败不打扰超管,保持上次值
    }
  }

  // 启动轮询(默认 60s)。重复调用只生效一次。
  function startPolling(intervalMs = 60000) {
    refresh()
    if (started) return
    started = true
    timer = setInterval(refresh, intervalMs)
  }

  function stopPolling() {
    if (timer !== null) {
      clearInterval(timer)
      timer = null
    }
    started = false
  }

  // 按菜单 key 取对应待办数(供侧栏角标)。
  function countForMenu(key: string): number {
    switch (key) {
      case 'automation-review':
        return counts.value.automation
      case 'media-square-review':
        return counts.value.media_square
      case 'metric-automation-review':
        return counts.value.metric
      default:
        return 0
    }
  }

  return { counts, refresh, startPolling, stopPolling, countForMenu }
})
