import { afterEach, describe, expect, it, vi } from 'vitest'

import appSource from './App.vue?raw'
import { desktop } from './api'

afterEach(() => {
  vi.unstubAllGlobals()
})

describe('desktop account delete and confirmation dialogs', () => {
  it('forwards selfmedia account deletion to the native DeleteAccount binding', async () => {
    const deleteAccount = vi.fn().mockResolvedValue(undefined)
    vi.stubGlobal('window', {
      go: { main: { App: { DeleteAccount: deleteAccount } } },
    })

    await desktop.deleteAccount({ kind: 'selfmedia', account_id: 42 })

    expect(deleteAccount).toHaveBeenCalledTimes(1)
    expect(deleteAccount).toHaveBeenCalledWith({ kind: 'selfmedia', account_id: 42 })
  })

  it('does not rely on native browser confirm/alert/prompt in App.vue (unsupported in macOS WKWebView)', () => {
    expect(appSource).not.toMatch(/\bwindow\.(confirm|alert|prompt)\s*\(/)
    expect(appSource).toContain('@click="requestDelete(account)"')
    expect(appSource).toContain('v-if="pendingDelete"')
    expect(appSource).toContain('@click="confirmDelete"')
    expect(appSource).toContain('v-if="confirmPublicCandidate"')
  })
})
