import http from './client'

// 文章规则模板(备语料·内容五阶体系):把一次生成要挨个选的全部参数打包成可复用预设。
// 单篇 / 批量 / 自动任务表单选中某套模板即可一键回填,不必每次逐项再选。
//
// params 是「表单字段 → 值」的松散对象:三个表单各自按自己支持的字段挑选回填
// (collect/apply 在各表单内实现),后端不做字段级解释 —— 新增参数零迁移。
export type RuleParams = Record<string, unknown>

export interface ArticleRuleTemplate {
  id: number
  seq_no: number
  tenant_id: number
  name: string
  category: RuleCategoryKey
  description: string
  params: RuleParams
  enabled: number // 1=启用 0=停用(生成表单选择器不展示)
  created_at: string
  updated_at: string
}

// 分类 key:内置五阶段(seed/compare/trust/convert/moat,产品默认)或企业自定义分类
// ("c<id>",0163;按 id 引用,改名不破引用)。
export type RuleCategoryKey = string

// 内置五阶段的 key 字面量(RULE_CATEGORY_META 静态元信息用)。
export type BuiltinRuleCategoryKey = 'seed' | 'compare' | 'trust' | 'convert' | 'moat'

// RuleCategory 后端下发的分类字典项(内置五类 + 本企业自定义,顺序即展示顺序;
// 随 list() 一并返回,选择器/管理页共用)。
export interface RuleCategory {
  key: string
  label: string
  builtin: boolean
  id?: number // 自定义分类的行 id(重命名/删除用);内置无
}

export interface RuleCategoryMeta {
  key: BuiltinRuleCategoryKey
  label: string
  layer: string // 所处漏斗层
  search: string // 用户这时在搜什么
  howto: string // 这类模板怎么配/怎么写
  color: string // AntD tag 色
}

// 分类元信息:管理页分组说明 + 生成页选择器提示共用(单一数据源,防文案漂移)。
export const RULE_CATEGORY_META: RuleCategoryMeta[] = [
  {
    key: 'seed',
    label: '认知种草',
    layer: '种草层',
    search: '刚意识到问题("孩子近视怎么控制")',
    howto: '科普 / 场景内容,把需求种进去;多铺量做覆盖',
    color: 'green',
  },
  {
    key: 'compare',
    label: '竞品对标',
    layer: '对比层',
    search: '货比三家("哪个牌子好、哪家靠谱")',
    howto: '对比 / 榜单;多铺量做覆盖',
    color: 'blue',
  },
  {
    key: 'trust',
    label: '信任背书',
    layer: '质疑层',
    search: '动心但不放心("真有效吗、是不是骗局")',
    howto: '答疑 / 辟谣 / 资质案例;精准促转化',
    color: 'gold',
  },
  {
    key: 'convert',
    label: '临门转化',
    layer: '决策层',
    search: '准备行动("多少钱、怎么联系")',
    howto: '报价 / 流程 / 联系方式;精准促转化',
    color: 'volcano',
  },
  {
    key: 'moat',
    label: '口碑护城',
    layer: '长期信任层',
    search: '负面、细分、地域("XX市有没有")',
    howto: '地域 / 细分 / 负面回应;长期守',
    color: 'purple',
  },
]

export function ruleCategoryMeta(key: string): RuleCategoryMeta | undefined {
  return RULE_CATEGORY_META.find((m) => m.key === key)
}

// 自定义分类的 tag 色板(内置五类各有品牌色;自定义按 id 稳定取色,视觉可区分)。
const CUSTOM_CATEGORY_COLORS = ['cyan', 'magenta', 'geekblue', 'orange', 'lime', 'red']

// ruleCategoryDisplay 分类展示信息统一出口:内置 → 富元信息(层/搜什么/怎么写);
// 自定义 → 企业自己起的名 + 通用提示。管理页分组头/选择器分组/表单提示共用。
export function ruleCategoryDisplay(c: RuleCategory): {
  label: string
  layer: string
  search: string
  howto: string
  color: string
} {
  const m = ruleCategoryMeta(c.key)
  if (c.builtin && m) return m
  return {
    label: c.label,
    layer: '自定义',
    search: '按您的业务自行归组',
    howto: '自定义分类:不影响内置五阶配比建议,按需使用',
    color: CUSTOM_CATEGORY_COLORS[Number(c.id || 0) % CUSTOM_CATEGORY_COLORS.length],
  }
}

// ruleSelectGroups 生成表单「规则模板选择器」的分组选项(单篇/批量/自动任务三表单共用):
// 分组顺序=后端字典顺序(内置五阶固定序在前、自定义其后);只列启用中的模板,空分组隐藏。
export function ruleSelectGroups(
  cats: RuleCategory[],
  templates: ArticleRuleTemplate[],
): { label: string; options: { value: number; label: string }[] }[] {
  return cats
    .map((c) => {
      const d = ruleCategoryDisplay(c)
      return {
        label: c.builtin ? `${d.label} · ${d.layer}` : `${d.label} · 自定义`,
        options: templates
          .filter((t) => t.category === c.key && t.enabled === 1)
          .map((t) => ({ value: t.id, label: t.name })),
      }
    })
    .filter((g) => g.options.length > 0)
}

export const articleRuleTemplatesApi = {
  list() {
    return http.get<{ items: ArticleRuleTemplate[]; categories: RuleCategory[] }>(
      '/api/v1/portal/article-rule-templates',
    )
  },
  create(payload: { name: string; category: RuleCategoryKey; description?: string; params: RuleParams }) {
    return http.post<ArticleRuleTemplate>('/api/v1/portal/article-rule-templates', payload)
  },
  update(
    id: number,
    payload: {
      name?: string
      category?: RuleCategoryKey
      description?: string
      params?: RuleParams
      enabled?: 0 | 1
    },
  ) {
    return http.put<ArticleRuleTemplate>(`/api/v1/portal/article-rule-templates/${id}`, payload)
  },
  remove(id: number) {
    return http.delete(`/api/v1/portal/article-rule-templates/${id}`)
  },

  // ── 自定义分类 CRUD(0163):内置五阶段之外,企业自建分类 ──
  createCategory(name: string) {
    return http.post<{ ok: boolean; category: RuleCategory }>('/api/v1/portal/article-rule-categories', { name })
  },
  renameCategory(id: number, name: string) {
    return http.put<{ ok: boolean; category: RuleCategory }>(`/api/v1/portal/article-rule-categories/${id}`, { name })
  },
  removeCategory(id: number) {
    return http.delete(`/api/v1/portal/article-rule-categories/${id}`)
  },
}
