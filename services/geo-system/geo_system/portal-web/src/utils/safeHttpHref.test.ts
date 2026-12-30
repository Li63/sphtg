import assert from 'node:assert/strict'
import test from 'node:test'

// @ts-expect-error Node's built-in TypeScript runner requires the source extension.
import { safeHttpHref } from './safeHttpHref.ts'

test('keeps absolute HTTP(S) share links unchanged', () => {
  const httpsURL = 'https://chat.example.com/share/abc?from=report#answer'
  const httpURL = 'http://localhost:8200/share/abc'

  assert.equal(safeHttpHref(httpsURL), httpsURL)
  assert.equal(safeHttpHref(httpURL), httpURL)
})

test('rejects non-HTTP and non-absolute share links', () => {
  assert.equal(safeHttpHref('javascript:alert(1)'), '')
  assert.equal(safeHttpHref('data:text/html,<script>alert(1)</script>'), '')
  assert.equal(safeHttpHref('file:///tmp/report.html'), '')
  assert.equal(safeHttpHref('/relative/share/abc'), '')
  assert.equal(safeHttpHref('not a url'), '')
  assert.equal(safeHttpHref(''), '')
  assert.equal(safeHttpHref(null), '')
})
