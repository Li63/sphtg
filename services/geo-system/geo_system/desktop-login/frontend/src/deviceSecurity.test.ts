import { describe, expect, it } from 'vitest'

import { deviceSecurityNotice } from './deviceSecurity'

describe('device security startup notice', () => {
  it('shows the pending system authorization without exposing key material', () => {
    const notice = deviceSecurityNotice('waiting_for_keychain')
    expect(notice).toContain('钥匙串访问提示')
    expect(notice).toContain('登录和会话恢复不可用')
    expect(notice).not.toContain('token')
  })

  it('shows a safe failure and clears the notice when ready', () => {
    expect(deviceSecurityNotice('unavailable')).toContain('重新打开客户端')
    expect(deviceSecurityNotice('ready')).toBe('')
  })
})
