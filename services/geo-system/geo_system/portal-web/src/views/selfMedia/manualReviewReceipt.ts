import type { ManualActionBlockReason, ManualRetryRequest, ManualReviewRequest, RecordDTO } from '@/api/selfMedia'

export function requiresDesktopReceipt(record: Pick<RecordDTO, 'execution_channel' | 'status'>): boolean {
  return record.execution_channel === 'desktop' && (record.status === 'unknown' || record.status === 'failed')
}

export function manualReviewRequest(
  record: Pick<RecordDTO, 'execution_channel' | 'status' | 'platform_code' | 'manual_review_token' | 'manual_review_actions'>,
  outcome: '' | 'success' | 'failed',
  exactVerified: boolean,
  reviewStatus: '' | 'pending_review' | 'published' | 'review_rejected' = '',
  observedAt = '',
  riskConfirmed = false,
): ManualReviewRequest | null {
  if (!outcome || !record.manual_review_token ||
      (record.manual_review_actions?.review_kind === 'pre_submit_after_manual_retry' && outcome !== 'failed')) return null
  const request: ManualReviewRequest = { outcome, expected_token: record.manual_review_token || '' }
  if (outcome === 'failed') {
    return riskConfirmed ? { ...request, duplicate_publish_risk_confirmed: true } : null
  }
  if (!requiresDesktopReceipt(record)) return request
  if (!exactVerified || (reviewStatus !== 'pending_review' && reviewStatus !== 'published' && reviewStatus !== 'review_rejected') ||
    !observedAt || Number.isNaN(Date.parse(observedAt))) return null
  return {
    ...request,
    platform_review_status: reviewStatus,
    platform_observed_at: observedAt,
    exact_account_article_verified: true,
  }
}

export function manualRetryRequest(
  record: Pick<RecordDTO, 'manual_review_token' | 'manual_review_actions'>,
  reviewID: number | undefined,
  riskConfirmed: boolean,
): ManualRetryRequest | null {
  if (!record.manual_review_actions?.can_retry || !record.manual_review_token ||
      !Number.isSafeInteger(reviewID) || !reviewID || reviewID <= 0 || !riskConfirmed) return null
  return { review_id: reviewID, expected_token: record.manual_review_token, duplicate_publish_risk_confirmed: true }
}

const actionBlockMessages: Record<ManualActionBlockReason, string> = {
  already_reviewed: '这轮人工核验已登记，请查看当前记录状态。',
  not_final_submit_record: '该记录没有最终提交检查点，不能使用最终提交人工核验。',
  acceptance_locked: '验收记录受保护，不能从这里核验或重发。',
  auto_checking: '系统正在只读核验，完成后再查看人工操作入口。',
  receipt_exists: '已有平台收稿凭证，不能标记未确认收稿或重发。',
  verification_revoked: '自动核验结果已撤销，请按记录状态处理。',
  record_not_reviewable: '当前记录状态不支持人工核验。',
  review_required: '请先对这条记录完成平台人工核验。',
  review_evidence_missing: '缺少与当前记录匹配的人工核验审计，重发继续受保护。',
  retry_already_used: '这轮核验的单次重发资格已使用；下一轮需重新核验。',
}

export function manualActionBlockMessage(reason: ManualActionBlockReason | undefined): string {
  return reason ? actionBlockMessages[reason] : '当前记录不能执行该操作，请刷新查看。'
}
