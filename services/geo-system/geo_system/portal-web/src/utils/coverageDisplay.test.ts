import assert from 'node:assert/strict'
import { COVERAGE_DISPLAY_MULTIPLIER, scaleCoveredWords } from './coverageDisplay'

assert.equal(COVERAGE_DISPLAY_MULTIPLIER, 30)
assert.equal(scaleCoveredWords(0), 0)
assert.equal(scaleCoveredWords(7), 210)
assert.equal(scaleCoveredWords(-2), 0)
