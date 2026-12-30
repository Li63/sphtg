import assert from 'node:assert/strict'
import test from 'node:test'

// @ts-expect-error Node's built-in TypeScript runner requires the source extension.
import { createLatestRequestGate } from './latestRequest.ts'

test('only the latest request may commit success state', () => {
  const gate = createLatestRequestGate()
  const state = { items: [] as string[] }
  const first = gate.begin()
  const second = gate.begin()

  if (gate.isCurrent(second)) state.items = ['new response']
  if (gate.isCurrent(first)) state.items = ['stale response']

  assert.deepEqual(state.items, ['new response'])
})

test('a stale request cannot commit error or finally state', () => {
  const gate = createLatestRequestGate()
  const state = { error: '', loading: true }
  const first = gate.begin()
  const second = gate.begin()

  if (gate.isCurrent(first)) state.error = 'old request failed'
  if (gate.isCurrent(first)) state.loading = false

  assert.equal(state.error, '')
  assert.equal(state.loading, true)

  if (gate.isCurrent(second)) state.loading = false
  assert.equal(state.loading, false)
})

test('a stale task request cannot overwrite current filters, page, rows, or loading', () => {
  const gate = createLatestRequestGate()
  const state = {
    archive: 'active',
    status: 'running',
    page: 3,
    items: [] as string[],
    error: '',
    loading: true,
  }
  const first = gate.begin()

  state.archive = 'archived'
  state.status = 'done'
  state.page = 1
  const second = gate.begin()

  if (gate.isCurrent(second)) state.items = ['current archived task']
  if (gate.isCurrent(first)) {
    state.archive = 'active'
    state.status = 'running'
    state.page = 2
    state.items = ['stale active task']
    state.error = 'stale failure'
  }
  if (gate.isCurrent(first)) state.loading = false

  assert.deepEqual(state, {
    archive: 'archived',
    status: 'done',
    page: 1,
    items: ['current archived task'],
    error: '',
    loading: true,
  })

  if (gate.isCurrent(second)) state.loading = false
  assert.equal(state.loading, false)
})
