import http from './client'

// 知识库「问卷问答」(备语料):客户轻松答 → 答不上来的硬事实标「待补」由运营查证补齐 →
// AI 按 8 个知识板块拼装成知识内容草稿(缺的按行业默认兜底并标注)→ 预览确认 → 入库进语料。

export interface QnrQuestion {
  key: string
  board: string
  text: string
  hint?: string
  hard?: boolean // 硬事实题(精确日期/编号):答不上来就标待补
}

export interface QnrAnswer {
  answer: string
  pending?: boolean // 待补:客户答不上来,由运营(代入企业)查证补齐
}

export interface QnrDraft {
  board: string
  board_label: string
  title: string
  content: string
  fallback?: boolean // 该板块无可用答案,内容为行业通用兜底,须核实
  knowledge_id?: number // 确认入库后的知识条目 id
}

export type QnrStatus = 'draft' | 'submitted' | 'assembled' | 'confirmed'

export interface Questionnaire {
  id: number
  seq_no: number
  tenant_id: number
  status: QnrStatus
  industry: string
  required_questions: QnrQuestion[]
  optional_questions: QnrQuestion[]
  answers: Record<string, QnrAnswer>
  drafts: QnrDraft[]
  submitted_at?: string
  confirmed_at?: string
  created_at: string
  updated_at: string
}

export interface QnrView {
  questionnaire: Questionnaire
  boards: { key: string; label: string }[]
  missing_keys: string[] // 必答区未处理(未答且未标待补)
  pending_keys: string[] // 已标待补、等运营补齐
  can_submit: boolean
  required_total: number
  required_done: number
}

// 历史轮次列表项(轮次全部保留,随时回看)
export interface QnrRound {
  id: number
  seq_no: number
  status: QnrStatus
  industry: string
  answered: number // 已作答题数
  stored: number // 已入库知识条数
  submitted_at?: string
  confirmed_at?: string
  created_at: string
}

const BASE = '/api/v1/portal/knowledge/questionnaire'

export const knowledgeQnrApi = {
  // 取最近一轮(含已入库完成态,可回看);从未填过自动开第一轮
  get() {
    return http.get<QnrView>(BASE)
  },
  // 上一轮已入库后开新一轮:inherit=true 改填(带上一轮答案改),false 从空白重新填
  renew(inherit: boolean) {
    return http.post<QnrView>(`${BASE}/renew`, { inherit })
  },
  // 全部轮次(倒序)
  history() {
    return http.get<{ rounds: QnrRound[] }>(`${BASE}/history`)
  },
  // 指定轮次详情(历史轮只读回看)
  getOne(id: number) {
    return http.get<QnrView>(`${BASE}/${id}`)
  },
  saveAnswers(id: number, payload: { industry?: string; answers: Record<string, QnrAnswer> }) {
    return http.put<QnrView>(`${BASE}/${id}/answers`, payload)
  },
  // AI 按行业出选答题(一个行业一套,平台缓存复用;force=true 重新出题)
  generateOptional(id: number, force = false) {
    return http.post<QnrView>(`${BASE}/${id}/optional-questions`, { force }, { timeout: 120_000 })
  },
  submit(id: number) {
    return http.post<QnrView>(`${BASE}/${id}/submit`)
  },
  // AI 按板块拼装知识草稿(8 板块逐个拼,约 1-2 分钟)
  assemble(id: number) {
    return http.post<QnrView>(`${BASE}/${id}/assemble`, {}, { timeout: 300_000 })
  },
  saveDrafts(id: number, drafts: QnrDraft[]) {
    return http.put<QnrView>(`${BASE}/${id}/drafts`, { drafts })
  },
  // 确认入库;上一轮问卷入库的同板块条目会被本轮内容替换(replaced),其余新建(created)
  confirm(id: number) {
    return http.post<{ created: number; replaced: number; detail: QnrView }>(
      `${BASE}/${id}/confirm`,
      {},
      { timeout: 120_000 },
    )
  },
}
