import assert from 'node:assert/strict'
import test from 'node:test'

// @ts-expect-error Node's built-in TypeScript runner requires the source extension.
import { isGuidedSnapshotResult, visibleMetricCitations, visibleMetricScreenshotPath, visibleMetricShareURL } from './metricEvidence.ts'

test('guided search reports select only the answer snapshot action', () => {
  assert.equal(isGuidedSnapshotResult('guided_snapshot'), true)
  assert.equal(visibleMetricShareURL('guided_snapshot', 'https://platform.example/share'), '')
  assert.equal(visibleMetricScreenshotPath('guided_snapshot', 'task/query.png'), '')
  assert.deepEqual(visibleMetricCitations('guided_snapshot', [
    { title: 'source', link: 'https://source.example/article' },
  ]), [])
})

test('natural search reports prefer a safe platform dialogue action', () => {
  assert.equal(isGuidedSnapshotResult('natural'), false)
  assert.equal(
    visibleMetricShareURL('natural', 'https://platform.example/share'),
    'https://platform.example/share',
  )
  assert.equal(visibleMetricShareURL('natural', 'javascript:alert(1)'), '')
  assert.deepEqual(visibleMetricCitations('natural', [
    { title: 'safe', link: 'https://source.example/article' },
    { title: 'unsafe', link: 'javascript:alert(1)' },
    { title: 'relative', link: '/local/path' },
  ]), [{ title: 'safe', link: 'https://source.example/article' }])
})

test('natural search reports can fall back to the historical AI page screenshot', () => {
  assert.equal(visibleMetricShareURL('natural', ''), '')
  assert.equal(visibleMetricScreenshotPath('natural', 'task/query.png'), 'task/query.png')
  assert.equal(visibleMetricScreenshotPath('guided_snapshot', 'task/query.png'), '')
})
