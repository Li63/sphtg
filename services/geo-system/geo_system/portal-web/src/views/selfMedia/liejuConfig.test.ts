import assert from 'node:assert/strict'
import {
  canLoadLiejuField,
  clearLiejuDownstream,
  createLiejuOptionState,
  liejuDirectDependents,
  liejuDownstreamFields,
  liejuEmptyStateText,
  liejuFieldNeedsValue,
  loadLiejuFieldsSequentially,
  missingLiejuDependencies,
  liejuOptionParams,
} from './liejuConfig'

const form: Record<string, string> = {
  city_code: '108',
  category_code: '103',
  zone_id: '925',
  street_id: '412',
  leibie: 'service.house',
}

assert.deepEqual(liejuDownstreamFields('category_code'), ['zone_id', 'street_id', 'leibie'])
assert.deepEqual(liejuDownstreamFields('zone_id'), ['street_id'])
assert.deepEqual(liejuDirectDependents('category_code'), ['leibie', 'zone_id'])
assert.equal(canLoadLiejuField(form, 'leibie'), true)
assert.deepEqual(liejuOptionParams(form, 'street_id'), {
  field: 'street_id',
  city_code: '108',
  category_code: '103',
  zone_id: '925',
})
assert.deepEqual(liejuOptionParams(form, 'leibie'), {
  field: 'leibie',
  city_code: '108',
  category_code: '103',
})

let inFlight = 0
let maxInFlight = 0
const loaded: string[] = []
await loadLiejuFieldsSequentially(
  liejuDirectDependents('category_code'),
  () => true,
  async (field) => {
    inFlight += 1
    maxInFlight = Math.max(maxInFlight, inFlight)
    await Promise.resolve()
    loaded.push(field)
    inFlight -= 1
  },
)
assert.equal(maxInFlight, 1)
assert.deepEqual(loaded, ['leibie', 'zone_id'])

clearLiejuDownstream(form, 'city_code')
assert.equal(form.city_code, '108')
assert.equal(form.category_code, '')
assert.equal(form.zone_id, '')
assert.equal(form.street_id, '')
assert.equal(form.leibie, '')
assert.equal(canLoadLiejuField(form, 'category_code'), true)
assert.equal(canLoadLiejuField(form, 'zone_id'), false)

form.category_code = '103'
form.zone_id = '925'
form.street_id = ''
form.leibie = 'service.house'
assert.equal(canLoadLiejuField(form, 'leibie'), true)
assert.deepEqual(missingLiejuDependencies(form, 'leibie'), [])
assert.equal(canLoadLiejuField(form, 'street_id'), true)

const leibieState = createLiejuOptionState()
assert.equal(liejuFieldNeedsValue('leibie', false, leibieState), false)
leibieState.loaded = true
leibieState.applicable = false
assert.equal(liejuFieldNeedsValue('leibie', false, leibieState), false)
assert.equal(liejuEmptyStateText('leibie', false), '当前栏目没有子类别，无需选择')
leibieState.applicable = true
leibieState.required = true
assert.equal(liejuFieldNeedsValue('leibie', false, leibieState), true)
leibieState.error = '加载失败'
assert.equal(liejuFieldNeedsValue('leibie', false, leibieState), false)

const zoneState = createLiejuOptionState()
zoneState.loaded = true
assert.equal(liejuFieldNeedsValue('zone_id', true, zoneState), true)
assert.equal(liejuEmptyStateText('zone_id'), '当前上级条件下暂无可选区域')

clearLiejuDownstream(form, 'zone_id')
assert.equal(form.street_id, '')
assert.equal(form.leibie, 'service.house')
