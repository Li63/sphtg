import { describe, expect, it } from 'vitest'

import type { BootstrapFirstHumanActivity, BootstrapNavigationDiagnostic } from './api'
import { bootstrapDiagnosticNotice, bootstrapFirstHumanNotice, bootstrapFirstRejectedNotice, bootstrapFirstRejectedSummary, csdnContinuityNotice, publishStatusLabel, simulationCancelledNotice, simulationStep, targetDryRunCancelledNotice } from './simulationStatus'

describe('acceptance simulation presentation', () => {
  it('shows a paused simulation without calling it a failure', () => {
    expect(publishStatusLabel('paused', true)).toBe('模拟已暂停')
    expect(publishStatusLabel('running', true, 'human_active')).toBe('模拟已暂停')
    expect(publishStatusLabel('running', true, 'agent')).toBe('执行中')
    expect(publishStatusLabel('paused', false)).toBe('已暂停')
    expect(publishStatusLabel('paused', false, 'manual_final_waiting')).toBe('等待人工最终点击')
    expect(publishStatusLabel('running', false, 'manual_final_waiting')).toBe('等待人工最终点击')
    expect(simulationCancelledNotice('paused')).toBe('')
    expect(simulationStep({ active: true, status: 'paused', current_step: '等待人工操作（最近人工事件：navigation）' }, true))
      .toContain('最近人工事件：navigation')
  })

  it('shows an explicit stop as cancelled and does not offer a passing result', () => {
    expect(publishStatusLabel('cancelled', true)).toBe('模拟已取消')
    expect(simulationCancelledNotice('cancelled')).toBe('模拟已取消，未进入最终提交。')
    expect(simulationCancelledNotice('passed')).toBe('')
    expect(simulationStep({ active: false, status: 'cancelled', current_step: '模拟已取消，未进入最终提交' }, true))
      .toBe('模拟已取消，未进入最终提交')
    expect(simulationStep({ active: false, status: 'cancelled', current_step: '模拟已取消' }, false)).toBe('')
  })
})

describe('CSDN continuity diagnosis presentation', () => {
  it('uses fixed labels and never renders raw or malformed diagnostic values', () => {
    const valid = { credential_pair_complete: true, comparison_mode: 'identity_pair' as const, failure_class: 'cookie' as const }
    expect(csdnContinuityNotice('csdn', valid)).toContain('身份凭据配对完整、身份键校验、Cookie 连续性失败')
    expect(csdnContinuityNotice('sohu', valid)).toBe('')
    expect(csdnContinuityNotice('csdn')).toContain('未收到')
    const malicious = { ...valid, failure_class: 'UserToken=secret' } as unknown as typeof valid
    expect(csdnContinuityNotice('csdn', malicious)).toBe('CSDN 登录态诊断：格式无效。')
    expect(csdnContinuityNotice('csdn', malicious)).not.toContain('secret')
  })
})

describe('Baijiahao bootstrap navigation diagnostic', () => {
  const diagnostic: BootstrapNavigationDiagnostic = {
    cdp_attached: true, request_reason: 'reload', navigation_type: 'reload',
    network_initiator: 'other', same_editor_path: true, allowed: false,
    redirect_count: 2, limit_hit: false,
    navigation_ordinal: 'second', agent_navigation_outcome: 'denied', renderer_request_gate: 'overlap',
    unbound_start_seen: true, unbound_document_seen: false, unbound_commit_seen: true,
    bootstrap_active: true, baseline_pending: true, human_clear: true,
    checkpoint_clear: true, final_phase_clear: true, bootstrap_generation_match: true,
    request_present: true, request_url_match: true, request_generation_match: true,
    start_seen: true, document_request_seen: true, document_loader_match: true,
    document_request_id_present: true, request_id_equals_loader: true, document_url_match: true,
    document_script_initiated: true, document_before_start: true, request_fresh: true,
    within_bootstrap_window: true, under_redirect_limit: true,
    first_rejected_gate: 'navigationOverlap', first_human_event_type: 'navigation',
  }

  it('shows a missing event explicitly after cancellation', () => {
    expect(bootstrapDiagnosticNotice('baijiahao')).toBe('启动导航诊断：未收到。')
    expect(bootstrapDiagnosticNotice('sohu')).toBe('')
  })

  it('shows only approved fields and rejects an unexpected enum', () => {
    const text = bootstrapDiagnosticNotice('baijiahao', diagnostic)
    expect(text).toContain('发起=other')
    expect(text).toContain('重定向=2')
    expect(text).toContain('状态[bootstrapActive=true')
    expect(text).toContain('请求[requestPresent=true')
    expect(text).toContain('文档[startSeen=true')
    expect(text).toContain('requestIdEqualsLoader(仅诊断)=true')
    expect(text).toContain('首拒门禁=navigationOverlap')
    expect(text).toContain('首人工=navigation')
    expect(text).toContain('序位=second')
    expect(text).toContain('Agent导航=denied')
    expect(text).toContain('渲染请求门禁=overlap')
    expect(text).toContain('未绑定导航[unboundStartSeen=true,unboundDocumentSeen=false,unboundCommitSeen=true]')
    const unsafe = { ...diagnostic, request_reason: 'https://private.invalid/?cookie=secret' } as unknown as BootstrapNavigationDiagnostic
    expect(bootstrapDiagnosticNotice('baijiahao', unsafe)).toBe('启动导航诊断：格式无效。')
    const missing = { ...diagnostic, request_fresh: undefined } as unknown as BootstrapNavigationDiagnostic
    expect(bootstrapDiagnosticNotice('baijiahao', missing)).toBe('启动导航诊断：格式无效。')
    const secret = { ...diagnostic, document_url_match: 'https://private.invalid/?cookie=secret' } as unknown as BootstrapNavigationDiagnostic
    expect(bootstrapDiagnosticNotice('baijiahao', secret)).toBe('启动导航诊断：格式无效。')
    const invalidGate = { ...diagnostic, first_rejected_gate: 'requestIdEqualsLoader' } as unknown as BootstrapNavigationDiagnostic
    expect(bootstrapDiagnosticNotice('baijiahao', invalidGate)).toBe('启动导航诊断：格式无效。')
    const invalidHuman = { ...diagnostic, first_human_event_type: 'https://private.invalid/' } as unknown as BootstrapNavigationDiagnostic
    expect(bootstrapDiagnosticNotice('baijiahao', invalidHuman)).toBe('启动导航诊断：格式无效。')
    const missingHuman = { ...diagnostic, first_human_event_type: undefined }
    expect(bootstrapDiagnosticNotice('baijiahao', missingHuman)).toBe('启动导航诊断：格式无效。')
    for (const key of ['navigation_ordinal', 'agent_navigation_outcome', 'renderer_request_gate', 'unbound_start_seen', 'unbound_document_seen', 'unbound_commit_seen'] as const) {
      const untrusted = { ...diagnostic, [key]: 'https://private.invalid/?cookie=secret' } as unknown as BootstrapNavigationDiagnostic
      expect(bootstrapDiagnosticNotice('baijiahao', untrusted)).toBe('启动导航诊断：格式无效。')
    }
    const extra = { ...diagnostic, raw_url: 'https://private.invalid/?cookie=secret' } as unknown as BootstrapNavigationDiagnostic
    expect(bootstrapDiagnosticNotice('baijiahao', extra)).not.toContain('private.invalid')
  })

  it('shows the first rejected and first human snapshots without raw fields', () => {
    const rejected = { ...diagnostic, first_human_event_type: undefined }
    const firstHuman: BootstrapFirstHumanActivity = {
      event_type: 'navigation', page: 'primary', during_agent_write: false,
      pending_renderer_request: true, cdp_attached: true,
    }
    expect(bootstrapFirstRejectedNotice('baijiahao', rejected)).toContain('首拒门禁=navigationOverlap')
    expect(bootstrapFirstRejectedNotice('baijiahao', rejected)).toContain('未绑定导航[unboundStartSeen=true')
    expect(bootstrapFirstHumanNotice('baijiahao', firstHuman)).toContain('待处理渲染请求=true')
    expect(bootstrapFirstRejectedNotice('baijiahao')).toBe('首拒导航：未收到。')
    expect(bootstrapFirstHumanNotice('baijiahao')).toBe('首个人工事件：未收到。')
    expect(bootstrapFirstRejectedNotice('sohu', rejected)).toBe('')
    expect(bootstrapFirstHumanNotice('sohu', firstHuman)).toBe('')
    const invalidPage = { ...firstHuman, page: 'https://private.invalid/' } as unknown as BootstrapFirstHumanActivity
    expect(bootstrapFirstHumanNotice('baijiahao', invalidPage)).toBe('首个人工事件：格式无效。')
    const missingBoolean = { ...firstHuman, pending_renderer_request: undefined } as unknown as BootstrapFirstHumanActivity
    expect(bootstrapFirstHumanNotice('baijiahao', missingBoolean)).toBe('首个人工事件：格式无效。')
  })

  it('puts a short validated first rejection before the long cancelled diagnostic', () => {
    const rejected: BootstrapNavigationDiagnostic = {
      ...diagnostic, first_rejected_gate: 'requestPresent', request_present: false,
      request_reason: 'none', navigation_type: 'reload', network_initiator: 'script',
      navigation_ordinal: 'second', agent_navigation_outcome: 'allowed', renderer_request_gate: 'none',
      unbound_start_seen: true, unbound_document_seen: true, unbound_commit_seen: true,
      first_human_event_type: undefined,
    }
    const firstHuman: BootstrapFirstHumanActivity = {
      event_type: 'navigation', page: 'primary', during_agent_write: false,
      pending_renderer_request: false, cdp_attached: true,
    }
    const summary = bootstrapFirstRejectedSummary('baijiahao', rejected, firstHuman)
    expect(summary.length).toBeLessThan(300)
    for (const field of [
      '首拒门禁=requestPresent', '序位=second', 'Agent导航=allowed', '渲染请求门禁=none',
      '导航类型=reload', '发起方=script', '未绑定[start=true,document=true,commit=true]',
      '首人工事件=navigation', 'Agent写入中=false', '待处理渲染请求=false',
    ]) expect(summary).toContain(field)
    const notice = targetDryRunCancelledNotice({
      article_id: 5567, platform_code: 'baijiahao', run_id: 'run-1', status: 'cancelled',
      bootstrap_navigation_diagnostic: diagnostic,
      bootstrap_first_rejected_navigation: rejected,
      bootstrap_first_human_activity: firstHuman,
    })
    expect(notice.startsWith(summary)).toBe(true)
    expect(notice.indexOf('首拒摘要')).toBeLessThan(notice.indexOf('运行 ID：run-1'))
    expect(notice).toContain('启动导航诊断：')
    expect(notice).toContain('首拒导航：')
    expect(notice).toContain('首个人工事件：')
    const longest = bootstrapFirstRejectedSummary('baijiahao', {
      ...rejected, first_rejected_gate: 'bootstrapGenerationMatch', navigation_ordinal: 'third_or_later',
      agent_navigation_outcome: 'not_started', renderer_request_gate: 'agent_overlap',
      request_reason: 'httpHeaderRefresh', navigation_type: 'reloadBypassingCache',
      network_initiator: 'preload',
    }, { ...firstHuman, event_type: 'manual_submit_requested' })
    expect(longest.length).toBeLessThan(300)
  })

  it('keeps untrusted fields out of the short first rejection', () => {
    const rejected = { ...diagnostic, first_human_event_type: undefined,
      raw_url: 'https://private.invalid/?cookie=secret' } as BootstrapNavigationDiagnostic
    const firstHuman: BootstrapFirstHumanActivity = {
      event_type: 'navigation', page: 'primary', during_agent_write: false,
      pending_renderer_request: false, cdp_attached: true,
    }
    expect(bootstrapFirstRejectedSummary('baijiahao', rejected, firstHuman)).not.toContain('private.invalid')
    expect(bootstrapFirstRejectedSummary('sohu', rejected, firstHuman)).toBe('')
    expect(bootstrapFirstRejectedSummary('baijiahao')).toBe('首拒摘要：未收到。')
    expect(bootstrapFirstRejectedSummary('baijiahao', rejected)).toContain('首人工事件=未收到')
    for (const key of ['navigation_ordinal', 'agent_navigation_outcome', 'renderer_request_gate',
      'network_initiator', 'unbound_start_seen'] as const) {
      const unsafe = { ...rejected, [key]: 'https://private.invalid/?cookie=secret' } as unknown as BootstrapNavigationDiagnostic
      expect(bootstrapFirstRejectedSummary('baijiahao', unsafe, firstHuman)).toBe('首拒摘要：格式无效。')
    }
    const unsafeHuman = { ...firstHuman, pending_renderer_request: 'https://private.invalid/' } as unknown as BootstrapFirstHumanActivity
    expect(bootstrapFirstRejectedSummary('baijiahao', rejected, unsafeHuman)).toBe('首拒摘要：格式无效。')
  })
})
