// @ts-expect-error Node's built-in TypeScript runner requires the source extension.
import { safeHttpHref } from './safeHttpHref.ts'

export interface MetricEvidenceCitation {
  title?: string
  link?: string
}

export function isGuidedSnapshotResult(resultMode: unknown): boolean {
  return resultMode === 'guided_snapshot'
}

// 引导结果的证据入口只有系统快照。这里同时做模式隔离和 URL 白名单，
// 防止异常 DTO 把 share/citation 字段重新变成可点击链接。
export function visibleMetricShareURL(resultMode: unknown, value: unknown): string {
  return isGuidedSnapshotResult(resultMode) ? '' : safeHttpHref(value)
}

export function visibleMetricScreenshotPath(resultMode: unknown, value: unknown): string {
  if (isGuidedSnapshotResult(resultMode) || typeof value !== 'string') return ''
  return value.trim()
}

export function visibleMetricCitations(
  resultMode: unknown,
  citations: readonly MetricEvidenceCitation[] | null | undefined,
): Array<{ title: string; link: string }> {
  if (isGuidedSnapshotResult(resultMode)) return []
  return (citations || [])
    .map((citation) => ({
      title: typeof citation.title === 'string' ? citation.title : '',
      link: safeHttpHref(citation.link),
    }))
    .filter((citation) => !!citation.link)
}
