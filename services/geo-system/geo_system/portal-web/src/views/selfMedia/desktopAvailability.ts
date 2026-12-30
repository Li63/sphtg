import type { Platform } from '@/api/selfMedia'

export function desktopAvailabilityLabel(platform?: Platform): string {
  if (platform?.desktop_publish_enabled) return ''
  if (platform?.desktop_unavailable_reason?.includes('暂时无法读取')) return '桌面验收状态不可读取'
  if (platform?.desktop_capability) return '桌面待验收'
  return '桌面适配器未内置'
}

export function desktopAvailabilityReason(platform?: Platform): string {
  if (platform?.desktop_publish_enabled) return ''
  if (platform?.desktop_unavailable_reason?.includes('暂时无法读取')) return '桌面验收状态暂时无法读取；本次不会自动改走线上'
  if (platform?.desktop_capability) return '该平台桌面发布待真实后台验收；本次不会自动改走线上'
  return '该平台客户端尚未内置桌面适配器；本次不会自动改走线上'
}
