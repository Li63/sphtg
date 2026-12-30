export interface User {
  id: number
  tenant_id: number
  email: string
  role: string
  display_name: string
}

export interface AuthView {
  authenticated: boolean
  origin: string
  device_id: string
  expires_at: string
  user: User
}

export interface OriginInspection {
  origin: string
  host: string
  brand_name: string
  matched: boolean
  login_url: string
}

export interface BrowserStatus {
  available: boolean
  browser_name: string
  download_url: string
}

export interface DeviceSecurityView {
  status: 'waiting_for_keychain' | 'ready' | 'unavailable'
}

export interface RestoreProgressView {
  stage: 'reading_session' | 'refreshing_session' | 'saving_session' | 'complete' | ''
}

export interface PlatformManifest {
  kind: 'selfmedia' | 'metric'
  platform_code: string
  name: string
  compatibility: string
  login_url: string
  home_url: string
  allowed_origins: string[]
  auth_cookie_names?: string[]
  required_cookie_names?: string[]
  rule_version: string
  bundle_schema_version: number
  min_client_version: string
  can_create: boolean
}

export interface AccountView {
  id: number
  kind: string
  platform_code: string
  account_name: string
  observed_author_name?: string
  author_probe_state?: string
  status: string
  credential_version: number
  created_by: number
  created_at: string
  last_check_at?: string
  can_open: boolean
  can_check: boolean
  can_relogin: boolean
  can_rename: boolean
  can_delete: boolean
  is_public_pool: boolean
  disabled_reason?: string
  requires_subject_confirmation?: boolean
}

export type DesktopSessionStatus =
  | 'waiting_credentials'
  | 'uploaded'
  | 'validating'
  | 'confirmation_required'
  | 'success'
  | 'failed'
  | 'action_required'
  | 'expired'
  | 'cancelled'
  | 'rejected'
  | 'conflict'

export interface NetworkRoute {
  mode?: string
  status?: string
  location?: string
  message?: string
  requires_tunnel?: boolean
  allow_local_fallback?: boolean
}

export interface LoginSession {
  id: string
  status: DesktopSessionStatus
  expires_at: string
  manifest: PlatformManifest
  expected_credential_version: number
  network_route?: NetworkRoute
}

export interface OpenPlatformSession extends LoginSession {
  account_id: number
  mode: 'open'
}

export interface PendingSession extends LoginSession {
  mode: 'create' | 'relogin' | 'open'
  target_account_id: number
  account_name: string
  is_public_pool: boolean
}

export interface SessionProgress {
  server: {
    id: string
    status: DesktopSessionStatus
    error_code?: string
    error_message?: string
    result_account_id?: number
    expires_at: string
  }
  local: {
    status?: string
    phase?: string
    loggedIn?: boolean
    manualConfirm?: boolean
    pageReady?: boolean
    note?: string
  }
  uploaded: boolean
}

export interface PublishAgentStatus {
  active: boolean
  can_start: boolean
  batch_active: boolean
  batch_processed: number
  batch_succeeded: number
  batch_failed: number
  batch_unknown: number
  batch_unknown_record_ids?: number[]
  record_id: number
  article_id: number
  article_title: string
  account_id: number
  account_name: string
  platform_code: string
  final_submit_mode: 'manual_final' | 'auto_final' | ''
  current_agent: string
  current_step: string
  control_mode: 'agent' | 'human_active' | 'resume_validating' | 'paused' | 'manual_final_waiting' | 'final_submitting'
  progress_percent: number
  status: string
  last_error?: string
  final_validation?: {
    record_id: number
    check: string
    reason: string
  }
  updated_at: string
}

export interface InternalCapabilities {
  desktop_dry_run: boolean
  target_article_dry_run: boolean
  queue_publishing: boolean
}

export interface TargetArticleDryRunResult {
  run_id: string
  article_id: number
  platform_code: string
  status: string
  opened_editor: boolean
  final_checkpoint: boolean
  platform_post_id: string
  snapshot_digest: string
  csdn_continuity_diagnostic?: CSDNContinuityDiagnostic
  bootstrap_navigation_diagnostic?: BootstrapNavigationDiagnostic
  bootstrap_first_rejected_navigation?: BootstrapNavigationDiagnostic
  bootstrap_first_human_activity?: BootstrapFirstHumanActivity
}

export interface CSDNContinuityDiagnostic {
  credential_pair_complete: boolean
  comparison_mode: 'identity_pair' | 'full_snapshot'
  failure_class: 'not_checked' | 'none' | 'cookie' | 'identity' | 'page'
}

export type BootstrapRejectedGate =
  | 'none' | 'sameEditorPath' | 'bootstrapActive' | 'baselinePending' | 'humanClear'
  | 'checkpointClear' | 'finalPhaseClear' | 'bootstrapGenerationMatch' | 'requestPresent'
  | 'requestUrlMatch' | 'requestGenerationMatch' | 'startSeen' | 'documentRequestSeen'
  | 'documentLoaderMatch' | 'documentRequestIdPresent' | 'documentUrlMatch'
  | 'documentScriptInitiated' | 'requestFresh' | 'withinBootstrapWindow'
  | 'underRedirectLimit' | 'navigationOverlap' | 'other'

export type BootstrapHumanEventType =
  | 'none' | 'other' | 'navigation' | 'page_created' | 'page_closed' | 'pointerdown'
  | 'pointerup' | 'mousedown' | 'mouseup' | 'click' | 'submit' | 'keydown'
  | 'keypress' | 'keyup' | 'input' | 'change' | 'wheel' | 'touchstart'
  | 'touchend' | 'manual_submit_requested'

export interface BootstrapNavigationDiagnostic {
  cdp_attached: boolean
  request_reason: 'none' | 'scriptInitiated' | 'httpHeaderRefresh' | 'metaTagRefresh' | 'reload'
  navigation_type: 'none' | 'differentDocument' | 'reload' | 'reloadBypassingCache' | 'other'
  network_initiator: 'none' | 'script' | 'other' | 'parser' | 'preload'
  same_editor_path: boolean
  allowed: boolean
  redirect_count: number
  limit_hit: boolean
  navigation_ordinal: 'none' | 'first' | 'second' | 'third_or_later'
  agent_navigation_outcome: 'not_started' | 'pending' | 'allowed' | 'denied'
  renderer_request_gate: 'none' | 'agent_overlap' | 'reason' | 'disposition' | 'url' | 'conflict' | 'overlap' | 'accepted'
  unbound_start_seen: boolean
  unbound_document_seen: boolean
  unbound_commit_seen: boolean
  bootstrap_active: boolean
  baseline_pending: boolean
  human_clear: boolean
  checkpoint_clear: boolean
  final_phase_clear: boolean
  bootstrap_generation_match: boolean
  request_present: boolean
  request_url_match: boolean
  request_generation_match: boolean
  start_seen: boolean
  document_request_seen: boolean
  document_loader_match: boolean
  document_request_id_present: boolean
  request_id_equals_loader: boolean
  document_url_match: boolean
  document_script_initiated: boolean
  document_before_start: boolean
  request_fresh: boolean
  within_bootstrap_window: boolean
  under_redirect_limit: boolean
  first_rejected_gate: BootstrapRejectedGate
  first_human_event_type?: BootstrapHumanEventType
}

export interface BootstrapFirstHumanActivity {
  event_type: BootstrapHumanEventType
  page: 'primary' | 'popup' | 'none'
  during_agent_write: boolean
  pending_renderer_request: boolean
  cdp_attached: boolean
}

export interface InternalDryRunResult {
  platform_code: string
  status: string
  max_progress: number
  opened_editor: boolean
  human_activity: boolean
  human_event_type?: string
  parallel_human: boolean
  final_checkpoint: boolean
  platform_post_id: string
}

export interface MetricMonitorState {
  running: boolean
  status: 'idle' | 'polling' | 'asking' | 'waiting_human' | 'error'
  current_task_name?: string
  current_platform?: string
  current_question?: string
  current_query_id?: number
  completed_count: number
  failed_count: number
  last_error?: string
  last_activity_at?: string
  hint?: string
}

async function invoke<T>(method: string, ...args: unknown[]): Promise<T> {
  const fn = window.go?.main?.App?.[method]
  if (!fn) {
    throw new Error('桌面运行时未就绪，请通过 Wails 启动客户端')
  }
  return (await fn(...args)) as T
}

export const desktop = {
  deviceSecurityState: () => invoke<DeviceSecurityView>('DeviceSecurityState'),
  internalCapabilities: () => invoke<InternalCapabilities>('InternalCapabilities'),
  inspectOrigin: () => invoke<OriginInspection>('InspectOrigin'),
  browserStatus: () => invoke<BrowserStatus>('BrowserStatus'),
  openChromeDownload: () => invoke<void>('OpenChromeDownload'),
  login: (input: { email: string; password: string }) => invoke<AuthView>('Login', input),
  restore: () => invoke<AuthView>('Restore'),
  restoreProgress: () => invoke<RestoreProgressView>('RestoreProgress'),
  authState: () => invoke<AuthView>('AuthState'),
  platforms: () => invoke<PlatformManifest[]>('Platforms'),
  accounts: (kind = '') => invoke<AccountView[]>('Accounts', kind),
  checkAccount: (input: { kind: string; account_id: number }) => invoke<AccountView>('CheckAccount', input),
  renameAccount: (input: { kind: string; account_id: number; account_name: string }) => invoke<AccountView>('RenameAccount', input),
  deleteAccount: (input: { kind: string; account_id: number }) => invoke<void>('DeleteAccount', input),
  openPlatform: (input: { kind: string; account_id: number }) => invoke<OpenPlatformSession>('OpenPlatform', input),
  runInternalDesktopDryRun: (input: { kind: string; account_id: number }) =>
    invoke<InternalDryRunResult>('RunInternalDesktopDryRun', input),
  runTargetArticleDryRun: (input: { account_id: number; article_id: number; declare_ai_generated: boolean }) =>
    invoke<TargetArticleDryRunResult>('RunTargetArticleDryRun', input),
  beginLogin: (input: { kind: string; platform_code: string; mode: string; target_account_id: number; confirm_unverifiable_subject: boolean }) =>
    invoke<LoginSession>('BeginLogin', input),
  pollSession: (id: string) => invoke<SessionProgress>('PollSession', id),
  pendingSession: () => invoke<PendingSession | null>('PendingSession'),
  publishAgentStatus: () => invoke<PublishAgentStatus>('PublishAgentStatus'),
  startPublishBatch: () => invoke<void>('StartPublishBatch'),
  stopPublishBatch: () => invoke<void>('StopPublishBatch'),
  pausePublishAgent: () => invoke<void>('PausePublishAgent'),
  resumePublishAgent: () => invoke<void>('ResumePublishAgent'),
  cancelPublishAgent: () => invoke<void>('CancelPublishAgent'),
  startMetricMonitor: () => invoke<MetricMonitorState>('StartMetricMonitor'),
  stopMetricMonitor: () => invoke<MetricMonitorState>('StopMetricMonitor'),
  getMetricMonitorState: () => invoke<MetricMonitorState>('GetMetricMonitorState'),
  confirmCandidate: (id: string) => invoke<SessionProgress>('ConfirmCandidate', id),
  confirmLogin: (id: string) => invoke<void>('ConfirmLogin', id),
  saveOpenSession: (id: string) => invoke<SessionProgress>('SaveOpenSession', id),
  cancelLogin: (id: string) => invoke<void>('CancelLogin', id),
  logout: () => invoke<void>('Logout'),
  quit: () => invoke<void>('Quit'),
}
