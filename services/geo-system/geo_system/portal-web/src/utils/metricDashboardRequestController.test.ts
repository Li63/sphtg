import assert from 'node:assert/strict'
import test from 'node:test'

// @ts-expect-error Node's built-in TypeScript runner requires the source extension.
import { createMetricDashboardRequestController, hasInProgressMetricTasks } from './metricDashboardRequestController.ts'

interface PageData {
  items: string[]
}

interface DashboardState {
  summary: string
  reportItems: string[]
  taskItems: string[]
  reportError: string
  taskError: string
  reportLoading: boolean
  taskLoading: boolean
  reportPage: number
  taskPage: number
}

function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (error: unknown) => void
  const promise = new Promise<T>((resolvePromise, rejectPromise) => {
    resolve = resolvePromise
    reject = rejectPromise
  })
  return { promise, resolve, reject }
}

function setup(overrides: Partial<{
  requestReport: () => Promise<PageData>
  requestTasks: () => Promise<PageData>
  applyReport: (data: PageData, state: DashboardState) => boolean | void
  applyTasks: (data: PageData, state: DashboardState) => boolean | void
}> = {}) {
  const state: DashboardState = {
    summary: 'summary-ready',
    reportItems: [] as string[],
    taskItems: ['existing-task'],
    reportError: '',
    taskError: '',
    reportLoading: false,
    taskLoading: false,
    reportPage: 4,
    taskPage: 5,
  }
  const calls = { report: 0, tasks: 0 }
  const controller = createMetricDashboardRequestController<PageData, PageData>({
    requestReport: async () => {
      calls.report += 1
      return overrides.requestReport?.() ?? { items: [`report-${calls.report}`] }
    },
    applyReport: (data) => {
      state.reportItems = data.items
      return overrides.applyReport?.(data, state)
    },
    failReport: () => {
      state.reportError = 'report failed'
      state.reportItems = []
    },
    setReportLoading: (loading) => { state.reportLoading = loading },
    setReportPage: (page) => { state.reportPage = page },
    requestTasks: async () => {
      calls.tasks += 1
      return overrides.requestTasks?.() ?? { items: [`task-${calls.tasks}`] }
    },
    applyTasks: (data) => {
      state.taskItems = data.items
      return overrides.applyTasks?.(data, state)
    },
    failTasks: () => { state.taskError = 'tasks failed' },
    setTasksLoading: (loading) => { state.taskLoading = loading },
    setTaskPage: (page) => { state.taskPage = page },
  })
  return { state, calls, controller }
}

test('Search Report filter and pagination only request the report lane', async () => {
  const { state, calls, controller } = setup()

  await controller.changeReportFilter()
  assert.equal(state.reportPage, 1)
  assert.deepEqual(calls, { report: 1, tasks: 0 })

  await controller.changeReportPage(3)
  assert.equal(state.reportPage, 3)
  assert.deepEqual(calls, { report: 2, tasks: 0 })
})

test('Recent Tasks archive/status filters and pagination only request the task lane', async () => {
  const { state, calls, controller } = setup()

  await controller.changeTaskFilter()
  assert.equal(state.taskPage, 1)
  assert.deepEqual(calls, { report: 0, tasks: 1 })

  await controller.changeTaskPage(2)
  assert.equal(state.taskPage, 2)
  assert.deepEqual(calls, { report: 0, tasks: 2 })
})

test('Search Report failure and late response cannot change summary or Recent Tasks', async () => {
  const first = deferred<PageData>()
  const second = deferred<PageData>()
  let requestNumber = 0
  const { state, calls, controller } = setup({
    requestReport: () => {
      requestNumber += 1
      return requestNumber === 1 ? first.promise : second.promise
    },
  })

  const staleRequest = controller.loadReport()
  const currentRequest = controller.changeReportPage(2)
  second.resolve({ items: ['current-report'] })
  await currentRequest
  first.resolve({ items: ['stale-report'] })
  await staleRequest

  assert.deepEqual(state.reportItems, ['current-report'])
  assert.equal(state.summary, 'summary-ready')
  assert.deepEqual(state.taskItems, ['existing-task'])
  assert.deepEqual(calls, { report: 2, tasks: 0 })

  const failed = setup({ requestReport: async () => { throw new Error('HTTP 500') } })
  await failed.controller.loadReport()
  assert.equal(failed.state.reportError, 'report failed')
  assert.equal(failed.state.summary, 'summary-ready')
  assert.deepEqual(failed.state.taskItems, ['existing-task'])
  assert.deepEqual(failed.calls, { report: 1, tasks: 0 })
})

test('Search Report empty last page retries its lane and settles a nested failure', async () => {
  let requestNumber = 0
  const { state, calls, controller } = setup({
    requestReport: async () => {
      requestNumber += 1
      if (requestNumber === 1) return { items: [] }
      throw new Error('nested report HTTP 500')
    },
    applyReport: (data, currentState) => {
      if (data.items.length === 0 && currentState.reportPage > 1) {
        currentState.reportPage -= 1
        return true
      }
      return false
    },
  })

  await controller.loadReport()

  assert.equal(state.reportPage, 3)
  assert.equal(state.reportError, 'report failed')
  assert.equal(state.reportLoading, false)
  assert.deepEqual(state.taskItems, ['existing-task'])
  assert.equal(state.taskLoading, false)
  assert.deepEqual(calls, { report: 2, tasks: 0 })
})

test('Recent Tasks empty last page retries its lane and settles a nested failure', async () => {
  let requestNumber = 0
  const { state, calls, controller } = setup({
    requestTasks: async () => {
      requestNumber += 1
      if (requestNumber === 1) return { items: [] }
      throw new Error('nested tasks HTTP 500')
    },
    applyTasks: (data, currentState) => {
      if (data.items.length === 0 && currentState.taskPage > 1) {
        currentState.taskPage -= 1
        return true
      }
      return false
    },
  })

  await controller.loadTasks()

  assert.equal(state.taskPage, 4)
  assert.equal(state.taskError, 'tasks failed')
  assert.equal(state.taskLoading, false)
  assert.deepEqual(state.reportItems, [])
  assert.equal(state.reportLoading, false)
  assert.deepEqual(calls, { report: 0, tasks: 2 })
})

test('Search Report and Recent Tasks use independent latest-request gates', async () => {
  const reportFirst = deferred<PageData>()
  const reportSecond = deferred<PageData>()
  const taskFirst = deferred<PageData>()
  const taskSecond = deferred<PageData>()
  let reportRequestNumber = 0
  let taskRequestNumber = 0
  const { state, controller } = setup({
    requestReport: () => {
      reportRequestNumber += 1
      return reportRequestNumber === 1 ? reportFirst.promise : reportSecond.promise
    },
    requestTasks: () => {
      taskRequestNumber += 1
      return taskRequestNumber === 1 ? taskFirst.promise : taskSecond.promise
    },
  })

  const oldReport = controller.loadReport()
  const oldTask = controller.loadTasks()
  const newReport = controller.changeReportPage(2)
  const newTask = controller.changeTaskPage(3)

  reportSecond.resolve({ items: ['new-report'] })
  await newReport
  taskSecond.resolve({ items: ['new-task'] })
  await newTask
  reportFirst.resolve({ items: ['old-report'] })
  taskFirst.resolve({ items: ['old-task'] })
  await oldReport
  await oldTask

  assert.deepEqual(state.reportItems, ['new-report'])
  assert.deepEqual(state.taskItems, ['new-task'])
  assert.equal(state.reportLoading, false)
  assert.equal(state.taskLoading, false)
})

test('silent loadTasks refreshes tasks without toggling taskLoading', async () => {
  const loadingHistory: boolean[] = []
  const req = deferred<PageData>()
  const stateTasks: string[] = []
  const controller = createMetricDashboardRequestController<PageData, PageData>({
    requestReport: async () => ({ items: [] }),
    applyReport: () => {},
    failReport: () => {},
    setReportLoading: () => {},
    setReportPage: () => {},
    requestTasks: () => req.promise,
    applyTasks: (data) => { stateTasks.splice(0, stateTasks.length, ...data.items) },
    failTasks: () => {},
    setTasksLoading: (loading) => { loadingHistory.push(loading) },
    setTaskPage: () => {},
  })

  const pending = controller.loadTasks({ silent: true })
  assert.deepEqual(loadingHistory, [])
  req.resolve({ items: ['fresh-task'] })
  await pending

  assert.deepEqual(stateTasks, ['fresh-task'])
  assert.deepEqual(loadingHistory, [])
})

test('hasInProgressMetricTasks detects only active execution statuses', () => {
  assert.equal(hasInProgressMetricTasks([]), false)
  assert.equal(hasInProgressMetricTasks([{ status: 'pending' }, { status: 'done' }, { status: 'failed' }, { status: 'cancelled' }]), false)
  assert.equal(hasInProgressMetricTasks([{ status: 'done' }, { status: 'waiting_account' }]), true)
  assert.equal(hasInProgressMetricTasks([{ status: 'queued' }]), true)
  assert.equal(hasInProgressMetricTasks([{ status: 'running' }]), true)
  assert.equal(hasInProgressMetricTasks([{ status: 'analyzing' }]), true)
})
