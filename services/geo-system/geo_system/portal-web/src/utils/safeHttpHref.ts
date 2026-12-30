/**
 * Return an absolute HTTP(S) href unchanged, or an empty string when the
 * supplied value could execute another protocol or is not an absolute URL.
 */
export function safeHttpHref(value: unknown): string {
  if (typeof value !== 'string' || !value.trim()) return ''

  try {
    const url = new URL(value)
    return url.protocol === 'http:' || url.protocol === 'https:' ? value : ''
  } catch {
    return ''
  }
}
