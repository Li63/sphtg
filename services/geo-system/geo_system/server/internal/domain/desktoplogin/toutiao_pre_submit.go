package desktoplogin

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
)

// This query is limited to the built-in local fixture, not arbitrary titles.
const toutiaoInternalSampleTitle = "桌面发布安全联调（不会正式发布）"
const toutiaoSessionSamplePrefix = "头条预填-"

// The open session is a unique database row. Its digest makes this local
// sample distinct without disclosing the session identifier to the platform.
func toutiaoSessionSampleTitle(sessionID string) string {
	digest := sha256.Sum256([]byte(sessionID))
	// Twenty-four hex characters retain 96 digest bits while keeping the
	// complete title below Toutiao's 30-character limit.
	return toutiaoSessionSamplePrefix + hex.EncodeToString(digest[:12])
}

func validToutiaoSampleTitleShape(title string) bool {
	if !strings.HasPrefix(title, toutiaoSessionSamplePrefix) {
		return false
	}
	digest, err := hex.DecodeString(strings.TrimPrefix(title, toutiaoSessionSamplePrefix))
	return err == nil && len(digest) == 12
}

type ToutiaoPreSubmitInput struct {
	TenantID     int64
	UserID       int64
	Role         string
	DeviceID     string
	AccountID    int64
	SessionID    string
	PlatformCode string
	SampleTitle  string
}

// All response fields are fixed enums or bounded counts; no article or account
// identifiers leave this preflight result.
type ToutiaoPreSubmitResult struct {
	Status           string `json:"status"`
	Reason           string `json:"reason"`
	SameTitleRecords int64  `json:"same_title_records"`
	ActiveSessions   int64  `json:"active_sessions"`
}

func toutiaoPreSubmitResult(status, reason string, titles, sessions int64) ToutiaoPreSubmitResult {
	bound := func(n int64) int64 {
		if n < 0 {
			return 0
		}
		if n > 99 {
			return 99
		}
		return n
	}
	return ToutiaoPreSubmitResult{Status: status, Reason: reason,
		SameTitleRecords: bound(titles), ActiveSessions: bound(sessions)}
}

// ToutiaoPreSubmitPreflight only reads system state. The caller's open session
// reserves this account from ordinary claims. Platform drafts and all works
// pages still need a separate complete read-only check before local prefill.
func (s *Service) ToutiaoPreSubmitPreflight(ctx context.Context, in ToutiaoPreSubmitInput) ToutiaoPreSubmitResult {
	unverified := func(reason string) ToutiaoPreSubmitResult { return toutiaoPreSubmitResult("unverified", reason, 0, 0) }
	if s == nil || s.db == nil {
		return unverified("query_unavailable")
	}
	if in.TenantID <= 0 || in.UserID <= 0 || in.AccountID <= 0 ||
		strings.TrimSpace(in.DeviceID) == "" || strings.TrimSpace(in.SessionID) == "" ||
		in.PlatformCode != "toutiao" || !validToutiaoSampleTitleShape(in.SampleTitle) {
		return unverified("invalid_scope")
	}
	db := s.db.WithContext(ctx)
	now := time.Now().UTC()
	var session LoginSession
	if err := db.Where("id = ? AND tenant_id = ? AND user_id = ? AND device_id = ? AND kind = ? AND platform_code = ? AND mode = ? AND target_account_id = ? AND status = ? AND expires_at > ?",
		in.SessionID, in.TenantID, in.UserID, in.DeviceID, KindSelfMedia, "toutiao", ModeOpen, in.AccountID, StatusWaitingCredentials, now).
		Take(&session).Error; err != nil {
		return unverified("session_unverified")
	}
	if in.SampleTitle != toutiaoSessionSampleTitle(session.ID) {
		return unverified("invalid_scope")
	}
	var account platformaccount.Account
	if err := db.Select("id", "tenant_id", "created_by", "platform_code", "status", "credential_version", "platform_subject_hash", "is_public_pool").
		Where("id = ? AND platform_code = ? AND deleted_at IS NULL", in.AccountID, "toutiao").Take(&account).Error; err != nil {
		return unverified("account_unverified")
	}
	// Opening a session checked ownership earlier. Recheck the current role and
	// account owner before each prefill gate, including after a list walk.
	if !CanOpenAccount(in.Role, in.TenantID, in.UserID,
		account.TenantID, account.CreatedBy, account.IsPublicPool == 1) {
		return unverified("account_unverified")
	}
	subject, subjectErr := hex.DecodeString(account.PlatformSubjectHash)
	if account.Status != platformaccount.StatusHealthy ||
		account.CredentialVersion != session.ExpectedCredentialVersion || subjectErr != nil || len(subject) != 32 {
		return unverified("account_unverified")
	}
	// A second account for the same third-party identity can race this open
	// session, including across tenants; ambiguous ownership fails closed.
	var aliases int64
	if err := db.Table("platform_accounts").Where("platform_code = ? AND platform_subject_hash = ? AND deleted_at IS NULL",
		"toutiao", account.PlatformSubjectHash).Count(&aliases).Error; err != nil {
		return unverified("query_unavailable")
	}
	if aliases != 1 {
		return unverified("subject_ambiguous")
	}
	var active int64
	if err := db.Table("publish_records").Where("account_id = ? AND status = ?", in.AccountID, "running").Count(&active).Error; err != nil {
		return unverified("query_unavailable")
	}
	if active > 0 {
		return toutiaoPreSubmitResult("blocked", "account_busy", 0, active)
	}
	if err := db.Table("selfmedia_login_sessions").Where("target_account_id = ? AND status = ? AND phase IN ?",
		in.AccountID, "waiting", []string{"manual_browse", "manual_saving"}).Count(&active).Error; err != nil {
		return unverified("query_unavailable")
	}
	if active > 0 {
		return toutiaoPreSubmitResult("blocked", "account_busy", 0, active)
	}
	// Match the account lease rule: a non-terminal session still occupies the
	// account until cleanup records a terminal status, even if its clock expired.
	if err := db.Model(&LoginSession{}).Where("target_account_id = ? AND id <> ? AND status IN ?",
		in.AccountID, in.SessionID, activeSessionStatuses).Count(&active).Error; err != nil {
		return unverified("query_unavailable")
	}
	if active > 0 {
		return toutiaoPreSubmitResult("blocked", "account_busy", 0, active)
	}
	// A checkpoint can preserve the title used at submit time even after the
	// article is renamed. Check that immutable snapshot before current titles.
	var submitted int64
	if err := db.Table("publish_records").Where(
		"account_id = ? AND platform_code = ? AND COALESCE(JSON_UNQUOTE(JSON_EXTRACT(extra, '$.submitted_title')), '') IN ?",
		in.AccountID, "toutiao", []string{in.SampleTitle, toutiaoInternalSampleTitle},
	).Count(&submitted).Error; err != nil {
		return unverified("query_unavailable")
	}
	if submitted > 0 {
		return toutiaoPreSubmitResult("blocked", "same_title_found", submitted, 0)
	}
	// Preserve historical record, acceptance and dry-run evidence regardless
	// of their current status. A query failure is unknown, never clear.
	var recorded int64
	for _, q := range []struct{ table, join, accountColumn string }{
		{"publish_records AS r", "JOIN articles AS a ON a.id = r.article_id", "r.account_id"},
		{"selfmedia_acceptance_attempts AS x", "JOIN articles AS a ON a.id = x.article_id", "x.account_id"},
		{"desktop_publish_dry_runs AS d", "JOIN articles AS a ON a.id = d.article_id", "d.account_id"},
	} {
		var n int64
		if err := db.Table(q.table).Joins(q.join).
			Where(q.accountColumn+" = ? AND a.title IN ?", in.AccountID,
				[]string{in.SampleTitle, toutiaoInternalSampleTitle}).
			Count(&n).Error; err != nil {
			return unverified("query_unavailable")
		}
		recorded += n
		if recorded > 0 {
			return toutiaoPreSubmitResult("blocked", "same_title_found", recorded, 0)
		}
	}
	// An article row without an account-linked record or attempt is not
	// evidence that this platform account used the title. Current drafts and
	// visible posts are checked by the separate, bound-account list walk.
	return toutiaoPreSubmitResult("clear", "clear", 0, 0)
}
