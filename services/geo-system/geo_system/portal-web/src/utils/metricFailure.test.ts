import assert from 'node:assert/strict'
import test from 'node:test'

// @ts-expect-error Node's built-in TypeScript runner requires the source extension.
import { metricFailureKind } from './metricFailure.ts'

test('unconfirmed sends are not reported as selector failures', () => {
  const failure = metricFailureKind(
    'prober: unknown: pybrowser: unknown: 发送失败: send_outcome=unconfirmed',
  )

  assert.equal(failure.title, '发送结果无法确认')
  assert.equal(failure.level, 'warning')
  assert.equal(failure.rescannable, false)
  assert.match(failure.hint, /没有自动重发/)
  assert.match(failure.hint, /不代表 selector 一定失效/)
})

test('explicit input and selector failures retain the platform-change advice', () => {
  for (const error of ['input_not_found', '输入框未在页面出现', 'selector not found']) {
    const failure = metricFailureKind(error)
    assert.equal(failure.title, '平台页面结构变化')
    assert.equal(failure.rescannable, false)
  }
})

test('generic send failures do not claim a selector regression', () => {
  const failure = metricFailureKind('发送失败: platform rejected request')

  assert.equal(failure.title, '平台发送失败')
  assert.doesNotMatch(failure.hint, /selector 可能失效/)
})

test('structured credential diagnosis does not infer cookie expiry from text', () => {
  const managed = metricFailureKind('prober: login_required', 'login_required', 'platform')
  assert.equal(managed.title, '平台要求重新登录')
  assert.equal(managed.rescannable, false)
  assert.doesNotMatch(managed.hint, /Cookies 已过期/)

  const enterprise = metricFailureKind('prober: login_required', 'login_required', 'enterprise')
  assert.equal(enterprise.rescannable, true)

  const legacy = metricFailureKind('prober: login_required')
  assert.equal(legacy.title, '登录状态待确认')
  assert.equal(legacy.rescannable, false)
})

test('account switch outcome explains why no other account was used', () => {
  const noReplacement = metricFailureKind('prober: login_required', 'no_eligible_replacement', 'platform')
  assert.equal(noReplacement.title, '无可用的同平台替代账号')
  assert.match(noReplacement.hint, /不能证明该平台所有账号都已失效/)
  assert.equal(noReplacement.rescannable, false)

  assert.equal(metricFailureKind('', 'account_switch_disabled').title, '自动换号已关闭')
  assert.equal(metricFailureKind('', 'replacement_limit_reached').title, '已达到换号上限')
  assert.equal(metricFailureKind('', 'replacement_lookup_failed').title, '暂无法核对替代账号')
})
