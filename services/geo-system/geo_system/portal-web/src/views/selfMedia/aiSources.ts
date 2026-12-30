/**
 * 自媒体平台作为哪些 AI 平台的常见内容信源。
 *
 * 这份映射仅用于前端运营提示，不参与账号能力判断，也不会随 API 请求提交。
 */
export const AI_SOURCE_LABEL_ORDER = [
  '豆包',
  'DeepSeek',
  '通义千问',
  '文心一言',
  '腾讯元宝',
] as const

export type AISourceLabel = (typeof AI_SOURCE_LABEL_ORDER)[number]

export type AISourceSelfMediaPlatformCode =
  | 'douyin'
  | 'douyin_article'
  | 'csdn'
  | 'baijiahao'
  | 'toutiao'
  | 'sohu'
  | 'netease'
  | 'zhihu'
  | 'qiehao'
  | 'taojianghu'
  | 'yidian'
  | 'bilibili'
  | 'weixin_mp'

export const SELF_MEDIA_AI_SOURCE_LABELS: Readonly<
  Record<AISourceSelfMediaPlatformCode, readonly AISourceLabel[]>
> = {
  douyin: ['豆包'],
  douyin_article: ['豆包'],
  csdn: ['豆包'],
  baijiahao: ['DeepSeek', '通义千问', '文心一言'],
  toutiao: ['豆包', 'DeepSeek', '通义千问', '文心一言', '腾讯元宝'],
  sohu: ['豆包', 'DeepSeek', '通义千问', '文心一言', '腾讯元宝'],
  netease: ['豆包', 'DeepSeek', '通义千问', '文心一言', '腾讯元宝'],
  zhihu: ['豆包', 'DeepSeek', '通义千问', '文心一言', '腾讯元宝'],
  qiehao: ['DeepSeek', '通义千问', '腾讯元宝'],
  taojianghu: ['DeepSeek', '通义千问'],
  yidian: ['DeepSeek', '通义千问', '文心一言'],
  bilibili: ['通义千问', '文心一言'],
  weixin_mp: ['腾讯元宝'],
}

export function aiSourceLabelsForPlatform(platformCode: string): readonly AISourceLabel[] {
  return SELF_MEDIA_AI_SOURCE_LABELS[platformCode as AISourceSelfMediaPlatformCode] || []
}

export function formatAISourceLabels(platformCode: string, fallback = '—'): string {
  const labels = aiSourceLabelsForPlatform(platformCode)
  return labels.length ? labels.join('、') : fallback
}
