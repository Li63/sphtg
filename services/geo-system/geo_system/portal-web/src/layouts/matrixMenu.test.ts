import assert from 'node:assert/strict'
import { test } from 'node:test'
// @ts-expect-error Node's built-in TypeScript runner requires the source extension.
import { buildMatrixMenuChildren } from './matrixMenu.ts'

test('hides /media-orders for regular enterprise users (org_user)', () => {
  const items = buildMatrixMenuChildren({
    canManage: false,
    canViewMediaSquare: false,
    selfmediaEnabled: 1,
    customSiteEnabled: 1,
    stationGroupEnabled: true,
  })

  assert.deepEqual(
    items.map((item: { key: string }) => item.key),
    ['/selfmedia-accounts'],
  )
})

test('returns empty list for regular enterprise users when selfmedia is disabled', () => {
  const items = buildMatrixMenuChildren({
    canManage: false,
    canViewMediaSquare: false,
    selfmediaEnabled: 0,
    customSiteEnabled: 1,
    stationGroupEnabled: true,
  })

  assert.deepEqual(items, [])
})

test('keeps /media-orders visible for enterprise admins (org_admin)', () => {
  const items = buildMatrixMenuChildren({
    canManage: true,
    canViewMediaSquare: true,
    selfmediaEnabled: 1,
    customSiteEnabled: 1,
    stationGroupEnabled: true,
  })

  assert.deepEqual(
    items.map((item: { key: string }) => item.key),
    [
      '/media-square',
      '/media-orders',
      '/selfmedia-accounts',
      '/custom-sites',
      '/station-group',
      '/automation-templates',
    ],
  )
})
