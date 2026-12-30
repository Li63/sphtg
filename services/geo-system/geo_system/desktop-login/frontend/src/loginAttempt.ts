import type { AccountView } from './api'

export interface LoginSelection {
  kind: string
  platform_code: string
  mode: string
  target_account_id: number
  confirm_unverifiable_subject: boolean
}

// Keep the identity shown during an asynchronous login tied to the request
// that actually opened Chrome, even if the dialog is changed while it starts.
export function snapshotLoginAttempt(selection: LoginSelection, account?: AccountView) {
  const request = { ...selection }
  if (request.mode === 'relogin' && (
    !account || account.id !== request.target_account_id ||
    account.kind !== request.kind || account.platform_code !== request.platform_code ||
    !account.can_relogin
  )) {
    throw new Error('目标账号已变化，请刷新账号列表后重新选择原账号')
  }
  return {
    request,
    accountName: request.mode === 'relogin' ? account?.account_name : undefined,
    isPublicPool: request.mode === 'relogin' && !!account?.is_public_pool,
  }
}
