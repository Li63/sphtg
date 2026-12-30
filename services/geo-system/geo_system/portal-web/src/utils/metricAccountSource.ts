export type MetricAccountSource = 'tenant' | 'platform'

export interface MetricAccountSourcePayload {
  account_source?: unknown
  metric_account_source?: unknown
  managed_by_platform?: unknown
  platform_managed?: unknown
}

export interface MetricPlatformAvailability {
  bound?: boolean
  health?: string
  available?: boolean
  has_available_account?: boolean
  available_account_count?: number
}

function isTruthy(value: unknown): boolean {
  return value === true || value === 1 || value === '1' || value === 'true'
}

/**
 * New servers return account_source/managed_by_platform. Older servers omit both,
 * so tenant-owned accounts remain the backwards-compatible default.
 */
export function metricAccountSource(payload: MetricAccountSourcePayload | null | undefined): MetricAccountSource {
  const source = payload?.account_source ?? payload?.metric_account_source
  if (source === 'platform' || isTruthy(payload?.managed_by_platform) || isTruthy(payload?.platform_managed)) {
    return 'platform'
  }
  return 'tenant'
}

/** Public-pool health may be aggregated under one of several rollout-era fields. */
export function managedPlatformAvailable(platform: MetricPlatformAvailability): boolean {
  if (typeof platform.available === 'boolean') return platform.available
  if (typeof platform.has_available_account === 'boolean') return platform.has_available_account
  if (typeof platform.available_account_count === 'number') return platform.available_account_count > 0
  if (platform.bound === false) return false
  if (platform.bound === true) return platform.health !== 'expired' && platform.health !== 'banned'
  return platform.health === 'healthy' || platform.health === 'unknown'
}

export function platformSelectable(
  platform: MetricPlatformAvailability,
  source: MetricAccountSource,
): boolean {
  // A platform-managed task is allowed to keep unavailable platforms selected.
  // At task start, the backend omits unavailable platforms without aborting others.
  if (source === 'platform') return true
  return !!platform.bound && (!platform.health || platform.health === 'healthy' || platform.health === 'unknown')
}
