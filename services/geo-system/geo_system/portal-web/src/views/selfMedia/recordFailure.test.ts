import assert from 'node:assert/strict'
import test from 'node:test'

// @ts-expect-error Node's built-in TypeScript runner requires the source extension.
import { finalSubmitProtected, isPreSubmitContentRejection } from './recordFailure.ts'
import type { RecordDTO } from '@/api/selfMedia'

const record = (overrides: Partial<RecordDTO> = {}): RecordDTO => ({
  error_code: 'content_rejected',
  error_message: '平台明确拒绝本次内容',
  platform_code: 'toutiao',
  execution_channel: 'online',
  final_submit_protected: false,
  ...overrides,
} as RecordDTO)

test('historical pre-submit content rejection is not shown as platform rejection', () => {
  assert.equal(isPreSubmitContentRejection(record()), true)
  assert.equal(finalSubmitProtected(record()), false)
})

test('a final-submit checkpoint or receipt preserves platform rejection label', () => {
  assert.equal(isPreSubmitContentRejection(record({ final_submit_started_at: '2026-10-23T01:00:00Z' })), false)
  assert.equal(isPreSubmitContentRejection(record({ platform_post_id: '123' })), false)
  assert.equal(isPreSubmitContentRejection(record({ historical_submit_protected: true })), true)
})

test('retry protection does not imply a final submission occurred', () => {
  assert.equal(isPreSubmitContentRejection(record({ final_submit_protected: true })), true)
  assert.equal(finalSubmitProtected(record({ final_submit_protected: true })), true)
})
