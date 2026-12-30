export interface ReceiptFormValues {
  platform_post_id: string
  published_url: string
  observed_local: string
  exactVerified: boolean
}

export interface ReceiptFormErrors {
  postID: string
  url: string
  observedAt: string
  verified: string
}

export function safeReceiptURL(raw: string): boolean {
  try {
    const url = new URL(raw)
    return url.protocol === 'https:' && !!url.hostname && !url.username && !url.password && !url.hash
  } catch { return false }
}

export function validateReceiptForm(form: ReceiptFormValues, now = Date.now()): ReceiptFormErrors {
  const observed = new Date(form.observed_local)
  const observedAt = observed.valueOf()
  return {
    postID: form.platform_post_id.trim() ? '' : '请输入平台稿件 ID',
    url: safeReceiptURL(form.published_url.trim()) ? '' : '请输入不含账号或片段的 HTTPS 稿件链接',
    observedAt: form.observed_local && Number.isFinite(observedAt) && observedAt >= now - 10 * 60 * 1000 && observedAt <= now + 60 * 1000
      ? '' : '请填写近 10 分钟实际核验的时间',
    verified: form.exactVerified ? '' : '请先确认平台账号和文章完全一致',
  }
}
