import { describe, expect, it } from 'vitest'

import { restoreFailure, restoreNotice } from './restoreFeedback'

describe('device session restore feedback', () => {
  it('identifies native and account-loading stages without showing private values', () => {
    expect(restoreNotice('reading_session', 0)).toContain('读取本机会话')
    expect(restoreNotice('refreshing_session', 0)).toContain('企业端恢复认证')
    expect(restoreNotice('saving_session', 0)).toContain('安全保存')
    expect(restoreNotice('loading_accounts', 0)).toContain('正在加载账号')
    expect(restoreNotice('reading_session', 10)).toContain('无法强制取消')
    expect(restoreNotice('refreshing_session', 35)).toContain('超过预期时间')
  })

  it('uses fixed failure text for each stage', () => {
    expect(restoreFailure('reading_session')).toContain('钥匙串授权')
    expect(restoreFailure('refreshing_session')).toContain('认证恢复失败或超时')
    expect(restoreFailure('saving_session')).toContain('安全保存失败')
    expect(restoreFailure('loading_accounts')).toContain('刷新列表')
  })
})
