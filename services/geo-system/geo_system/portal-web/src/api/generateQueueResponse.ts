export interface GenerateStreamResult {
  queued: boolean
  batch_task_id?: number
}

/** Parse the non-SSE response used when the tenant already has model work. */
export async function parseQueuedGenerateResponse(response: Response): Promise<GenerateStreamResult | null> {
  if (response.status !== 202) return null
  const body = await response.json() as { code?: string; batch_task_id?: number }
  if (body.code !== 'queued' || !body.batch_task_id) {
    throw new Error('排队响应缺少任务编号')
  }
  return { queued: true, batch_task_id: body.batch_task_id }
}
