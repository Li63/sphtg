import assert from 'node:assert/strict'
import test from 'node:test'
import type { Platform } from '@/api/selfMedia'
const modulePath = './desktopAvailability.ts'
const { desktopAvailabilityLabel, desktopAvailabilityReason } = await import(modulePath)

const platform = (overrides: Partial<Platform>): Platform => ({
  code: 'toutiao', name: '今日头条', enabled: true, login_enabled: true,
  cover_required: false, require_inline_image: false, title_min: 0,
  title_max: 100, content_min: 0, note: '', ...overrides,
})

test('desktop availability distinguishes code capability from real-site acceptance', () => {
  assert.equal(desktopAvailabilityLabel(platform({ desktop_capability: true, desktop_acceptance_status: 'pending' })), '桌面待验收')
  assert.match(desktopAvailabilityReason(platform({ desktop_capability: true })), /不会自动改走线上/)
  assert.equal(desktopAvailabilityLabel(platform({ desktop_capability: false })), '桌面适配器未内置')
  assert.equal(desktopAvailabilityLabel(platform({ desktop_capability: true, desktop_unavailable_reason: '桌面平台验收状态暂时无法读取' })), '桌面验收状态不可读取')
  assert.equal(desktopAvailabilityLabel(platform({ desktop_capability: true, desktop_acceptance_status: 'accepted', desktop_publish_enabled: true })), '')
  assert.equal(desktopAvailabilityReason(platform({ desktop_publish_enabled: true })), '')
})
