import DOMPurify from 'dompurify'

// 快照正文来自第三方 AI，使用独立的最小白名单，避免通用文章渲染规则放行媒体、样式或交互控件。
const SNAPSHOT_ALLOWED_TAGS = [
  'p', 'br', 'hr',
  'strong', 'b', 'em', 'i', 'del', 's',
  'h1', 'h2', 'h3', 'h4', 'h5', 'h6',
  'ul', 'ol', 'li',
  'table', 'thead', 'tbody', 'tfoot', 'tr', 'th', 'td',
  'blockquote', 'pre', 'code',
  'a', 'mark',
]

const SNAPSHOT_ALLOWED_ATTR = [
  'href', 'title', 'target', 'rel',
  'colspan', 'rowspan',
]

const SNAPSHOT_FORBID_TAGS = [
  'style', 'form', 'input', 'button', 'select', 'option', 'textarea',
  'svg', 'math', 'img', 'picture', 'source', 'video', 'audio', 'track',
  'iframe', 'frame', 'frameset', 'object', 'embed', 'canvas',
]

function safeHTTPURL(value: string): string {
  try {
    const url = new URL(value)
    return url.protocol === 'http:' || url.protocol === 'https:' ? url.toString() : ''
  } catch {
    return ''
  }
}

/**
 * Sanitize server-rendered snapshot display HTML with a strict,
 * non-resource-loading policy.
 * Invalid and relative links are unwrapped; valid HTTP(S) links always open in
 * a separate browsing context with opener/referrer protections.
 */
export function sanitizeSnapshotHtml(html: string): string {
  const clean = DOMPurify.sanitize(html, {
    ALLOWED_TAGS: SNAPSHOT_ALLOWED_TAGS,
    ALLOWED_ATTR: SNAPSHOT_ALLOWED_ATTR,
    FORBID_TAGS: SNAPSHOT_FORBID_TAGS,
    FORBID_ATTR: ['style'],
    ALLOW_ARIA_ATTR: false,
    ALLOW_DATA_ATTR: false,
    ALLOW_UNKNOWN_PROTOCOLS: false,
    ALLOWED_URI_REGEXP: /^https?:\/\//i,
  })

  if (typeof DOMParser === 'undefined') return clean

  const doc = new DOMParser().parseFromString(clean, 'text/html')
  for (const anchor of Array.from(doc.body.querySelectorAll('a'))) {
    const href = safeHTTPURL(anchor.getAttribute('href') || '')
    if (!href) {
      anchor.replaceWith(...Array.from(anchor.childNodes))
      continue
    }
    anchor.setAttribute('href', href)
    anchor.setAttribute('target', '_blank')
    anchor.setAttribute('rel', 'noopener noreferrer')
  }

  return doc.body.innerHTML
}
