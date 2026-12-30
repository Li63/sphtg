import type { DeviceSecurityView } from './api'

export function deviceSecurityNotice(status: DeviceSecurityView['status']): string {
  switch (status) {
    case 'waiting_for_keychain':
      return '正在等待设备密钥授权。若 macOS 显示钥匙串访问提示，请允许本客户端访问；授权完成前登录和会话恢复不可用。'
    case 'unavailable':
      return '设备密钥不可用。请检查系统安全存储授权后重新打开客户端。'
    case 'ready':
      return ''
  }
}
