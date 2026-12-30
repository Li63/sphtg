import http from './client'

// Provider 类型只保留实际有业务用途的两类:
// - llm:文本对话 / 文章生成 / 文案重写,任何 OpenAI 兼容协议厂商
// - image:文生图 / 封面图,目前对接 duomi (gpt-image-2) 等
// embedding 由内置向量化方案承担,不再需要用户配置 provider;vision(图像理解)尚无场景
export type ProviderKind = 'llm' | 'image'

export interface Provider {
  id: number
  tenant_id: number
  kind: ProviderKind
  name: string
  driver: string
  base_url: string
  model: string
  enabled: number
  multimodal?: number // 是否多模态模型(可看图,用于图片标注/智能选图);仅 llm kind 有意义
  captcha_recognition?: number // 是否用于验证码识别;仅多模态可选(非多模态时后端强制归 0)
  max_tokens?: number // 单次输出 token 上限;0=不限(用供应商默认)。仅 llm kind 有意义
  priority: number
  extra?: unknown
  created_at: string
  updated_at: string
}

export interface SavePayload {
  id?: number
  kind: ProviderKind
  name: string
  driver: string
  base_url?: string
  api_key?: string // 留空 = 编辑时不修改
  model?: string
  enabled?: number
  multimodal?: number // 是否多模态模型(可看图);仅 llm kind 有意义
  captcha_recognition?: number // 是否用于验证码识别;仅多模态可选(非多模态时后端强制归 0)
  max_tokens?: number // 单次输出 token 上限;0=不限(用供应商默认)。仅 llm kind 有意义
  priority?: number
  // image kind 用,落到 provider.extra JSON 列;后端 imagegen 域读取 poll_timeout_sec
  // / poll_interval_ms / request_timeout_sec 三个字段
  extra?: Record<string, unknown>
}

export const providersApi = {
  list(params: { kind?: string; tenant_id?: number }) {
    return http.get<{ items: Provider[] }>('/api/v1/admin/providers', { params })
  },
  save(payload: SavePayload, tenant_id?: number) {
    const url = tenant_id !== undefined ? `/api/v1/admin/providers?tenant_id=${tenant_id}` : '/api/v1/admin/providers'
    if (payload.id) {
      return http.put<Provider>(`/api/v1/admin/providers/${payload.id}${tenant_id !== undefined ? `?tenant_id=${tenant_id}` : ''}`, payload)
    }
    return http.post<Provider>(url, payload)
  },
  remove(id: number) {
    return http.delete(`/api/v1/admin/providers/${id}`)
  },
}
