import type { BootstrapFirstHumanActivity, BootstrapNavigationDiagnostic, CSDNContinuityDiagnostic, PublishAgentStatus, TargetArticleDryRunResult } from './api'

export function publishStatusLabel(value?: string, simulation = false, controlMode?: PublishAgentStatus['control_mode']): string {
  if (!simulation && controlMode === 'manual_final_waiting' && (value === 'paused' || value === 'running')) {
    return '等待人工最终点击'
  }
  const paused = value === 'paused' || (value === 'running' && (controlMode === 'human_active' || controlMode === 'paused'))
  if (simulation && paused) return '模拟已暂停'
  if (simulation && value === 'cancelled') return '模拟已取消'
  return ({
    idle: '等待任务',
    running: '执行中',
    paused: '已暂停',
    success: '已完成',
    failed: '失败',
    offline: '等待网络',
    browser_unavailable: 'Chrome 不可用',
    waiting_for_login_window: '等待登录窗口',
    batch_starting: '正在启动本轮',
    stopping: '正在停止',
    cancelled: '已停止',
    unknown: '结果待核验',
    unsupported_submit_mode: '发布模式不受支持',
  } as Record<string, string>)[value || ''] || value || '正在初始化'
}

export function simulationCancelledNotice(status: string): string {
  return status === 'cancelled' ? '模拟已取消，未进入最终提交。' : ''
}

export function simulationStep(status: Pick<PublishAgentStatus, 'active' | 'status' | 'current_step'> | null, simulation: boolean): string {
  if (!simulation || !status || !status.active && status.status !== 'cancelled') return ''
  return status.current_step
}

export function csdnContinuityNotice(platformCode: string, diagnostic?: CSDNContinuityDiagnostic): string {
  if (platformCode !== 'csdn') return ''
  if (!diagnostic) return 'CSDN 登录态诊断：未收到。'
  const { credential_pair_complete: complete, comparison_mode: mode, failure_class: failure } = diagnostic
  if (typeof complete !== 'boolean' || (complete ? mode !== 'identity_pair' : mode !== 'full_snapshot')) {
    return 'CSDN 登录态诊断：格式无效。'
  }
  const labels: Record<CSDNContinuityDiagnostic['failure_class'], string> = {
    not_checked: '尚未校验', none: '校验通过', cookie: 'Cookie 连续性失败',
    identity: '身份连续性失败', page: '页面校验失败',
  }
  if (!Object.hasOwn(labels, failure)) return 'CSDN 登录态诊断：格式无效。'
  return `CSDN 登录态诊断：${complete ? '身份凭据配对完整、身份键校验' : '身份凭据配对不完整、完整快照校验'}、${labels[failure]}。`
}

const bootstrapFlagGroups: Array<{ name: string; flags: Array<[string, keyof BootstrapNavigationDiagnostic]> }> = [
  { name: '状态', flags: [
    ['bootstrapActive', 'bootstrap_active'], ['baselinePending', 'baseline_pending'],
    ['humanClear', 'human_clear'], ['checkpointClear', 'checkpoint_clear'],
    ['finalPhaseClear', 'final_phase_clear'], ['bootstrapGenerationMatch', 'bootstrap_generation_match'],
  ] },
  { name: '请求', flags: [
    ['requestPresent', 'request_present'], ['requestUrlMatch', 'request_url_match'],
    ['requestGenerationMatch', 'request_generation_match'], ['requestFresh', 'request_fresh'],
    ['withinBootstrapWindow', 'within_bootstrap_window'], ['underRedirectLimit', 'under_redirect_limit'],
  ] },
  { name: '文档', flags: [
    ['startSeen', 'start_seen'], ['documentRequestSeen', 'document_request_seen'],
    ['documentLoaderMatch', 'document_loader_match'], ['documentRequestIdPresent', 'document_request_id_present'],
    ['requestIdEqualsLoader(仅诊断)', 'request_id_equals_loader'], ['documentUrlMatch', 'document_url_match'],
    ['documentScriptInitiated', 'document_script_initiated'], ['documentBeforeStart', 'document_before_start'],
  ] },
  { name: '未绑定导航', flags: [
    ['unboundStartSeen', 'unbound_start_seen'], ['unboundDocumentSeen', 'unbound_document_seen'],
    ['unboundCommitSeen', 'unbound_commit_seen'],
  ] },
]

const rejectedGates = [
  'none', 'sameEditorPath', 'bootstrapActive', 'baselinePending', 'humanClear', 'checkpointClear',
  'finalPhaseClear', 'bootstrapGenerationMatch', 'requestPresent', 'requestUrlMatch', 'requestGenerationMatch',
  'startSeen', 'documentRequestSeen', 'documentLoaderMatch', 'documentRequestIdPresent', 'documentUrlMatch',
  'documentScriptInitiated', 'requestFresh', 'withinBootstrapWindow', 'underRedirectLimit', 'navigationOverlap', 'other',
]
const humanEventTypes = [
  'none', 'other', 'navigation', 'page_created', 'page_closed', 'pointerdown', 'pointerup', 'mousedown', 'mouseup',
  'click', 'submit', 'keydown', 'keypress', 'keyup', 'input', 'change', 'wheel', 'touchstart', 'touchend',
  'manual_submit_requested',
]

export function bootstrapDiagnosticNotice(platformCode: string, diagnostic?: BootstrapNavigationDiagnostic): string {
  return formatBootstrapDiagnostic(platformCode, diagnostic, false)
}

export function bootstrapFirstRejectedNotice(platformCode: string, diagnostic?: BootstrapNavigationDiagnostic): string {
  return formatBootstrapDiagnostic(platformCode, diagnostic, true)
}

function validBootstrapDiagnostic(diagnostic: BootstrapNavigationDiagnostic, firstRejected: boolean): boolean {
  const reason = ['none', 'scriptInitiated', 'httpHeaderRefresh', 'metaTagRefresh', 'reload']
  const navigation = ['none', 'differentDocument', 'reload', 'reloadBypassingCache', 'other']
  const initiator = ['none', 'script', 'other', 'parser', 'preload']
  const ordinal = ['none', 'first', 'second', 'third_or_later']
  const agentOutcome = ['not_started', 'pending', 'allowed', 'denied']
  const rendererGate = ['none', 'agent_overlap', 'reason', 'disposition', 'url', 'conflict', 'overlap', 'accepted']
  return reason.includes(diagnostic.request_reason) && navigation.includes(diagnostic.navigation_type)
    && initiator.includes(diagnostic.network_initiator)
    && ordinal.includes(diagnostic.navigation_ordinal)
    && agentOutcome.includes(diagnostic.agent_navigation_outcome)
    && rendererGate.includes(diagnostic.renderer_request_gate)
    && typeof diagnostic.cdp_attached === 'boolean' && typeof diagnostic.same_editor_path === 'boolean'
    && typeof diagnostic.allowed === 'boolean' && typeof diagnostic.limit_hit === 'boolean'
    && rejectedGates.includes(diagnostic.first_rejected_gate)
    && (firstRejected || humanEventTypes.includes(diagnostic.first_human_event_type || ''))
    && bootstrapFlagGroups.every((group) => group.flags.every(([, key]) => typeof diagnostic[key] === 'boolean'))
    && Number.isInteger(diagnostic.redirect_count) && diagnostic.redirect_count >= 0 && diagnostic.redirect_count <= 3
}

function formatBootstrapDiagnostic(platformCode: string, diagnostic: BootstrapNavigationDiagnostic | undefined, firstRejected: boolean): string {
  if (platformCode !== 'baijiahao') return ''
  const title = firstRejected ? '首拒导航' : '启动导航诊断'
  if (!diagnostic) return `${title}：未收到。`
  if (!validBootstrapDiagnostic(diagnostic, firstRejected)) return `${title}：格式无效。`
  const firstHuman = firstRejected ? '' : `，首人工=${diagnostic.first_human_event_type}`
  const base = `${title}：请求=${diagnostic.request_reason}，导航=${diagnostic.navigation_type}，发起=${diagnostic.network_initiator}，同编辑页=${diagnostic.same_editor_path}，放行=${diagnostic.allowed}，重定向=${diagnostic.redirect_count}，CDP=${diagnostic.cdp_attached}，触顶=${diagnostic.limit_hit}，序位=${diagnostic.navigation_ordinal}，Agent导航=${diagnostic.agent_navigation_outcome}，渲染请求门禁=${diagnostic.renderer_request_gate}，首拒门禁=${diagnostic.first_rejected_gate}${firstHuman}`
  const groups = bootstrapFlagGroups.map((group) => `${group.name}[${group.flags.map(([name, key]) => `${name}=${diagnostic[key]}`).join(',')}]`)
  return `${base}；${groups.join('；')}。`
}

function validFirstHumanActivity(activity: BootstrapFirstHumanActivity): boolean {
  return humanEventTypes.includes(activity.event_type) && ['primary', 'popup', 'none'].includes(activity.page)
    && typeof activity.during_agent_write === 'boolean' && typeof activity.pending_renderer_request === 'boolean'
    && typeof activity.cdp_attached === 'boolean'
}

export function bootstrapFirstRejectedSummary(
  platformCode: string, diagnostic?: BootstrapNavigationDiagnostic, activity?: BootstrapFirstHumanActivity,
): string {
  if (platformCode !== 'baijiahao') return ''
  if (!diagnostic) return '首拒摘要：未收到。'
  if (!validBootstrapDiagnostic(diagnostic, true) || (activity && !validFirstHumanActivity(activity))) {
    return '首拒摘要：格式无效。'
  }
  const human = activity?.event_type ?? '未收到'
  const duringWrite = activity?.during_agent_write ?? '未收到'
  const pendingRenderer = activity?.pending_renderer_request ?? '未收到'
  return `首拒摘要：首拒门禁=${diagnostic.first_rejected_gate}，序位=${diagnostic.navigation_ordinal}，Agent导航=${diagnostic.agent_navigation_outcome}，渲染请求门禁=${diagnostic.renderer_request_gate}，请求=${diagnostic.request_reason}，导航类型=${diagnostic.navigation_type}，发起方=${diagnostic.network_initiator}，未绑定[start=${diagnostic.unbound_start_seen},document=${diagnostic.unbound_document_seen},commit=${diagnostic.unbound_commit_seen}]，首人工事件=${human}，Agent写入中=${duringWrite}，待处理渲染请求=${pendingRenderer}。`
}

export function bootstrapFirstHumanNotice(platformCode: string, activity?: BootstrapFirstHumanActivity): string {
  if (platformCode !== 'baijiahao') return ''
  if (!activity) return '首个人工事件：未收到。'
  if (!validFirstHumanActivity(activity)) {
    return '首个人工事件：格式无效。'
  }
  return `首个人工事件：类型=${activity.event_type}，页面=${activity.page}，Agent写入中=${activity.during_agent_write}，待处理渲染请求=${activity.pending_renderer_request}，CDP=${activity.cdp_attached}。`
}

export function targetDryRunCancelledNotice(result: Pick<TargetArticleDryRunResult,
  'article_id' | 'platform_code' | 'run_id' | 'status' | 'bootstrap_navigation_diagnostic'
  | 'bootstrap_first_rejected_navigation' | 'bootstrap_first_human_activity' | 'csdn_continuity_diagnostic'>): string {
  const platform = result.platform_code
  const intro = `目标文章 ${result.article_id}：${simulationCancelledNotice(result.status)}运行 ID：${result.run_id || '未创建'}。`
  const details = [
    bootstrapDiagnosticNotice(platform, result.bootstrap_navigation_diagnostic),
    bootstrapFirstRejectedNotice(platform, result.bootstrap_first_rejected_navigation),
    bootstrapFirstHumanNotice(platform, result.bootstrap_first_human_activity),
    csdnContinuityNotice(platform, result.csdn_continuity_diagnostic),
  ].filter(Boolean).join(' ')
  if (platform !== 'baijiahao') return `${intro}${details}`
  const summary = bootstrapFirstRejectedSummary(
    platform, result.bootstrap_first_rejected_navigation, result.bootstrap_first_human_activity,
  )
  return `${summary} ${intro}${details}`
}
