import type { PreSubmitRecoveryStatus, PreSubmitRetryRequest, PreSubmitReviewRequest, RecordDTO } from '@/api/selfMedia'

export function isDesktopPreSubmitFailure(record: RecordDTO): boolean {
  return record.platform_code === 'csdn' && record.execution_channel === 'desktop' &&
    record.status === 'failed' && record.error_code === 'desktop_pre_submit_validation_failed'
}

export function canPreSubmitReview(record: RecordDTO): boolean {
  return isDesktopPreSubmitFailure(record) && !record.final_submit_protected &&
    !!record.manual_review_token
}

export function localObservedAtInput(date: Date): string {
  const two = (value: number) => String(value).padStart(2, '0')
  return `${date.getFullYear()}-${two(date.getMonth() + 1)}-${two(date.getDate())}T${two(date.getHours())}:${two(date.getMinutes())}`
}

export function preSubmitReviewRequest(
  record: RecordDTO | null,
  evidenceSHA256: string,
  observedAt: string,
  exactVerified: boolean,
  draftOnlyVerified: boolean,
  listsChecked: boolean,
): PreSubmitReviewRequest | null {
  if (!record || !canPreSubmitReview(record) || !/^[a-fA-F0-9]{64}$/.test(evidenceSHA256.trim()) ||
      !exactVerified || !draftOnlyVerified || !listsChecked) return null
  const observed = new Date(observedAt)
  if (!observedAt || Number.isNaN(observed.getTime()) || observed.getTime() > Date.now()) return null
  return {
    expected_token: record.manual_review_token!,
    evidence_sha256: evidenceSHA256.trim().toLowerCase(),
    platform_observed_at: observed.toISOString(),
    exact_account_article_verified: true,
    draft_only_verified: true,
    published_and_review_lists_checked: true,
  }
}

export function preSubmitRetryRequest(
  record: RecordDTO | null,
  recovery: PreSubmitRecoveryStatus | null,
  evidenceSHA256: string,
  observedAt: string,
  exactVerified: boolean,
  draftOnlyVerified: boolean,
  listsChecked: boolean,
  singleRecordAuthorized: boolean,
  typedRecordID: string,
): PreSubmitRetryRequest | null {
  if (!record || !recovery || !recovery.retry_ready || !recovery.dry_run_passed ||
      !Number.isSafeInteger(recovery.review_id) || recovery.review_id <= 0 ||
      !recovery.record_token || !singleRecordAuthorized || typedRecordID.trim() !== String(record.id)) return null
  const review = preSubmitReviewRequest(record, evidenceSHA256, observedAt,
    exactVerified, draftOnlyVerified, listsChecked)
  if (!review) return null
  return {
    ...review,
    expected_token: recovery.record_token,
    review_id: recovery.review_id,
    single_record_retry_authorized: true,
  }
}
