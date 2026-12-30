import http from './client'

export interface OrgSelf {
  id: number
  name: string
  display_name: string
  logo_url: string
  industry: string
  description: string
  contact_email: string
  contact_phone: string
  // 后端 Organization 上已有的扩展联系字段。
  // portal /org/me 直接返回完整对象,这里补类型用于"转化目标-从企业资料拉取"等场景。
  wechat?: string
  address?: string
  slogan?: string
  business_hours?: string
  status: number
  cert_status: 'unverified' | 'pending' | 'verified' | 'rejected'
  cert_payload?: Record<string, unknown>
  cert_submitted_at?: string
  cert_reviewed_at?: string
  cert_review_note?: string
  service_plan: string
  service_started_at?: string
  service_expires_at?: string
  // 企业级功能开关(0=关 / 1=开):是否允许在钱包页发起充值下单、余额兑换算力。
  // 后端在关闭时会拦截下单/兑换并返回 403(recharge_disabled / exchange_disabled),
  // 前端据此预先禁用入口;字段缺失(老后端)按启用处理,仅靠提交错误兜底。
  recharge_enabled?: number
  credit_exchange_enabled?: number
}

export interface CertPayload {
  legal_name: string
  unified_social_code: string
  representative: string
  representative_id?: string
  business_license_url?: string
  brand_intro?: string
  industry?: string
  website?: string
  remark?: string
}

// LLMModelOption 平台可选 LLM 模型(不含 key)。
export interface LLMModelOption {
  id: number
  name: string
  model: string
}

export const orgApi = {
  me() {
    return http.get<OrgSelf>('/api/v1/portal/org/me')
  },
  // 平台可选 LLM 模型列表(供门户模型切换器)。
  llmModels() {
    return http.get<{ items: LLMModelOption[] }>('/api/v1/portal/llm-models')
  },
  // 切换企业选用的 LLM 模型;providerId=0 表示用平台默认(按优先级自动)。
  setLLMModel(providerId: number) {
    return http.post<{ ok: boolean; provider_id: number }>('/api/v1/portal/llm-model', {
      provider_id: providerId,
    })
  },
  update(payload: Partial<OrgSelf>) {
    return http.put<{ ok: boolean }>('/api/v1/portal/org/me', payload)
  },
  submitCert(payload: CertPayload) {
    return http.post<OrgSelf>('/api/v1/portal/org/me/cert', payload)
  },
  // 认证图片(营业执照等)本地上传:存盘返回公网 URL,写回 business_license_url;
  // 走 cert/ 子目录、【不进媒体图库】(证件非创作素材)。仅 PNG/JPEG ≤2MB,后端嗅探+重编码净化。
  uploadCertImage(fd: FormData) {
    return http.post<{ url: string }>('/api/v1/portal/cert/upload', fd)
  },
}
