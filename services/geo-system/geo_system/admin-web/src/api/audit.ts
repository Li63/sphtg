import http from './client'

// 超管侧操作审计日志:汇总「全部代理」的写操作(由后端中间件对成功写请求自动记录),
// 并附带 agent_tenant_id → 代理名 的映射,便于在列表里直接展示归属代理。
export interface AuditLog {
  id: number
  actor_user_id: number
  agent_tenant_id: number
  action: string // HTTP 方法
  path: string // 路由模式
  status: number
  ip: string
  created_at: string
}

export const auditApi = {
  // agents: agentTenantID(number) → 代理名(string),用于在表格里把归属代理 id 映射成名称。
  list(params: { page?: number; page_size?: number }) {
    return http.get<{ items: AuditLog[]; total: number; agents: Record<number, string> }>(
      '/api/v1/admin/audit',
      { params },
    )
  },
}
