import assert from 'node:assert/strict'
import test from 'node:test'

// @ts-expect-error Node's built-in TypeScript runner requires the source extension.
import { safeReceiptURL, validateReceiptForm } from './desktopReceiptSupplement.ts'

const now = new Date('2026-11-03T09:00:00Z').valueOf()
const valid = {
  platform_post_id: '12345',
  published_url: 'https://caifuhao.eastmoney.com/news/20261103123456789',
  observed_local: '2026-11-03T09:00:00Z',
  exactVerified: true,
}

test('accepts a newly verified receipt while preserving explicit identity confirmation', () => {
  assert.deepEqual(validateReceiptForm(valid, now), { postID: '', url: '', observedAt: '', verified: '' })
  assert.equal(validateReceiptForm({ ...valid, exactVerified: false }, now).verified.length > 0, true)
})

test('rejects an old or implausibly future platform observation', () => {
  assert.ok(validateReceiptForm({ ...valid, observed_local: '2026-11-03T08:49:59Z' }, now).observedAt)
  assert.ok(validateReceiptForm({ ...valid, observed_local: '2026-11-03T09:01:01Z' }, now).observedAt)
})

test('rejects unsafe links and missing platform IDs', () => {
  assert.equal(safeReceiptURL('https://user:secret@example.com/post'), false)
  assert.equal(safeReceiptURL('https://example.com/post#fragment'), false)
  assert.equal(safeReceiptURL('http://example.com/post'), false)
  assert.ok(validateReceiptForm({ ...valid, platform_post_id: ' ', published_url: 'http://example.com' }, now).postID)
  assert.ok(validateReceiptForm({ ...valid, platform_post_id: ' ', published_url: 'http://example.com' }, now).url)
})
