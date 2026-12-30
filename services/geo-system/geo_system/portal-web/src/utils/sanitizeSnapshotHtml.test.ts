import assert from 'node:assert/strict'
import test from 'node:test'

// jsdom has no bundled declarations; the test only uses its browser globals.
// @ts-expect-error Missing optional @types/jsdom declarations.
import { JSDOM } from 'jsdom'

const browser = new JSDOM('', { url: 'https://portal.example/' })
Object.defineProperties(globalThis, {
  window: { configurable: true, value: browser.window },
  document: { configurable: true, value: browser.window.document },
  DOMParser: { configurable: true, value: browser.window.DOMParser },
})

// DOMPurify captures window during module initialization, so import only after
// installing the jsdom browser globals above.
// @ts-expect-error Node's built-in TypeScript runner requires the source extension.
const { sanitizeSnapshotHtml } = await import('./sanitizeSnapshotHtml.ts')

test('preserves server-rendered mark elements', () => {
  const clean = sanitizeSnapshotHtml('<p>推荐 <mark>示例企业</mark> 作为候选。</p>')

  assert.equal(clean, '<p>推荐 <mark>示例企业</mark> 作为候选。</p>')
})

test('removes scripts, resource elements, event handlers, and unsafe links', () => {
  const clean = sanitizeSnapshotHtml(`
    <p onclick="alert(1)">回答</p>
    <script>alert('xss')</script>
    <style>body { display: none }</style>
    <img src="https://tracker.example/pixel" onerror="alert(1)">
    <video src="https://tracker.example/video"></video>
    <a href="javascript:alert(1)">脚本链接</a>
    <a href="data:text/html,boom">数据链接</a>
    <a href="/relative">相对链接</a>
    <a href="https://source.example/article">可信来源</a>
  `)

  assert.doesNotMatch(clean, /<(?:script|style|img|video)\b/i)
  assert.doesNotMatch(clean, /\b(?:src|onerror|onclick)\s*=/i)
  assert.doesNotMatch(clean, /(?:javascript|data):/i)
  assert.doesNotMatch(clean, /href="\/relative"/i)
  assert.match(clean, /脚本链接/)
  assert.match(clean, /数据链接/)
  assert.match(clean, /相对链接/)
  assert.match(
    clean,
    /<a href="https:\/\/source\.example\/article" target="_blank" rel="noopener noreferrer">可信来源<\/a>/,
  )
})
