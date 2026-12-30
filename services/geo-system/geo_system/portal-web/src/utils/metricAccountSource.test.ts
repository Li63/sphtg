import assert from 'node:assert/strict'
import {
  managedPlatformAvailable,
  metricAccountSource,
  platformSelectable,
} from './metricAccountSource'

assert.equal(metricAccountSource(undefined), 'tenant')
assert.equal(metricAccountSource({}), 'tenant')
assert.equal(metricAccountSource({ account_source: 'platform' }), 'platform')
assert.equal(metricAccountSource({ managed_by_platform: true }), 'platform')
assert.equal(metricAccountSource({ metric_account_source: 'platform' }), 'platform')

assert.equal(managedPlatformAvailable({ available_account_count: 2 }), true)
assert.equal(managedPlatformAvailable({ bound: true, health: 'unknown' }), true)
assert.equal(managedPlatformAvailable({ bound: true, health: 'expired' }), false)
assert.equal(managedPlatformAvailable({ bound: false, health: 'healthy' }), false)

assert.equal(platformSelectable({ bound: false }, 'platform'), true)
assert.equal(platformSelectable({ bound: false }, 'tenant'), false)
assert.equal(platformSelectable({ bound: true, health: 'healthy' }, 'tenant'), true)
assert.equal(platformSelectable({ bound: true, health: 'unknown' }, 'tenant'), true)
assert.equal(platformSelectable({ bound: true, health: 'expired' }, 'tenant'), false)
