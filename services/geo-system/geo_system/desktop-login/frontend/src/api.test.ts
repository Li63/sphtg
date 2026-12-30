import { afterEach, describe, expect, it, vi } from 'vitest'

import { desktop } from './api'

afterEach(() => {
  vi.unstubAllGlobals()
})

describe('desktop publish batch bindings', () => {
  it('uses distinct native methods for starting and stopping a batch', async () => {
    const start = vi.fn().mockResolvedValue(undefined)
    const stop = vi.fn().mockResolvedValue(undefined)
    vi.stubGlobal('window', {
      go: { main: { App: { StartPublishBatch: start, StopPublishBatch: stop } } },
    })

    await desktop.startPublishBatch()
    await desktop.stopPublishBatch()

    expect(start).toHaveBeenCalledTimes(1)
    expect(stop).toHaveBeenCalledTimes(1)
  })
})
