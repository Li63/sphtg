import type { RecordDTO } from '@/api/selfMedia'

export function finalSubmitProtected(record: RecordDTO): boolean {
  if (record.historical_submit_protected) return true
  const durableEvidence = !!record.final_submit_started_at ||
    !!record.platform_post_id ||
    !!record.published_url ||
    !!record.published_at
  if (durableEvidence) return true
  if (typeof record.final_submit_protected === 'boolean') {
    return record.final_submit_protected
  }
  return record.error_code === 'submit_result_unknown' ||
    (record.error_code === 'unknown' && record.execution_channel !== 'desktop')
}

export function isPreSubmitContentRejection(record: RecordDTO): boolean {
  // Retry protection is deliberately more conservative than submission
  // evidence. A protected historical record can still lack proof of a final
  // submit and must not be described as a platform rejection.
  const finalSubmitEvidence = !!record.final_submit_started_at ||
    !!record.platform_post_id ||
    !!record.published_url ||
    !!record.published_at
  return record.error_code === 'content_rejected' && !finalSubmitEvidence
}
