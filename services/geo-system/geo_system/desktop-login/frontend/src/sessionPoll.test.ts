import { describe, expect, it } from 'vitest'
import { createSessionPoller } from './sessionPoll'

function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (error: Error) => void
  const promise = new Promise<T>((done, fail) => { resolve = done; reject = fail })
  return { promise, resolve, reject }
}

describe('login session polling', () => {
  it('does not show an old login warning or stop polling a new session', async () => {
    let active = 'old'
    const old = deferred<string>()
    const next = deferred<string>()
    const reads: string[] = []
    const displayed: string[] = []
    const failures: unknown[] = []
    let settled = 0
    const poller = createSessionPoller(
      () => active,
      (id) => { reads.push(id); return id === 'old' ? old.promise : next.promise },
      (value) => { displayed.push(value) },
      (error) => { failures.push(error) },
      () => { settled++ },
    )

    const oldPoll = poller.poll()
    active = 'sohu'
    poller.invalidate()
    const newPoll = poller.poll()
    old.resolve('尚未识别到已登录的平台后台')
    await oldPoll
    expect(reads).toEqual(['old', 'sohu'])
    expect(displayed).toEqual([])
    expect(settled).toBe(0)

    next.resolve('搜狐创作中心已识别')
    await newPoll
    expect(displayed).toEqual(['搜狐创作中心已识别'])
    expect(failures).toEqual([])
    expect(settled).toBe(1)
  })

  it('ignores an old session error and deduplicates only the current session', async () => {
    let active = 'old'
    const old = deferred<string>()
    const next = deferred<string>()
    const reads: string[] = []
    const failures: unknown[] = []
    const poller = createSessionPoller(
      () => active,
      (id) => { reads.push(id); return id === 'old' ? old.promise : next.promise },
      () => {},
      (error) => { failures.push(error) },
      () => {},
    )
    const oldPoll = poller.poll()
    expect(poller.poll()).toBe(oldPoll)
    active = 'sohu'
    poller.invalidate()
    const newPoll = poller.poll()
    expect(poller.poll()).toBe(newPoll)
    old.reject(new Error('old session closed'))
    await oldPoll
    expect(failures).toEqual([])
    next.resolve('ready')
    await newPoll
    expect(reads).toEqual(['old', 'sohu'])
  })

  it('rejects an earlier generation when the same session ID is shown again', async () => {
    let active = 'A'
    const stale = deferred<string>()
    const current = deferred<string>()
    let reads = 0
    const shown: string[] = []
    const poller = createSessionPoller(
      () => active,
      () => ++reads === 1 ? stale.promise : current.promise,
      (value) => { shown.push(value) },
      () => {},
      () => {},
    )
    const first = poller.poll()
    active = 'B'
    poller.invalidate()
    active = 'A'
    poller.invalidate()
    const reopened = poller.poll()
    stale.resolve('old A warning')
    await first
    expect(shown).toEqual([])
    current.resolve('current A status')
    await reopened
    expect(shown).toEqual(['current A status'])
  })

  it('clears an in-flight entry after a synchronous read failure', async () => {
    let reads = 0
    const errors: unknown[] = []
    const poller = createSessionPoller(
      () => 'sohu',
      () => { reads++; throw new Error('bridge unavailable') },
      () => {},
      (error) => { errors.push(error) },
      () => {},
    )
    await poller.poll()
    await poller.poll()
    expect(reads).toBe(2)
    expect(errors).toHaveLength(2)
  })
})
