// ruleParams.ts 文章规则模板的参数包工具(备语料·内容五阶体系)。
//
// 参数包 = 「生成表单字段 → 值」的松散对象,由各生成表单自行 collect/apply(字段集不同):
//   单篇(ArticleGenerateView)/ 批量(ArticleBatchView)/ 自动任务(AutomationTemplatesView)。
// 这里只放三表单共用的:字段中文名表 + 只读摘要(管理页「查看参数」用),不做字段级校验 ——
// 应用时各表单只挑自己认识的键,模板因此对任何一个表单都不强耦合。
import type { RuleParams } from '@/api/articleRuleTemplates'

// 字段 → 中文名(展示用;新增生成参数记得补一行,漏了也只是摘要里显示原始键名,不影响回填)。
export const RULE_PARAM_LABELS: Record<string, string> = {
  keyword_group_id: '关键词矩阵',
  keyword_group_ids: '关键词矩阵(多选)',
  keyword_group_strategy: '矩阵挑选策略',
  keyword_pick: '聚焦词选取',
  prompt_template_id: '提示词模板',
  prompt_template_ids: '提示词模板(多选)',
  prompt_strategy: '模板挑选策略',
  conversion_goal_id: '转化目标',
  conversion_goal_ids: '转化目标(多选)',
  use_rag: '引用知识库(RAG)',
  kb_mode: '知识库引用方式',
  knowledge_item_ids: '指定知识条目',
  include_contact_info: '文章带联系方式',
  generate_summary: 'AI 生成摘要',
  sensitive_template_ids: '敏感话术模板',
  word_count: '目标字数',
  word_count_range: '字数范围',
  category_id: '文章分类',
  auto_cover: '自动配封面图',
  cover_image_source: '封面来源',
  cover_gallery_category_id: '封面图库分类',
  auto_inline: '正文自动插图',
  inline_image_source: '插图来源',
  inline_gallery_category_id: '插图图库分类',
  add_time_label: '标题加时间标签',
  optimize_title: '标题二次优化',
  title_add_time_label: '标题加时间标签',
  title_optimize: '标题二次优化',
  include_brand_in_title: '标题带品牌词',
  analyze_target_customer: '面向客户二次分析',
  keyword_group_pick: '矩阵取词方式',
  total_count: '批量篇数',
  auto_publish: '完成后自动发布',
  schedule_cron: '定时计划',
}

// 值 → 人话(布尔/来源枚举/数组);其余原样字符串化。
function humanizeValue(key: string, v: unknown): string {
  if (typeof v === 'boolean') return v ? '开' : '关'
  if (v === 1 && /^(auto_|use_|include_|generate_|optimize_|add_|analyze_|title_)/.test(key)) return '开'
  if (v === 0 && /^(auto_|use_|include_|generate_|optimize_|add_|analyze_|title_)/.test(key)) return '关'
  if (key.endsWith('image_source')) return v === 'gallery' ? '图库选图' : 'AI 生成'
  if (key === 'keyword_group_strategy' || key === 'prompt_strategy') {
    return ({ random: '随机', round_robin: '轮流', first: '总是第一个' } as Record<string, string>)[String(v)] || String(v)
  }
  if (Array.isArray(v)) return v.length ? `${v.length} 项` : '未选'
  if (v === null || v === undefined || v === '') return '未设置'
  return String(v)
}

// summarizeRuleParams 把参数包翻译成 [{label, value}] 供只读展示;键序稳定(按标签表顺序,未知键排尾)。
export function summarizeRuleParams(params: RuleParams | null | undefined): { label: string; value: string }[] {
  if (!params) return []
  const known = Object.keys(RULE_PARAM_LABELS).filter((k) => k in params)
  const unknown = Object.keys(params).filter((k) => !(k in RULE_PARAM_LABELS))
  return [...known, ...unknown].map((k) => ({
    label: RULE_PARAM_LABELS[k] || k,
    value: humanizeValue(k, params[k]),
  }))
}

// pickKnown 应用模板时的通用小工具:从参数包里取键(存在才回填,避免把表单字段覆盖成 undefined)。
// ⚠ 泛型只是类型断言、无运行时校验:布尔/数字/数组请改用下方 pickBool/pickInt/pickIdArray,
// 它们对脏值(如字符串 "false"、"0")做真实归一,避免 `!!v` 把 "false" 当成 true。
export function pickKnown<T>(params: RuleParams, key: string, assign: (v: T) => void): void {
  if (params && key in params && params[key] !== undefined && params[key] !== null) {
    assign(params[key] as T)
  }
}

// coerceBool 运行时把任意存储值归一为布尔:识别 true/1/"1"/"true"/"yes"/"on";
// 关键:字符串 "false"/"0"/"" 归 false(旧 `!!v` 对非空字符串恒 true,会把关的开关误开)。
function coerceBool(v: unknown): boolean {
  if (typeof v === 'boolean') return v
  if (typeof v === 'number') return v !== 0
  if (typeof v === 'string') {
    const s = v.trim().toLowerCase()
    return s === '1' || s === 'true' || s === 'yes' || s === 'on'
  }
  return false
}

// pickBool 存在即按运行时归一回填布尔。
export function pickBool(params: RuleParams, key: string, assign: (v: boolean) => void): void {
  if (params && key in params && params[key] !== undefined && params[key] !== null) {
    assign(coerceBool(params[key]))
  }
}

// pickInt 存在即回填整数(可解析才回填,脏值走 fallback);字符串数字也接受。
export function pickInt(params: RuleParams, key: string, assign: (v: number) => void, fallback = 0): void {
  if (!params || !(key in params)) return
  const raw = params[key]
  if (raw === undefined || raw === null || raw === '') {
    assign(fallback)
    return
  }
  const n = typeof raw === 'number' ? raw : parseInt(String(raw), 10)
  assign(Number.isFinite(n) ? n : fallback)
}

// pickIdArray 存在即回填正整数 id 数组(过滤非数字/非正/重复;非数组归空)。
export function pickIdArray(params: RuleParams, key: string, assign: (v: number[]) => void): void {
  if (!params || !(key in params)) return
  const raw = params[key]
  if (!Array.isArray(raw)) {
    assign([])
    return
  }
  const seen = new Set<number>()
  const out: number[] = []
  for (const item of raw) {
    const n = typeof item === 'number' ? item : parseInt(String(item), 10)
    if (Number.isFinite(n) && n > 0 && !seen.has(n)) {
      seen.add(n)
      out.push(n)
    }
  }
  assign(out)
}

// pickEnum 存在即回填枚举(不在 allowed 里则用 fallback)。
export function pickEnum<T extends string>(params: RuleParams, key: string, allowed: readonly T[], assign: (v: T) => void, fallback: T): void {
  if (!params || !(key in params)) return
  const raw = params[key]
  const s = typeof raw === 'string' ? raw : ''
  assign((allowed as readonly string[]).includes(s) ? (s as T) : fallback)
}
