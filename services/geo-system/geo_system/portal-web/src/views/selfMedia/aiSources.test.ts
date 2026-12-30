import assert from 'node:assert/strict'
// @ts-expect-error Node's type-stripping test runner requires the explicit .ts suffix.
import { AI_SOURCE_LABEL_ORDER, SELF_MEDIA_AI_SOURCE_LABELS, aiSourceLabelsForPlatform, formatAISourceLabels } from './aiSources.ts'

const expected = {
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
} as const

assert.deepEqual(SELF_MEDIA_AI_SOURCE_LABELS, expected)
assert.deepEqual(aiSourceLabelsForPlatform('douyin'), ['豆包'])
assert.deepEqual(aiSourceLabelsForPlatform('douyin_article'), ['豆包'])
assert.deepEqual(aiSourceLabelsForPlatform('unknown'), [])
assert.equal(formatAISourceLabels('toutiao'), '豆包、DeepSeek、通义千问、文心一言、腾讯元宝')
assert.equal(formatAISourceLabels('unknown'), '—')
assert.equal(formatAISourceLabels('unknown', '暂无明确映射'), '暂无明确映射')

const orderIndex = new Map(AI_SOURCE_LABEL_ORDER.map((label, index) => [label, index]))
for (const labels of Object.values(SELF_MEDIA_AI_SOURCE_LABELS)) {
  const positions = labels.map((label) => orderIndex.get(label))
  assert.deepEqual(positions, [...positions].sort((a, b) => Number(a) - Number(b)))
}
