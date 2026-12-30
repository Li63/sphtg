import http from './client'

// GEO 体检报告(agent 端:中心代理,须超管授权 geo_checkup_enabled)—— 售前模式:
// 体检对象是【还不是客户的公司】,公司/品牌词与行业由代理手填,不选企业;
// 执行用代理自己在「AI 账号管理」登录的账号池,不消耗任何企业算力。(PDF 出品方=代理白标品牌)
//
// 0172 双轨对齐(对齐 sale 版客户 GEO 分析):一次体检 = 曝光轨(LLM 生成不含品牌名的
// 求推荐搜索词,unbranded)+ 口碑轨(5 道带品牌名的负面探针,branded)两个并行任务;
// 跑完后 LLM 产出综合报告(6 维度锚点评分/竞品/建议/结构化汇总),负面三期定级仍为
// 确定性词表扫描。完整报告经体检专属 PDF 导出(/geo-checkup/:id/export-pdf)。
// 超管/节点代理的同能力入口在 admin 端。

const BASE = '/api/v1/agent/geo-checkup'
// 截图走 metric-ops 任务截图端点(cookie 鉴权,claims 已归到操作租户)。
const OPS_BASE = '/api/v1/agent/metric-ops'

export interface GeoCheckupRecord {
  id: number
  // 发起方操作租户(=体检任务归属租户):超管/节点=内部售前工作台组织;代理=代理组织
  agent_tenant_id: number
  // 售前模式恒 0;>0 = 旧版按企业体检的遗留记录
  customer_tenant_id: number
  task_id: number
  brand_name: string
  industry: string
  // 0172:曝光轨任务 id;0 = 旧版单轨记录(无曝光轨/无综合报告)
  visibility_task_id: number
  keyword_count: number
  industry_analysis: string
  report_status: '' | 'generating' | 'done' | 'failed'
  report_error: string
  report_at?: string
  created_by: number
  created_at: string
}

export interface GeoNegHit {
  query_id: number
  platform: string
  question: string
  strong?: string[] // 命中的严重负面标记(任一命中→反击期)
  mild?: string[] // 命中的轻负面标记(命中→至少稀释期)
  excerpt: string
  share_url?: string
}

export type GeoNegLevel = 'prevent' | 'dilute' | 'counter'

/** 单轨(曝光/口碑)任务状态摘要 */
export interface GeoTrack {
  task_id: number
  status: string
  progress: number
  answered: number
  total: number
  missing?: boolean
}

/** 曝光轨:一个搜索词在一个平台的执行明细 */
export interface GeoKwItem {
  query_id: number
  platform: string
  status: string
  mentioned: boolean
  response_text?: string
  screenshot_file?: string
  share_url?: string
  error?: string
}

/** 曝光轨:一个搜索词的跨平台对照 */
export interface GeoKeyword {
  keyword: string
  mentioned: boolean
  items: GeoKwItem[]
}

/** 口碑轨:一道探针在一个平台的执行明细 */
export interface GeoProbeItem {
  query_id: number
  platform: string
  status: string
  strong?: string[]
  mild?: string[]
  response_text?: string
  screenshot_file?: string
  share_url?: string
  error?: string
}

/** 口碑轨:一道探针的跨平台对照 */
export interface GeoProbe {
  question: string
  items: GeoProbeItem[]
}

/** 综合报告:维度评分 */
export interface GeoDimension {
  name: string
  score: number
  notes: string
}

/** 综合报告:竞品 */
export interface GeoCompetitor {
  name: string
  mentions_count: number
  notes: string
}

/** 综合报告:结构化执行摘要 */
export interface GeoReportSummary {
  headline: string
  exposure_summary: string
  reputation_summary: string
}

/** 综合报告:确定性关键数字(代码统计,非 LLM) */
export interface GeoKeyNumbers {
  platforms: number
  keywords: number
  vis_answered: number
  vis_mentioned: number
  mention_rate: number
  rep_answered: number
  neg_strong_count: number
  neg_mild_count: number
  competitor_count: number
}

/** 体检综合报告(LLM 产出 + 确定性统计) */
export interface GeoReport {
  overall_score: number
  dimensions: GeoDimension[]
  competitors: GeoCompetitor[]
  suggestions: string[]
  summary: GeoReportSummary
  summary_md: string
  key_numbers: GeoKeyNumbers
  neg_level: GeoNegLevel
  neg_level_label: string
  generated_at: string
}

export interface GeoCheckupPlan {
  keyword_count: number
  industry_analysis: string
  search_patterns: string[]
}

export interface GeoCheckupDetail {
  checkup: GeoCheckupRecord | null
  task_missing?: boolean
  // 合成总状态:running(任一轨活跃)/done(至少一轨完成)/failed;progress=均值
  status?: string
  progress?: number
  platforms?: string
  created_at?: string
  // 双轨状态
  visibility?: GeoTrack
  reputation?: GeoTrack
  // 出题快照
  plan?: GeoCheckupPlan
  // 口碑轨定级(确定性)
  answered?: number
  hits?: GeoNegHit[]
  neg_level?: GeoNegLevel
  neg_level_label?: string
  advice?: string
  // 双轨明细
  keywords?: GeoKeyword[]
  probes?: GeoProbe[]
  // 综合报告
  report?: GeoReport
  report_status?: '' | 'generating' | 'done' | 'failed'
  report_error?: string
}

export interface GeoCheckupListItem {
  checkup: GeoCheckupRecord
  status?: string
  progress?: number
  overall_score?: number
  report_score?: number
  neg_level?: GeoNegLevel
  neg_level_label?: string
  task_missing?: boolean
}

export const geoCheckupApi = {
  // 发起体检:brand_name 必填;industry 可空;keyword_count 曝光轨词数(1~10,默认 5)。
  // 发起内含 LLM 出题(可到几十秒),超时放宽到 120s。
  run(brandName: string, industry?: string, keywordCount?: number) {
    return http.post<{
      ok: boolean
      checkup: GeoCheckupRecord
      task_id: number
      visibility_task_id: number
      platforms: string[]
      plan: { industry: string; industry_analysis: string; search_patterns: string[]; keywords: string[] }
    }>(BASE, { brand_name: brandName, industry: industry || '', keyword_count: keywordCount || 5 }, { timeout: 120_000 })
  },
  // 发起方的体检记录列表(新→旧,含任务状态摘要)。
  list() {
    return http.get<{ items: GeoCheckupListItem[] }>(BASE, { headers: { 'X-Silent': 'true' } })
  },
  // 单条记录详情(双轨明细 + 定级 + 综合报告);进行中轮询用,错误由调用方处理。
  get(id: number) {
    return http.get<GeoCheckupDetail>(`${BASE}/${id}`, { headers: { 'X-Silent': 'true' } })
  },
  // 手动重新生成综合报告(done/failed 均可强制重跑;两轨须已全部终态)。
  regenerateReport(id: number) {
    return http.post<{ ok: boolean; report_status: string }>(`${BASE}/${id}/report/regenerate`)
  },
  // 体检专属 PDF(封面/执行摘要/两轨明细/附录截图,白标按归属解析)。
  exportPdf(id: number) {
    return http.get<ArrayBuffer>(`${BASE}/${id}/export-pdf`, { responseType: 'arraybuffer', timeout: 120_000 })
  },
  // 任务截图 URL(cookie 鉴权,<img>/<a-image> 直接可用)。
  screenshotURL(taskId: number, file: string) {
    return `${OPS_BASE}/tasks/${taskId}/screenshots/${encodeURIComponent(file)}`
  },
}
