import assert from 'node:assert/strict'
import test from 'node:test'

// @ts-expect-error Node's built-in TypeScript runner requires the source extension.
import { parseQueuedGenerateResponse } from './generateQueueResponse.ts'

test('202 generate response switches to a queued background task', async () => {
  const response = new Response(JSON.stringify({ code: 'queued', batch_task_id: 321 }), {
    status: 202,
    headers: { 'Content-Type': 'application/json' },
  })
  assert.deepEqual(await parseQueuedGenerateResponse(response), { queued: true, batch_task_id: 321 })
})

test('ordinary SSE response is not treated as queued', async () => {
  const response = new Response('', { status: 200 })
  assert.equal(await parseQueuedGenerateResponse(response), null)
})

test('malformed queued response fails closed', async () => {
  const response = new Response(JSON.stringify({ code: 'queued' }), {
    status: 202,
    headers: { 'Content-Type': 'application/json' },
  })
  await assert.rejects(() => parseQueuedGenerateResponse(response), /任务编号/)
})
