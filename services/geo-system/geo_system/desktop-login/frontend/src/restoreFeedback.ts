import type { RestoreProgressView } from './api'

export type RestorePhase = RestoreProgressView['stage'] | 'loading_accounts'

export function restoreNotice(phase: RestorePhase, elapsedSeconds: number): string {
  switch (phase) {
    case 'reading_session':
      return elapsedSeconds >= 10
        ? '恢复阶段：读取本机会话仍在等待钥匙串。若系统显示授权提示，请检查；此系统调用无法强制取消。'
        : '恢复阶段：正在读取本机会话…'
    case 'refreshing_session':
      return elapsedSeconds >= 35
        ? '恢复阶段：企业认证已等待超过预期时间，仍在等待本机请求返回。请勿重复点击恢复。'
        : '恢复阶段：正在向企业端恢复认证…'
    case 'saving_session':
      return elapsedSeconds >= 10
        ? '恢复阶段：安全保存会话仍在等待钥匙串。若系统显示授权提示，请检查；此系统调用无法强制取消。'
        : '恢复阶段：正在安全保存本机会话…'
    case 'loading_accounts':
      return elapsedSeconds >= 35
        ? '设备认证已恢复；账号加载已等待超过预期时间，仍在等待企业端返回。'
        : '设备认证已恢复，正在加载账号…'
    case 'complete':
      return '恢复阶段：设备认证已完成，正在进入账号管理…'
    default:
      return ''
  }
}

export function restoreFailure(phase: RestorePhase): string {
  switch (phase) {
    case 'reading_session':
      return '本机会话读取失败或不可用。请检查钥匙串授权，或使用邮箱密码登录。'
    case 'refreshing_session':
      return '企业端认证恢复失败或超时。请检查连接后重试，或使用邮箱密码登录。'
    case 'saving_session':
      return '设备认证已返回，但本机会话安全保存失败。请检查钥匙串授权后重试。'
    case 'loading_accounts':
      return '设备认证已恢复，但账号加载失败。请点击“刷新列表”重试。'
    default:
      return '设备会话恢复失败。请使用邮箱密码登录。'
  }
}
