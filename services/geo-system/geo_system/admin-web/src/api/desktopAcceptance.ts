import http from './client'

export type AcceptanceStatus = 'pending' | 'accepted'

export interface DesktopAcceptance {
  platform_code: string
  desktop_capability: boolean
  desktop_acceptance_status: AcceptanceStatus
  minimum_executor_revision?: string
  evidence_url?: string
  evidence_sha256?: string
  approved_by?: number
  approved_at?: string
}

export interface DesktopAcceptanceEvent {
  id: number
  platform_code: string
  status: AcceptanceStatus
  minimum_executor_revision: string
  evidence_url: string
  evidence_sha256: string
  reason: string
  actor_user_id: number
  created_at: string
}

export interface DesktopAutoApproval {
  platform_code: string
  status: 'approved' | 'revoked'
  minimum_executor_revision?: string
  evidence_url?: string
  evidence_sha256?: string
  canary_record_id?: number
  approved_by?: number
  approved_at?: string
}

export interface DesktopAutoApprovalEvent {
  id: number
  platform_code: string
  status: 'approved' | 'revoked'
  minimum_executor_revision: string
  evidence_url: string
  evidence_sha256: string
  reason: string
  canary_record_id: number
  actor_user_id: number
  created_at: string
}

export interface SetDesktopAutoApproval {
  status: 'approved' | 'revoked'
  minimum_executor_revision?: string
  evidence_url?: string
  evidence_sha256?: string
  reason?: string
}

export interface SetDesktopAcceptance {
  status: AcceptanceStatus
  minimum_executor_revision?: string
  evidence_url?: string
  evidence_sha256?: string
  reason?: string
}

export interface DesktopReceiptSupplement {
  platform_post_id: string
  published_url: string
  platform_review_status: 'pending_review' | 'published' | 'review_rejected'
  platform_observed_at: string
  evidence_source: 'platform_content_list' | 'platform_review_list'
}

export interface DesktopReceiptSupplementState {
  record_id: number
  tenant_id: number
  article_id: number
  account_id: number
  platform_code: string
  original_review_event_id: number
  expected_token?: string
  supplemented?: boolean
  supplement_event_id?: number
  receipt?: DesktopReceiptSupplement
}

export interface SubmitDesktopReceiptSupplement extends DesktopReceiptSupplement {
  tenant_id: number
  article_id: number
  account_id: number
  platform_code: string
  expected_token: string
  exact_account_article_verified: true
}

const base = '/api/v1/admin/selfmedia/desktop-acceptance'
const autoBase = '/api/v1/admin/selfmedia/desktop-auto-approval'

export interface OrphanAccountGuard {
  id: number
  tenant_id: number
  account_id: number
  platform_code: string
  record_id?: number
  record_status?: string
  submit_started: boolean
  reason: string
  updated_at: string
}

export const desktopAcceptanceApi = {
  listOrphanAccountGuards() {
    return http.get<{ items: OrphanAccountGuard[] }>('/api/v1/admin/selfmedia/orphan-account-guards')
  },
  clearOrphanAccountGuard(guard: OrphanAccountGuard) {
    return http.post<{ id: number; status: string; cleared: boolean }>(
      `/api/v1/admin/selfmedia/orphan-account-guards/${guard.id}/clear`,
      { tenant_id: guard.tenant_id, account_id: guard.account_id, old_browser_process_stopped: true },
    )
  },
  list() {
    return http.get<{ items: DesktopAcceptance[] }>(base)
  },
  history(code: string) {
    return http.get<{ items: DesktopAcceptanceEvent[] }>(`${base}/${encodeURIComponent(code)}/history`)
  },
  set(code: string, payload: SetDesktopAcceptance) {
    return http.put<DesktopAcceptance>(`${base}/${encodeURIComponent(code)}`, payload)
  },
  listAutoApproval() {
    return http.get<{ items: DesktopAutoApproval[] }>(autoBase, {
      headers: { 'X-Silent': '1' },
    })
  },
  autoApprovalHistory(code: string) {
    return http.get<{ items: DesktopAutoApprovalEvent[] }>(`${autoBase}/${encodeURIComponent(code)}/history`)
  },
  confirmAutoCanary(code: string) {
    return http.post<{ platform_code: string; observation_started_at: string }>(`${autoBase}/${encodeURIComponent(code)}/confirm-canary`)
  },
  setAutoApproval(code: string, payload: SetDesktopAutoApproval) {
    return http.put<DesktopAutoApproval>(`${autoBase}/${encodeURIComponent(code)}`, payload)
  },
  receiptSupplement(recordID: number) {
    return http.get<DesktopReceiptSupplementState>(`/api/v1/admin/selfmedia/records/${recordID}/supplement-desktop-receipt`)
  },
  supplementReceipt(recordID: number, payload: SubmitDesktopReceiptSupplement) {
    return http.post<{ id: number; receipt_event_id: number; status: 'supplemented' }>(`/api/v1/admin/selfmedia/records/${recordID}/supplement-desktop-receipt`, payload)
  },
}
