import { describe, expect, it } from 'vitest'
import type { AccountView } from './api'
import { snapshotLoginAttempt } from './loginAttempt'

const account: AccountView = {
  id: 302, kind: 'selfmedia', platform_code: 'jianshu', account_name: 'S1234',
  status: 'expired', credential_version: 1, created_by: 1, created_at: '',
  can_open: false, can_check: true, can_relogin: true, can_rename: false,
  can_delete: false, is_public_pool: false, requires_subject_confirmation: true,
}

describe('original account login attempt', () => {
  it('keeps the request and shown account fixed while Chrome starts', () => {
    const selection = {
      kind: 'selfmedia', platform_code: 'jianshu', mode: 'relogin',
      target_account_id: 302, confirm_unverifiable_subject: true,
    }
    const attempt = snapshotLoginAttempt(selection, account)
    selection.target_account_id = 999
    selection.platform_code = 'sohu'
    expect(attempt.request.target_account_id).toBe(302)
    expect(attempt.request.platform_code).toBe('jianshu')
    expect(attempt.accountName).toBe('S1234')
  })

  it('refuses a stale or mismatched original account', () => {
    const selection = {
      kind: 'selfmedia', platform_code: 'jianshu', mode: 'relogin',
      target_account_id: 302, confirm_unverifiable_subject: true,
    }
    expect(() => snapshotLoginAttempt(selection, undefined)).toThrow('目标账号已变化')
    expect(() => snapshotLoginAttempt(selection, { ...account, platform_code: 'sohu' })).toThrow('目标账号已变化')
    expect(() => snapshotLoginAttempt(selection, { ...account, can_relogin: false })).toThrow('目标账号已变化')
  })
})
