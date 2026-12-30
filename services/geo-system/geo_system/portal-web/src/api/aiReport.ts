// api/aiReport.ts 企业 AI 数据看板「公开分享页」数据接口(免登录)。
// 由超管/代理对企业开启看板后生成的分享链接 /ai-report?code=<token> 调用。
import http from './client'

export interface AIHeadline {
  visibility_score: number   // AI 可见度综合分 0-100
  visibility_rate: number    // 可见占比 0-1
  top1_rate: number          // Top1 占比 0-1
  citation_rate: number      // 信源占比 0-1
  recommend_rate: number     // 推荐率 0-1
  monitored_answers: number  // AI 回答总数
  ai_platforms: number       // 覆盖 AI 平台数
  competitor_count: number   // 竞品数量
  source_count: number       // 信源平台数
  brand_hits: number         // 品牌被提及次数
  visibility_delta: number   // 环比(百分点)
  keywords_covered: number   // 累计覆盖关键词数(纯真实,词级覆盖台账)
}

export interface AIBenchmark {
  label: string
  value: number        // 0-1
  industry_avg: number // 0-1
  delta_pct: number    // 高于行业平均的百分点
}

export interface AIRankBucket {
  label: string
  rate: number // 0-1
}

export interface AIPlatformStat {
  platform_code: string
  name: string
  mention_rate: number // 可见占比 0-1
  top1_rate: number    // Top1 占比 0-1
  ai_answers: number
  brand_hits: number
  sentiment: number
}

export interface AITrend {
  buckets: string[]
  visibility: number[]   // 0-100
  mention_rate: number[] // 0-1
}

export interface AIDimension {
  dimension: string
  score: number
}

export interface AICompetitor {
  name: string
  visibility_rate: number // 可见占比 0-1
  citation_rate: number   // 信源占比 0-1
  ai_answers: number
  avg_position: number
  is_self: boolean
}

// 竞品 × 平台 能见度热力(竞品行=真实占比 / 本品牌行=展示口径与平台矩阵一致;无真实竞品提及时缺省 → 面板隐藏)
export interface AIHeatRow {
  name: string
  is_self: boolean
  values: number[] // 与 platforms 等长,各平台可见占比 0-1
}
export interface AICompetitorHeat {
  platforms: string[] // 列:平台显示名
  rows: AIHeatRow[]   // 行:本品牌 + 真实竞品
  max: number         // 全表最大单元值 0-1(着色归一)
}

// 顶部 KPI「近 7 日 vs 前 7 日」真实环比(rate 类为百分点,score 为分;基线不足时缺省)
export interface AIHeadlineDeltas {
  visibility_score: number
  visibility_rate: number
  top1_rate: number
  citation_rate: number
  recommend_rate: number
  keywords: number // 第6个 KPI(覆盖词/回答数)近7日新增
  window_label: string
}

export interface AICitation {
  source: string
  count: number
  share: number // 0-1
}

export interface AIKeyword {
  keyword: string
  covered: boolean
  hit_rate: number
  platforms: string[]
}

export interface AIAttribute {
  word: string
  weight: number
}

export interface AIKeywordRank {
  keyword: string
  count: number
}

export interface AIAnswerDetail {
  keyword?: string // 拓词:驱动该提问的关键词(source_words 首词)
  question: string
  platform: string
  mentioned: boolean
  rank: number
  sentiment?: string // positive/neutral/negative
  recommend?: string // strong/weak/none/negative
  excerpt?: string // AI 回答摘要(前若干字)
  share_url: string // 对话分享链接;"查看对话"打开它
  screenshot?: string // 截图相对路径(走鉴权截图 API;公开大屏不渲染)
  queried_at?: string // 查询时间(completed_at 日期,真实;空=无完成时间)
}

// ── 信源洞察(真实联网搜索链接按域名聚合;与 server citation_intel.go 同步) ──
export interface AICitationLink {
  title: string
  link: string
}
export interface AICitationDomain {
  domain: string
  site_name: string
  count: number
  share: number // 0-1
  is_owned: boolean
  platforms: string[]
  samples: AICitationLink[]
}
export interface AICitationHint {
  text: string
  action: '' | 'selfmedia' | 'media_square' | 'site' | 'knowledge'
}
export interface AICitationIntel {
  domains: AICitationDomain[]
  total: number
  owned_share: number
  third_share: number
  summary: string
  hints: AICitationHint[]
  updated_at: string
}
export interface AIKeywordProgress {
  pool_size: number
  covered: number
  rate: number // 0-1
  capped: boolean
}

export interface AISuggestion {
  title: string
  detail: string
  priority: string
}

export interface AIDashboard {
  headline: AIHeadline
  deltas?: AIHeadlineDeltas // 顶部 KPI 近7日真实环比(基线不足时缺省)
  benchmarks: AIBenchmark[]
  diagnosis: string[]
  ranking: AIRankBucket[]
  platforms: AIPlatformStat[]
  trend: AITrend // 月度
  trend_daily?: AITrend // 近30天按日(可能为空,前端回退月)
  trend_weekly?: AITrend // 近12周按周
  sentiment: { positive: number; neutral: number; negative: number }
  dimensions: AIDimension[]
  competitors: AICompetitor[]
  competitor_heat?: AICompetitorHeat // 竞品×平台 能见度热力(真实;无真实竞品提及时缺省)
  citation_sources: AICitation[]
  keyword_coverage: AIKeyword[]
  brand_attributes: AIAttribute[]
  keyword_ranking: AIKeywordRank[]
  answer_details: AIAnswerDetail[]
  suggestions: AISuggestion[]
  citation_intel?: AICitationIntel // 真实信源洞察(域名榜+被引用文章链接);无真实信源时缺省
  keyword_progress?: AIKeywordProgress // 拓词×测评覆盖进度
  updated_at: string
}

export interface AIDashboardBrand {
  name: string
  logo_url: string
  primary_color: string
  icp_number: string
  gongan_beian: string
  icp_link: string    // ICP 备案号链接(工信部),空=不展示链接
  gongan_link: string // 公安网备号链接(公安部备案查询),空=不展示链接
}

export interface AIReportResponse {
  subject_name: string
  subject_logo: string // 企业客户(被测主体)自己设置的 logo;与出品方品牌独立
  brand: AIDashboardBrand
  dashboard: AIDashboard
  generated_at: string
}

export const aiReportApi = {
  // 公开免登录;X-Silent 抑制全局错误 toast,由页面自行处理 404/异常。
  get(code: string) {
    return http.get<AIReportResponse>('/api/v1/public/ai-dashboard', {
      params: { code },
      headers: { 'X-Silent': 'true' },
    })
  },
}
