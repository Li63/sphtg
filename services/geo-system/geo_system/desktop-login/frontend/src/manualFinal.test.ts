import { describe, expect, it } from 'vitest'

import type { PublishAgentStatus } from './api'
import { autoFinalNotice, finalValidationNotice, manualFinalNotice, unknownFinalNotice } from './manualFinal'

const waiting: PublishAgentStatus = {
  active: true, can_start: false, batch_active: true,
  batch_processed: 0, batch_succeeded: 0, batch_failed: 0, batch_unknown: 0,
  record_id: 5963, article_id: 3054, article_title: '目标文章',
  account_id: 18, account_name: '平台账号', platform_code: 'sohu',
  final_submit_mode: 'manual_final',
  current_agent: 'PublisherAgent', current_step: '等待人工点击平台最终发布按钮',
  control_mode: 'manual_final_waiting', progress_percent: 90, status: 'paused', updated_at: '',
}

describe('manual final publish notice', () => {
  it('identifies the exact record, article and account only while waiting', () => {
    expect(manualFinalNotice(waiting)).toContain('记录 #5963 · 文章 #3054《目标文章》 · 账号 #18（平台账号）')
    expect(manualFinalNotice(waiting)).toContain('先取得该记录的单次发布授权')
    expect(manualFinalNotice(waiting)).toContain('只点击平台最终按钮一次')
    expect(manualFinalNotice(waiting)).toContain('若校验未通过，请停止操作并核对记录状态，不要再次点击')
    expect(manualFinalNotice({ ...waiting, control_mode: 'agent' })).toBe('')
    expect(manualFinalNotice({ ...waiting, record_id: 0 })).toBe('')
  })
})

describe('automatic final publish notice', () => {
  it('shows the server grant and never suggests retry after an unknown result', () => {
    const auto: PublishAgentStatus = { ...waiting, final_submit_mode: 'auto_final', control_mode: 'agent', status: 'running' }
    expect(autoFinalNotice(auto)).toContain('本轮自动最终提交授权')
    expect(autoFinalNotice({ ...auto, control_mode: 'human_active' })).toContain('自动提交已取消')
    expect(unknownFinalNotice({ ...auto, active: false, status: 'unknown' })).toContain('记录 #5963')
    expect(unknownFinalNotice({ ...waiting, active: false, status: 'idle', batch_unknown: 1 })).toContain('逐条核对平台收稿')
    expect(unknownFinalNotice({ ...waiting, active: true, status: 'running', batch_unknown: 1 })).toContain('本轮有 1 条')
    expect(unknownFinalNotice({ ...waiting, active: false, status: 'idle', batch_unknown: 0 })).toBe('')
    expect(autoFinalNotice(waiting)).toBe('')
  })

  it('keeps unknown record IDs visible after the next task replaces the active record', () => {
    const nextTask = { ...waiting, record_id: 6322, status: 'running',
      batch_unknown: 1, batch_unknown_record_ids: [6150] }
    const notice = unknownFinalNotice(nextTask)
    expect(notice).toContain('记录 #6150')
    expect(notice).not.toContain('记录 #6322')
    expect(notice).toContain('不要再次点击最终按钮或重新发起')
    const invalid = unknownFinalNotice({ ...nextTask, batch_unknown_record_ids: [6150, -1, NaN] })
    expect(invalid).not.toContain('记录 #-1')
    expect(invalid).not.toContain('NaN')
  })
})

describe('final validation failure notice', () => {
  it('names the fixed check and reason with a safe next step for this batch', () => {
    const failed = { ...waiting, active: false, status: 'idle', batch_failed: 1,
      final_validation: { record_id: 6322, check: 'fingerprint', reason: 'content_changed' } }
    expect(finalValidationNotice(failed)).toContain('记录 #6322：最终提交前的文章与账号校验未通过（文章内容已变化）')
    expect(finalValidationNotice(failed)).toContain('最终提交检查点前停止')
    expect(finalValidationNotice(failed)).toContain('请核对文章内容与当前账号')
    expect(finalValidationNotice(failed)).toContain('不会自动重试')
    expect(finalValidationNotice({ ...failed, batch_failed: 0 })).toBe('')
  })

  it('does not render arbitrary sidecar strings or override an unknown result', () => {
    const unknown = { ...waiting, active: false, status: 'unknown', batch_unknown: 1, batch_failed: 0,
      final_validation: { record_id: 6322, check: '<raw-page>', reason: 'cookie=secret' } }
    expect(finalValidationNotice(unknown)).toBe('')
    expect(unknownFinalNotice(unknown)).toContain('最终提交结果未知')
    const failed = { ...unknown, batch_failed: 1 }
    const notice = finalValidationNotice(failed)
    expect(notice).toContain('具体原因未能确认')
    expect(notice).not.toContain('raw-page')
    expect(notice).not.toContain('cookie=secret')
  })
})
