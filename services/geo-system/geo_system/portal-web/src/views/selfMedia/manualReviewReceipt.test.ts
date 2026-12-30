import assert from 'node:assert/strict'
import test from 'node:test'

// @ts-expect-error Node's built-in TypeScript runner requires the source extension.
import { manualActionBlockMessage, manualRetryRequest, manualReviewRequest, requiresDesktopReceipt } from './manualReviewReceipt.ts'

const observedAt = '2026-11-09T07:58:00.000Z'

test('desktop success records verified receipt status without URL, post ID or publish time', () => {
  for (const platform of ['sohu', 'jianshu', 'baijiahao', 'csdn', 'toutiao']) {
    for (const status of ['pending_review', 'published', 'review_rejected'] as const) {
      const record = { execution_channel: 'desktop', status: 'unknown', platform_code: platform, manual_review_token: 'version-4' } as const
      assert.deepEqual(manualReviewRequest(record, 'success', true, status, observedAt), {
        outcome: 'success', expected_token: 'version-4', platform_review_status: status,
        platform_observed_at: observedAt, exact_account_article_verified: true,
      })
    }
  }
})

test('desktop success still requires exact verification, a receipt status and observation time', () => {
  const record = { execution_channel: 'desktop', status: 'failed', platform_code: 'sohu', manual_review_token: 'version-1' } as const
  assert.equal(requiresDesktopReceipt(record), true)
  assert.equal(manualReviewRequest(record, 'success', false, 'published', observedAt), null)
  assert.equal(manualReviewRequest(record, 'success', true, '', observedAt), null)
  assert.equal(manualReviewRequest(record, 'success', true, 'published', ''), null)
  assert.equal(manualReviewRequest(record, 'success', true, 'published', 'invalid'), null)
})

test('failure review requires an explicit risk confirmation and the current token', () => {
  const record = { execution_channel: 'desktop', status: 'unknown', platform_code: 'sohu', manual_review_token: 'version-1' } as const
  assert.equal(manualReviewRequest(record, 'failed', false), null)
  assert.deepEqual(manualReviewRequest(record, 'failed', false, '', '', true), {
    outcome: 'failed', expected_token: 'version-1', duplicate_publish_risk_confirmed: true,
  })
  assert.equal(manualReviewRequest({ ...record, manual_review_token: '' }, 'failed', false, '', '', true), null)
  assert.equal(requiresDesktopReceipt({ execution_channel: 'online', status: 'unknown' }), false)
  assert.deepEqual(manualReviewRequest({ ...record, execution_channel: 'online' }, 'success', false), {
    outcome: 'success', expected_token: 'version-1',
  })
})

test('pre-submit failure after a manual retry cannot be marked as success', () => {
  const record = {
    execution_channel: 'online', status: 'failed', platform_code: 'toutiao', manual_review_token: 'version-3',
    manual_review_actions: { can_review: true, can_retry: false, review_kind: 'pre_submit_after_manual_retry' },
  } as const
  assert.equal(manualReviewRequest(record, 'success', true), null)
  assert.equal(manualReviewRequest(record, 'failed', false), null)
  assert.deepEqual(manualReviewRequest(record, 'failed', false, '', '', true), {
    outcome: 'failed', expected_token: 'version-3', duplicate_publish_risk_confirmed: true,
  })
})

test('single-record retry binds the server permission, latest token, review ID and second risk confirmation', () => {
  const record = { manual_review_token: 'version-2', manual_review_actions: { can_review: false, can_retry: true } }
  assert.equal(manualRetryRequest(record, 17, false), null)
  assert.equal(manualRetryRequest({ ...record, manual_review_token: '' }, 17, true), null)
  assert.equal(manualRetryRequest({ ...record, manual_review_actions: { can_review: false, can_retry: false } }, 17, true), null)
  assert.equal(manualRetryRequest(record, 0, true), null)
  assert.deepEqual(manualRetryRequest(record, 17, true), {
    review_id: 17, expected_token: 'version-2', duplicate_publish_risk_confirmed: true,
  })
  assert.match(manualActionBlockMessage('review_evidence_missing'), /审计/)
  assert.match(manualActionBlockMessage('retry_already_used'), /下一轮/)
})
