import http from './client'

// AdminDashboardSummary 超管仪表盘聚合数据。
//
// 后端实现:server/internal/app/handlers/dashboard.go AdminSummary,
// 单接口跨租户聚合,首屏一次拉完。命中口径与 portal 看板对齐:
// 优先 metric_query_insights.brand_mentioned,无 insight 的旧 query 回退
// metric_queries.mentioned_brand,避免历史数据"突然变零"。
export interface AdminDashboardSummary {
  orgs: number
  users: number
  articles: number
  publishes: number
  metric_tasks: number
  metric_tasks_done: number
  metric_queries: number
  brand_hits: number
  exposure_rate: number // 0-1 小数
  platforms_active: number
}

// 三类审核的待办计数(侧栏角标 / 仪表盘待办卡)。
export interface AdminPendingCounts {
  automation: number
  media_square: number
  metric: number
  total: number
}

export const dashboardApi = {
  summary() {
    return http.get<AdminDashboardSummary>('/api/v1/admin/dashboard/summary')
  },
  /** 三类审核待办数量,轻量只读,可周期轮询。 */
  pendingCounts() {
    return http.get<AdminPendingCounts>('/api/v1/admin/review/pending-counts')
  },
}
