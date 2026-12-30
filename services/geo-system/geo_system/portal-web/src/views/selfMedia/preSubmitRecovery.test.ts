import assert from 'node:assert/strict'
import test from 'node:test'
import type { RecordDTO } from '@/api/selfMedia'
// @ts-expect-error Node's built-in TypeScript runner requires the source extension.
import { canPreSubmitReview, preSubmitRetryRequest, preSubmitReviewRequest } from './preSubmitRecovery.ts'

const eligible = {
  id: 6338, article_id: 5913, account_id: 291, platform_code: 'csdn', execution_channel: 'desktop',
  status: 'failed', error_code: 'desktop_pre_submit_validation_failed', manual_review_token: 'signed-token',
  final_submit_protected: false, historical_submit_protected: false,
} as RecordDTO

test('CSDN review opens only for exact failed desktop condition without submit evidence', () => {
  assert.equal(canPreSubmitReview(eligible), true)
  assert.equal(canPreSubmitReview({ ...eligible, status: 'unknown' }), false)
  assert.equal(canPreSubmitReview({ ...eligible, execution_channel: 'online' }), false)
  assert.equal(canPreSubmitReview({ ...eligible, platform_code: 'sohu' }), false)
  assert.equal(canPreSubmitReview({ ...eligible, final_submit_protected: true }), false)
  // A manual_submit_requested event protects ordinary retries, but the audited
  // pre-submit review is still allowed when no final-submit evidence exists.
  assert.equal(canPreSubmitReview({ ...eligible, historical_submit_protected: true }), true)
  assert.equal(canPreSubmitReview({ ...eligible, manual_review_token: '' }), false)
})

test('review requires digest, observation time and three exact-platform confirmations', () => {
  const time = '2020-11-03T13:49'
  const sha = 'A'.repeat(64)
  assert.equal(preSubmitReviewRequest(eligible, sha, time, true, true, false), null)
  assert.equal(preSubmitReviewRequest(eligible, 'not-a-digest', time, true, true, true), null)
  assert.equal(preSubmitReviewRequest(eligible, sha, 'not-a-time', true, true, true), null)
  const request = preSubmitReviewRequest(eligible, sha, time, true, true, true)
  assert.deepEqual(request, { expected_token: 'signed-token', evidence_sha256: 'a'.repeat(64),
    exact_account_article_verified: true, draft_only_verified: true, published_and_review_lists_checked: true,
    platform_observed_at: new Date(time).toISOString() })
})

test('requeue requires fresh platform checks, a ready server state and new exact-record authorization', () => {
  const ready = { review_id: 42, reviewed_at: '2020-11-03T12:00:00Z', dry_run_passed: true,
    retry_ready: true, record_token: 'new-token' }
  const args = [eligible, ready, 'b'.repeat(64), '2020-11-03T13:49', true, true, true, true, '6338'] as const
  assert.deepEqual(preSubmitRetryRequest(...args), {
    review_id: 42, expected_token: 'new-token', evidence_sha256: 'b'.repeat(64),
    platform_observed_at: new Date('2020-11-03T13:49').toISOString(),
    exact_account_article_verified: true, draft_only_verified: true,
    published_and_review_lists_checked: true, single_record_retry_authorized: true,
  })
  assert.equal(preSubmitRetryRequest(eligible, { ...ready, retry_ready: false }, 'b'.repeat(64), '2020-11-03T13:49', true, true, true, true, '6338'), null)
  assert.equal(preSubmitRetryRequest(eligible, { ...ready, dry_run_passed: false }, 'b'.repeat(64), '2020-11-03T13:49', true, true, true, true, '6338'), null)
  assert.equal(preSubmitRetryRequest(eligible, ready, 'b'.repeat(64), '2020-11-03T13:49', true, true, true, false, '6338'), null)
  assert.equal(preSubmitRetryRequest(eligible, ready, 'b'.repeat(64), '2020-11-03T13:49', true, true, true, true, '6339'), null)
})
