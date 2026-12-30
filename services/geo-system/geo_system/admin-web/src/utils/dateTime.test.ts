import assert from 'node:assert/strict'
import test from 'node:test'

// @ts-expect-error Node's built-in TypeScript runner requires the source extension.
import { formatClockTime, formatDate, formatDateTime, formatDateTimeMinute } from './dateTime.ts'

test('formats absolute timestamps in Beijing time', () => {
  assert.equal(formatDateTime('2026-10-08T23:46:57+08:00'), '2026-10-08 23:46:57')
  assert.equal(formatDateTime('2026-10-08 23:46:57+08:00'), '2026-10-08 23:46:57')
  assert.equal(formatDateTime('2026-10-08T15:46:57Z'), '2026-10-08 23:46:57')
  assert.equal(formatDateTime('2026-10-08T16:30:00Z'), '2026-10-09 00:30:00')
})

test('treats timestamps without a zone as Beijing wall time', () => {
  assert.equal(formatDateTime('2026-10-08T23:46:57.987'), '2026-10-08 23:46:57')
  assert.equal(formatDateTime('2026-10-08 23:46:57'), '2026-10-08 23:46:57')
})

test('supports compact display variants and safe fallbacks', () => {
  assert.equal(formatDateTimeMinute('2026-10-08T15:46:57Z'), '2026-10-08 23:46')
  assert.equal(formatDate('2026-10-08T16:30:00Z'), '2026-10-09')
  assert.equal(formatClockTime('2026-10-08T15:46:57Z'), '23:46:57')
  assert.equal(formatDateTime(null), '—')
  assert.equal(formatDateTime('', '未设置'), '未设置')
  assert.equal(formatDateTime('not-a-time'), 'not-a-time')
  assert.equal(formatDateTime('2026-02-30 25:61:61'), '2026-02-30 25:61:61')
})
