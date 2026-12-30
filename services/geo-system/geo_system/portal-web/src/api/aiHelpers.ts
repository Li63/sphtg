import http from './client'

// 通用 AI 辅助接口:供多个入口的"业务线索/hint"输入框一键自动填充。
// 服务端会基于企业资料 + 知识库片段产出一段 60-120 字的业务描述。
// 通用 AI 辅助响应:除文案本体外,返回 has_org / has_kb / warn 让前端
// 决定是否提示"建议先去补企业资料"。
export interface AIHelperResp {
  text: string
  has_org?: boolean
  has_kb?: boolean
  warn?: string
}

// AIReadiness 是"AI 上下文准备度"探测接口的返回。
//
// 设计原则:不暴露任何 LLM 内部细节(模型名/token 数/向量库),
// 只回答企业能感知的"业务事实",前端拿它在 AI 入口按钮旁显示徽章:
//   - 缺 logo → "未配企业 Logo,生图效果可能打折"
//   - 缺 industry → "未填行业,AI 文案会偏通用化"
//   - 知识库为空 → "知识库未上传,AI 只能基于企业资料生成"
//
// industry / display_name 仅用于在徽章 tooltip 里展示"AI 已基于:行业=xxx",
// 方便用户判断 AI 抓到的上下文是否符合预期。
export interface AIReadiness {
  has_logo: boolean
  has_industry: boolean
  has_description: boolean
  has_contact: boolean
  display_name: string
  industry: string
  knowledge_items: number
}

// LLM_TIMEOUT 给"会真正调一次大模型"的 AI 辅助接口用的请求超时(毫秒)。
// 全局 axios 默认 30s 对整页布局这种最重的单次生成根本不够(后端 nonStreamTimeout 兜底到 240s),
// 30s 内 axios 会主动 abort 成 ECONNABORTED,被拦截器误判成"网络不畅"——这正是"AI 生成失败"的真因。
// 这里按调用轻重分档覆盖全局超时:整页布局最重给 120s,整 block/list/schema 给 90s,短文案给 60s。
const LLM_TIMEOUT = { LAYOUT: 120000, BLOCK: 90000, HINT: 60000 }

export const aiHelpersApi = {
  businessHint(payload: { purpose?: 'keyword-matrix' | 'conversion-goal'; extra?: string }) {
    return http.post<AIHelperResp>('/api/v1/portal/ai-helpers/business-hint', payload, { timeout: LLM_TIMEOUT.HINT })
  },
  siteCopy(payload: {
    block_type: string
    prop_key: string
    current?: string
    block_props?: Record<string, unknown>
    site_name?: string
  }) {
    return http.post<AIHelperResp>('/api/v1/portal/ai-helpers/site-copy', payload, { timeout: LLM_TIMEOUT.HINT })
  },
  // readiness 缓存友好(后端纯查 DB),前端常驻 store / sessionStorage 即可,
  // 用户在「企业认证」/「知识库」改完后再主动刷新。
  readiness() {
    return http.get<AIReadiness>('/api/v1/portal/ai-helpers/readiness')
  },
  // siteFillBlock 整 block AI 填充,一次性返回严格按 schema 的 props(含 list)。
  // 图片字段返回空字符串 — 由用户后续在图库选或 AI 生图,不让 LLM 编 URL。
  siteFillBlock(payload: {
    block_type: string
    current_props?: Record<string, unknown>
    site_name?: string
  }) {
    return http.post<{
      props: Record<string, unknown>
      has_org?: boolean
      has_kb?: boolean
      warn?: string
    }>('/api/v1/portal/ai-helpers/site-fill-block', payload, { timeout: LLM_TIMEOUT.BLOCK })
  },
  // siteFillList 仅填某个 list 字段,不影响 block 其它 props。
  // count 不传时由后端按 block:list_key 给一个默认值(如 features 6 条、faq 5 条)。
  siteFillList(payload: {
    block_type: string
    list_key: string
    count?: number
    sibling_props?: Record<string, unknown>
  }) {
    return http.post<{
      items: Array<Record<string, unknown>>
      has_org?: boolean
      has_kb?: boolean
      warn?: string
    }>('/api/v1/portal/ai-helpers/site-fill-list', payload, { timeout: LLM_TIMEOUT.BLOCK })
  },
  // siteSchema 基于企业资料/知识库生成 schema.org 结构化数据(JSON-LD),注入 AI 官网页面 <head>。
  // 返回的 schema 已是规整 + 校验过的 compact JSON 字符串(可直接落 page.schema_jsonld)。
  siteSchema(payload: {
    site_name?: string
    site_url?: string
    page_title?: string
    page_summary?: string
    current?: string
  }) {
    return http.post<{
      schema: string
      has_org?: boolean
      has_kb?: boolean
      warn?: string
    }>('/api/v1/portal/ai-helpers/site-schema', payload, { timeout: LLM_TIMEOUT.BLOCK })
  },
  // siteSeo 给"页面设置"的 SEO 标题 / 描述做一键 AI 生成。
  // field 决定生成标题还是描述;page_summary 传当前页可见文案做 grounding;current 传已填内容做底稿。
  siteSeo(payload: {
    field: 'title' | 'description'
    page_name?: string
    page_summary?: string
    current?: string
    site_name?: string
  }) {
    return http.post<AIHelperResp>('/api/v1/portal/ai-helpers/site-seo', payload, { timeout: LLM_TIMEOUT.HINT })
  },
  // siteLayout 基于企业资料/知识库 + 一句业务描述,AI 生成整页区块布局(BlockNode 数组)。
  // type/variant 严格限定在区块目录内,props 逐块按 schema 过滤(图片空、链接站内、list 截断)。
  // page_name 传当前页面名作 grounding(描述留空时也能按页名+知识库生成)。
  siteLayout(payload: { description?: string; page_kind?: string; page_name?: string; site_name?: string }) {
    // X-Silent:由调用方(genAILayout)自己 catch 并给出区分"超时/业务错误"的精确提示,
    // 不让全局拦截器再弹一条"网络不畅",避免超时时双弹窗(原 bug)。
    return http.post<{
      blocks: Array<{ type: string; variant?: string; props?: Record<string, unknown> }>
      has_org?: boolean
      has_kb?: boolean
      warn?: string
    }>('/api/v1/portal/ai-helpers/site-layout', payload, {
      timeout: LLM_TIMEOUT.LAYOUT,
      headers: { 'X-Silent': '1' },
    })
  },
  // siteLayoutHint 为「整页布局」弹窗的描述框一键起草页面目标(按当前页名 + 企业资料 + 知识库)。
  siteLayoutHint(payload: { page_name?: string; page_kind?: string }) {
    return http.post<AIHelperResp>('/api/v1/portal/ai-helpers/site-layout-hint', payload, {
      timeout: LLM_TIMEOUT.HINT,
      headers: { 'X-Silent': '1' },
    })
  },
}
