// A successful mock record is a local simulation, never a platform receipt.
export const publishStatuses = {
  success: { label: '模拟完成，未外发', badge: 'badge-blue' },
  queued_browser_rpa: { label: '已排队，尚未执行', badge: 'badge-amber' },
  pending_verify: { label: '待核对', badge: 'badge-amber' },
  cancelled_before_submit: { label: '已取消，未提交', badge: 'badge-gray' },
  failed: { label: '发布失败', badge: 'badge-red' },
}

interface PublishRecord {
  status: string
  provider?: string
  publish_mode?: string
}

export function publishStatus(record: PublishRecord) {
  // Legacy workspace records lack a provider. All legacy successes were simulations.
  if (record.status === 'success' && record.provider && record.provider !== 'mock' && record.publish_mode !== 'demo') {
    return publishStatuses.pending_verify
  }
  if (Object.hasOwn(publishStatuses, record.status)) {
    return publishStatuses[record.status as keyof typeof publishStatuses]
  }
  return { label: '状态未知', badge: 'badge-gray' }
}

export function publishBatchSummary(batch: { batch_id: string; records?: PublishRecord[] }) {
  const counts = new Map<string, number>()
  for (const record of batch.records || []) {
    const { label } = publishStatus(record)
    counts.set(label, (counts.get(label) || 0) + 1)
  }
  const summary = [...counts].map(([label, count]) => `${count} 条${label}`).join(' · ')
  return `${summary || '请查看逐账号发布记录'}（批次 ${batch.batch_id}）`
}
