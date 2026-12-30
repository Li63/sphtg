import assert from 'node:assert/strict'
import { test } from 'node:test'
// @ts-expect-error Node's built-in TypeScript runner requires the source extension.
import { shanghaiDateRange } from './douyinLifeDate.ts'

test('near UTC day boundary, presets use Shanghai yesterday', () => {
  assert.deepEqual(shanghaiDateRange(7, new Date('2026-11-01T16:30:00Z')), {
    start: '2026-10-26', end: '2026-11-01',
  })
  assert.deepEqual(shanghaiDateRange(1, new Date('2026-11-01T15:30:00Z')), {
    start: '2026-10-31', end: '2026-10-31',
  })
})
