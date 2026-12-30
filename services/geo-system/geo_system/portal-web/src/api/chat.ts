import http from './client'

export interface ChatSettings {
  id: number
  site_id: number
  tenant_id: number
  enabled: number
  agent_name: string
  agent_avatar_url: string
  welcome_message: string
  show_preset_questions: number
  preset_questions?: string[]
  system_prompt_extra: string
  conversion_goal_id: number
  // 是否自动识别对话中的联系方式并入库(R11);1=开(默认) 0=关。
  auto_capture_lead: number
  working_hours?: Record<string, unknown>
  monthly_message_limit: number
  monthly_used: number
  rag_top_k: number
  trigger_pages?: string[] | null
}

export interface ChatSession {
  id: number
  tenant_id: number
  site_id: number
  visitor_id: string
  visitor_ip: string
  user_agent: string
  locale: string
  referer: string
  started_at: string
  last_message_at?: string
  message_count: number
  lead_id: number
  resolved: string
  created_at: string
}

export interface ChatMessage {
  id: number
  session_id: number
  role: 'user' | 'assistant' | 'system'
  content: string
  citations?: Array<{ index: number; title: string; snippet: string }>
  tokens: number
  latency_ms: number
  feedback: 'up' | 'down' | ''
  created_at: string
}

export const chatApi = {
  getSettings(siteId: number) {
    return http.get<ChatSettings>(`/api/v1/portal/sites/${siteId}/chat-settings`)
  },
  saveSettings(siteId: number, payload: Partial<ChatSettings>) {
    return http.put(`/api/v1/portal/sites/${siteId}/chat-settings`, payload)
  },
  listSessions(params?: { site_id?: number; page?: number; page_size?: number }) {
    return http.get<{ items: ChatSession[]; total: number }>('/api/v1/portal/chat-sessions', { params })
  },
  sessionMessages(sid: number) {
    return http.get<{ session: ChatSession; messages: ChatMessage[] }>(`/api/v1/portal/chat-sessions/${sid}/messages`)
  },
  generatePresets(siteId: number) {
    return http.post<{ items: string[]; raw?: string; error?: string }>(
      `/api/v1/portal/sites/${siteId}/chat-settings/generate-presets`,
    )
  },
  // 客服头像上传:走后端安全图片上传(内容嗅探+重编码净化+禁 SVG),返回公网 URL,
  // 由调用方写回 agent_avatar_url。【不入图库】(品牌资产,不污染 AI 生图图库)。
  uploadAvatar(siteId: number, form: FormData) {
    return http.post<{ url: string }>(
      `/api/v1/portal/sites/${siteId}/chat-settings/avatar`,
      form,
      { headers: { 'Content-Type': 'multipart/form-data' } },
    )
  },
}
