// @ts-expect-error Node's built-in TypeScript runner requires the source extension.
import { createLatestRequestGate } from './latestRequest.ts'

export interface MetricDashboardRequestControllerOptions<ReportData, TaskData> {
  requestReport: () => Promise<ReportData>
  applyReport: (data: ReportData) => boolean | void
  failReport: (error: unknown) => void
  setReportLoading: (loading: boolean) => void
  setReportPage: (page: number) => void

  requestTasks: () => Promise<TaskData>
  applyTasks: (data: TaskData) => boolean | void
  failTasks: (error: unknown) => void
  setTasksLoading: (loading: boolean) => void
  setTaskPage: (page: number) => void
}

export interface LoadTasksOptions {
  silent?: boolean
}

export interface MetricDashboardRequestController {
  loadReport: () => Promise<void>
  changeReportFilter: () => Promise<void>
  changeReportPage: (page: number) => Promise<void>
  loadTasks: (options?: LoadTasksOptions) => Promise<void>
  changeTaskFilter: () => Promise<void>
  changeTaskPage: (page: number) => Promise<void>
}

const IN_PROGRESS_TASK_STATUSES = new Set(['queued', 'waiting_account', 'running', 'analyzing'])

export function hasInProgressMetricTasks(tasks: ReadonlyArray<{ status?: string }>): boolean {
  return tasks.some((task) => typeof task.status === 'string' && IN_PROGRESS_TASK_STATUSES.has(task.status))
}

/**
 * Owns the Search Report and Recent Tasks request lanes used by the dashboard.
 * The lanes deliberately have separate sequence gates: filters, pagination,
 * failures, and late responses in one lane cannot trigger or invalidate the
 * other lane. Returning true from an apply callback reloads the same lane; the
 * dashboard uses that for an empty last page after data changes.
 */
export function createMetricDashboardRequestController<ReportData, TaskData>(
  options: MetricDashboardRequestControllerOptions<ReportData, TaskData>,
): MetricDashboardRequestController {
  const reportGate = createLatestRequestGate()
  const taskGate = createLatestRequestGate()

  async function loadReport(): Promise<void> {
    const requestSequence = reportGate.begin()
    options.setReportLoading(true)
    try {
      const data = await options.requestReport()
      if (!reportGate.isCurrent(requestSequence)) return
      const reloadCurrentLane = options.applyReport(data)
      if (reloadCurrentLane && reportGate.isCurrent(requestSequence)) {
        await loadReport()
      }
    } catch (error) {
      if (!reportGate.isCurrent(requestSequence)) return
      options.failReport(error)
    } finally {
      if (reportGate.isCurrent(requestSequence)) options.setReportLoading(false)
    }
  }

  async function loadTasks(loadOptions?: LoadTasksOptions): Promise<void> {
    const silent = Boolean(loadOptions?.silent)
    const requestSequence = taskGate.begin()
    if (!silent) options.setTasksLoading(true)
    try {
      const data = await options.requestTasks()
      if (!taskGate.isCurrent(requestSequence)) return
      const reloadCurrentLane = options.applyTasks(data)
      if (reloadCurrentLane && taskGate.isCurrent(requestSequence)) {
        await loadTasks(loadOptions)
      }
    } catch (error) {
      if (!taskGate.isCurrent(requestSequence)) return
      options.failTasks(error)
    } finally {
      if (!silent && taskGate.isCurrent(requestSequence)) options.setTasksLoading(false)
    }
  }

  return {
    loadReport,
    changeReportFilter() {
      options.setReportPage(1)
      return loadReport()
    },
    changeReportPage(page: number) {
      options.setReportPage(page)
      return loadReport()
    },
    loadTasks,
    changeTaskFilter() {
      options.setTaskPage(1)
      return loadTasks()
    },
    changeTaskPage(page: number) {
      options.setTaskPage(page)
      return loadTasks()
    },
  }
}
