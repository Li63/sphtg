import type { ExecutionChannel } from '@/api/selfMedia'

export const DEFAULT_ONLINE_PUBLISH_DISABLED_REASON =
  '当前账号仅支持线下桌面客户端发布，不支持线上发布'

export const ONLINE_BROWSER_ACTION_DISABLED_TOOLTIP =
  '当前不支持线上模式，请使用桌面客户端登录/发布'

export interface OnlinePublishPolicyInput {
  online_publish_enabled?: boolean
  online_publish_disabled_reason?: string
}

export interface OnlinePublishPolicy {
  onlinePublishEnabled: boolean
  onlinePublishDisabledReason: string
}

/**
 * 解析后端返回的线上发布策略；未返回或 undefined 时默认按 true 处理，保证向后兼容。
 */
export function resolveOnlinePublishPolicy(input?: OnlinePublishPolicyInput | null): OnlinePublishPolicy {
  const enabled = input?.online_publish_enabled !== false
  const reason = (input?.online_publish_disabled_reason || '').trim() || DEFAULT_ONLINE_PUBLISH_DISABLED_REASON
  return {
    onlinePublishEnabled: enabled,
    onlinePublishDisabledReason: enabled ? '' : reason,
  }
}

/**
 * 根据线上发布开关返回默认执行渠道；禁用线上时强制回落为 desktop。
 */
export function defaultExecutionChannel(
  onlinePublishEnabled: boolean,
  preferred: ExecutionChannel = 'desktop',
): ExecutionChannel {
  if (!onlinePublishEnabled) return 'desktop'
  return preferred
}
