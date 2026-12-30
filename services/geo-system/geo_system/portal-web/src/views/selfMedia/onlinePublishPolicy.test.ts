import assert from 'node:assert/strict'
import test from 'node:test'

const modulePath = './onlinePublishPolicy.ts'
const {
  DEFAULT_ONLINE_PUBLISH_DISABLED_REASON,
  defaultExecutionChannel,
  resolveOnlinePublishPolicy,
} = await import(modulePath)

test('resolveOnlinePublishPolicy defaults to enabled when field is omitted or true', () => {
  assert.deepEqual(resolveOnlinePublishPolicy(undefined), {
    onlinePublishEnabled: true,
    onlinePublishDisabledReason: '',
  })
  assert.deepEqual(resolveOnlinePublishPolicy({}), {
    onlinePublishEnabled: true,
    onlinePublishDisabledReason: '',
  })
  assert.deepEqual(resolveOnlinePublishPolicy({ online_publish_enabled: true, online_publish_disabled_reason: 'ignored' }), {
    onlinePublishEnabled: true,
    onlinePublishDisabledReason: '',
  })
})

test('resolveOnlinePublishPolicy returns disabled state with custom or default reason', () => {
  assert.deepEqual(resolveOnlinePublishPolicy({ online_publish_enabled: false }), {
    onlinePublishEnabled: false,
    onlinePublishDisabledReason: DEFAULT_ONLINE_PUBLISH_DISABLED_REASON,
  })
  assert.deepEqual(
    resolveOnlinePublishPolicy({
      online_publish_enabled: false,
      online_publish_disabled_reason: '企业已切换至桌面客户端发布模式',
    }),
    {
      onlinePublishEnabled: false,
      onlinePublishDisabledReason: '企业已切换至桌面客户端发布模式',
    },
  )
})

test('defaultExecutionChannel locks to desktop when online publish is disabled', () => {
  assert.equal(defaultExecutionChannel(false, 'online'), 'desktop')
  assert.equal(defaultExecutionChannel(false, 'desktop'), 'desktop')
  assert.equal(defaultExecutionChannel(true, 'online'), 'online')
  assert.equal(defaultExecutionChannel(true, 'desktop'), 'desktop')
})
