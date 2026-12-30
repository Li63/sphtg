import http from './client'

// 代理操作审计日志(由后端中间件对成功的写请求自动记录)。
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
  list(params: { page?: number; page_size?: number }) {
    return http.get<{ items: AuditLog[]; total: number }>('/api/v1/agent/audit', { params })
  },
}
