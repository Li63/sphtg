import { describe, expect, it } from 'vitest'
import type { AccountView } from './api'
import {
  AI_SOURCE_LABELS, aiSourceLabels, filterAccounts, formatAiSourceLabels,
  isTerminalSessionStatus, pageCount, pageRows, requiresCandidateConfirmation, statusLabel,
} from './accountUtils'

function account(id: number, kind = 'selfmedia', platform = 'xhs', status = 'healthy'): AccountView {
  return {
    id, kind, platform_code: platform, account_name: `账号${id}`, status,
    credential_version: 1, created_by: 1, created_at: '2026-01-01T00:00:00Z',
    can_open: true, can_check: true, can_relogin: true, can_rename: true, can_delete: false, is_public_pool: false,
  }
}

describe('account list helpers', () => {
  it('maps self-media platforms to AI sources in the fixed display order', () => {
    expect(AI_SOURCE_LABELS).toEqual(['豆包', 'DeepSeek', '通义千问', '文心一言', '腾讯元宝'])
    expect(aiSourceLabels('douyin')).toEqual(['豆包'])
    expect(aiSourceLabels('douyin_article')).toEqual(['豆包'])
    expect(aiSourceLabels('csdn')).toEqual(['豆包'])
    expect(aiSourceLabels('baijiahao')).toEqual(['DeepSeek', '通义千问', '文心一言'])
    expect(aiSourceLabels('toutiao')).toEqual(AI_SOURCE_LABELS)
    expect(aiSourceLabels('sohu')).toEqual(AI_SOURCE_LABELS)
    expect(aiSourceLabels('netease')).toEqual(AI_SOURCE_LABELS)
    expect(aiSourceLabels('zhihu')).toEqual(AI_SOURCE_LABELS)
    expect(aiSourceLabels('qiehao')).toEqual(['DeepSeek', '通义千问', '腾讯元宝'])
    expect(aiSourceLabels('taojianghu')).toEqual(['DeepSeek', '通义千问'])
    expect(aiSourceLabels('yidian')).toEqual(['DeepSeek', '通义千问', '文心一言'])
    expect(aiSourceLabels('bilibili')).toEqual(['通义千问', '文心一言'])
    expect(aiSourceLabels('weixin_mp')).toEqual(['腾讯元宝'])
  })

  it('formats AI sources for account rows and unmapped add-account platforms', () => {
    expect(formatAiSourceLabels('toutiao')).toBe('豆包、DeepSeek、通义千问、文心一言、腾讯元宝')
    expect(formatAiSourceLabels('xiaohongshu')).toBe('—')
    expect(formatAiSourceLabels('xiaohongshu', '暂无明确映射')).toBe('暂无明确映射')
    expect(aiSourceLabels('unknown')).toEqual([])
  })

  it('filters by kind, platform, status and keyword', () => {
    const rows = [account(1), account(2, 'metric', 'doubao'), account(3, 'selfmedia', 'xhs', 'expired')]
    expect(filterAccounts(rows, 'selfmedia', 'xhs', 'expired', '账号3').map((item) => item.id)).toEqual([3])
  })

  it('paginates by twenty rows without an empty page', () => {
    const rows = Array.from({ length: 41 }, (_, index) => account(index + 1))
    expect(pageCount(rows.length)).toBe(3)
    expect(pageRows(rows, 3).map((item) => item.id)).toEqual([41])
    expect(pageRows(rows, 99).map((item) => item.id)).toEqual([41])
  })

  it('maps cloud health states to user labels', () => {
    expect(statusLabel('healthy')).toBe('有效')
    expect(statusLabel('expired')).toBe('登录失效')
    expect(statusLabel('unknown')).toBe('尚未检测')
  })

  it('stops normal polling while a saved candidate waits for confirmation', () => {
    expect(requiresCandidateConfirmation('confirmation_required')).toBe(true)
    expect(isTerminalSessionStatus('confirmation_required')).toBe(false)
    expect(isTerminalSessionStatus('success')).toBe(true)
    expect(isTerminalSessionStatus('action_required')).toBe(true)
  })

})
