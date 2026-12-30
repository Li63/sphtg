package selfmedia

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"go.uber.org/zap"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
)

var ErrUnknownVerificationRejected = errors.New("unknown verification evidence rejected")

var ErrUnknownVerificationUnsupported = errors.New("unknown read-only verification unsupported")

// ErrUnknownVerificationSessionUncertain means the verifier transport was
// handed a request but returned no response. The read-only browser may still be
// alive, so its account lease must remain fail-closed until operational review.
var ErrUnknownVerificationSessionUncertain = errors.New("unknown read-only verification session may still be running")

const (
	unknownVerificationBeforeWindow = 5 * time.Minute
	unknownVerificationAfterWindow  = 2 * time.Hour
	unknownVerificationTimeout      = 150 * time.Second
	unknownVerificationBatchSize    = 5
	unknownVerificationScanSize     = 100
)

// UnknownReadOnlyVerificationRequest is the complete, immutable scope a
// platform verifier may inspect. Implementations must only open/read the
// platform's content-management listing (or an equivalent read-only API): they
// must not open an editor, create/save a draft, click publish, or retry a
// submission. Candidates must include every row in the requested time window;
// truncating an ambiguous result to one row violates this contract.
type UnknownReadOnlyVerificationRequest struct {
	TenantID     int64
	RecordID     int64
	PlatformCode string
	Account      platform.Account
	// ExpectedAccountSubjectHash binds the browser session to the stable
	// third-party account identity captured at login. Legacy accounts require
	// separately observed current-session identity and an exhaustive listing.
	ExpectedAccountSubjectHash string
	Title                      string
	WindowStart                time.Time
	WindowEnd                  time.Time
	CheckpointAt               time.Time
	ProxyURL                   string
}

// UnknownReadOnlyCandidate is one platform row observed without mutating it.
// AccountID and PlatformCode bind the observation to the exact local account
// session and adapter. PlatformPostID and PlatformPublishedAt must be values
// read from the row itself, never generated from the observation clock.
type UnknownReadOnlyCandidate struct {
	PlatformCode string
	AccountID    int64
	// AccountSubjectHash must be derived from the account identity observed on
	// the management page/API, not copied blindly from the request.
	AccountSubjectHash  string
	Title               string
	PlatformPostID      string
	PublishedURL        string
	PlatformPublishedAt time.Time
	ListingState        string
}

// UnknownReadOnlyVerificationResult proves that the verifier exhausted every
// management-list/API page needed to cover the requested window.  The zero
// value is deliberately incomplete, so an adapter cannot accidentally turn a
// truncated first page containing one row into a false unique match.
type UnknownReadOnlyVerificationResult struct {
	Candidates             []UnknownReadOnlyCandidate
	CoveredStart           time.Time
	CoveredEnd             time.Time
	PagesScanned           int
	Complete               bool
	ListingExhaustive      bool
	CurrentAccountVerified bool
}

// UnknownReadOnlyVerifier is deliberately narrower than platform.Publisher:
// there is no Publish/Edit/Retry method available to reconciliation code.
// Unsupported platforms must return false from Supports (or the sentinel from
// VerifyUnknown); both paths leave the record untouched.
type UnknownReadOnlyVerifier interface {
	Supports(platformCode string) bool
	VerifyUnknown(context.Context, UnknownReadOnlyVerificationRequest) (UnknownReadOnlyVerificationResult, error)
}

func completeUnknownVerificationWindow(request UnknownReadOnlyVerificationRequest, result UnknownReadOnlyVerificationResult) bool {
	return result.Complete && result.PagesScanned >= 1 && (result.ListingExhaustive ||
		!result.CoveredStart.After(request.WindowStart) &&
			!result.CoveredEnd.Before(request.WindowEnd))
}

type unknownReconcileOutcome string

// Stored in publish_records.extra so a restart preserves the next read-only
// check and the portal can explain why a protected record still needs review.
type unknownVerificationProgress struct {
	Stage            string     `json:"stage"`
	Reason           string     `json:"reason"`
	VerifierRevision string     `json:"verifier_revision,omitempty"`
	FailureSubstage  string     `json:"failure_substage,omitempty"`
	PagesScanned     int        `json:"pages_scanned,omitempty"`
	RowCountObserved int        `json:"row_count_observed,omitempty"`
	RowCountExpected int        `json:"row_count_expected,omitempty"`
	LastCheckedAt    *time.Time `json:"last_checked_at,omitempty"`
	NextCheckAt      *time.Time `json:"next_check_at,omitempty"`
	Attempts         int        `json:"attempts"`
}

const toutiaoPaginationVerifierRevision = "toutiao-pagination-v9"

// These online rules pinned the account subject on the record before any
// platform write. A later login-state save may clear the account's current
// binding, but it cannot change the subject pinned to the submitted attempt.
func toutiaoRecordSubjectBound(version string) bool {
	switch version {
	case toutiaoEarlierRulesVersion, toutiaoPriorRulesVersion,
		toutiaoFourRulesVersion, toutiaoFiveRulesVersion,
		toutiaoOnlinePageRulesVersion, toutiaoStableCoverRulesVersion:
		return true
	default:
		return false
	}
}

func expectedUnknownSubjectHash(record publish.Record, current string) (string, bool) {
	if record.PlatformCode != "toutiao" || !toutiaoRecordSubjectBound(record.PageRulesVersion) {
		return current, true
	}
	if !toutiaoSubjectHash.MatchString(record.AccountSubjectHash) ||
		(current != "" && current != record.AccountSubjectHash) {
		return "", false
	}
	return record.AccountSubjectHash, true
}

func unknownVerifierRevision(platformCode string) string {
	if platformCode == "toutiao" {
		return toutiaoPaginationVerifierRevision
	}
	return ""
}

func shouldRecheckAfterVerifierUpgrade(record publish.Record, progress unknownVerificationProgress) bool {
	if record.PlatformCode != "toutiao" || progress.Stage == "manual_required" ||
		progress.VerifierRevision == toutiaoPaginationVerifierRevision {
		return false
	}
	if progress.FailureSubstage == "identity_unverified" &&
		toutiaoRecordSubjectBound(record.PageRulesVersion) &&
		toutiaoSubjectHash.MatchString(record.AccountSubjectHash) {
		return true
	}
	if progress.VerifierRevision == "toutiao-pagination-v4" {
		return false
	}
	switch progress.FailureSubstage {
	case "pagination_incomplete", "pagination_rows_incomplete",
		"pagination_rows_initial_incomplete", "pagination_rows_recheck_changed",
		"pagination_turn_unverified", "page_unavailable",
		"row_unverified", "row_kind_unverified",
		"article_state_unverified", "article_state_multiple",
		"same_title_reviewing_ambiguous":
		return true
	default:
		return false
	}
}

const (
	unknownReconcileConfirmed   unknownReconcileOutcome = "confirmed"
	unknownReconcileNoMatch     unknownReconcileOutcome = "no_match"
	unknownReconcileAmbiguous   unknownReconcileOutcome = "ambiguous"
	unknownReconcileUnsupported unknownReconcileOutcome = "unsupported"
	unknownReconcileBusy        unknownReconcileOutcome = "account_busy"
	unknownReconcileError       unknownReconcileOutcome = "verification_error"
)

type unknownVerificationDiagnostic struct {
	substage         string
	pagesScanned     int
	rowCountObserved int
	rowCountExpected int
}

func boundedUnknownPagesScanned(value int) int {
	if value < 0 || value > 50 {
		return 0
	}
	return value
}

func boundedUnknownRowCount(value, maximum int) int {
	if value < 0 || value > maximum {
		return 0
	}
	return value
}

// Only these content-free read-only list categories may be stored.
func boundedUnknownVerificationSubstage(value string) string {
	switch value {
	case "identity_unverified", "filter_unverified", "pagination_incomplete",
		"page_changed", "duplicate_row", "duplicate_title", "wrong_route",
		"page_unavailable", "row_unverified", "extractor_unavailable",
		"verification_timeout",
		"pagination_total_unverified", "pagination_window_unverified",
		"pagination_arrows_unverified", "pagination_rows_incomplete",
		"pagination_turn_unverified", "pagination_final_count_mismatch",
		"pagination_rows_initial_incomplete", "pagination_rows_recheck_changed":
		return value
	case "list_children_unclassified", "row_kind_unverified",
		"row_kind_missing", "row_kind_missing_empty",
		"row_kind_missing_loading", "row_kind_missing_item_link",
		"row_kind_missing_video", "row_kind_missing_other",
		"row_kind_multiple", "micro_props_unverified",
		"micro_props_missing", "micro_props_id_format",
		"micro_props_id_mismatch", "micro_props_title_empty",
		"micro_props_title_long", "micro_props_time_invalid",
		"micro_props_status_invalid",
		"article_row_unverified", "article_title_unverified",
		"article_time_unverified", "article_state_unverified",
		"article_state_missing", "article_state_multiple",
		"article_state_unknown",
		"article_link_unverified", "micro_row_unverified",
		"same_title_micro_ambiguous", "same_title_reviewing_ambiguous",
		"same_title_non_success_ambiguous", "same_title_published_time_unverified":
		return value
	default:
		return ""
	}
}

// UnknownVerificationEvidence is produced by a platform-specific, read-only content-list lookup.
// UniqueMatches must describe all qualifying rows. A legacy inference without
// platform time or post ID additionally requires exhaustive listing evidence.
// The verifier must not click publish/edit.
type UnknownVerificationEvidence struct {
	PlatformCode       string
	AccountID          int64
	AccountSubjectHash string
	Title              string
	PlatformPostID     string
	PublishedURL       string
	// PlatformPublishedAt must come from the matched platform row itself, not
	// from the local query/observation clock.
	PlatformPublishedAt    time.Time
	VerifiedAt             time.Time
	UniqueMatches          int
	Method                 string
	ListingExhaustive      bool
	CurrentAccountVerified bool
}

const (
	verificationMethodExact  = "read_only_exact"
	verificationMethodUnique = "read_only_unique"
	verificationMethodLegacy = "legacy_inferred"
)

func normalizeVerificationTitle(value string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(value)), " ")
}

func submittedTitleEvidence(record publish.Record) (string, bool) {
	// The checkpoint title is derived from the task input without reading the
	// editor. A human may have changed the title, so it cannot identify a post.
	if record.ManualInterventionAt != nil {
		return "", false
	}
	var extra recordExtra
	if json.Unmarshal(record.Extra, &extra) != nil ||
		!validPublishEvidenceDigest(extra.CheckpointSnapshotDigest) {
		return "", false
	}
	title := strings.TrimSpace(extra.SubmittedTitle)
	return title, title != ""
}

// verificationTitleForRecord prefers the immutable checkpoint title. Older
// online rows may lack that snapshot; their title can only support an
// explicitly labelled legacy inference after exhaustive listing review.
func (s *Service) verificationTitleForRecord(record publish.Record) (string, bool) {
	if title, ok := submittedTitleEvidence(record); ok {
		return title, true
	}
	if record.ExecutionChannel != publish.ExecutionOnline || record.ManualInterventionAt != nil {
		return "", false
	}
	var extra recordExtra
	if json.Unmarshal(record.Extra, &extra) == nil && strings.TrimSpace(extra.SubmittedTitle) != "" {
		return strings.TrimSpace(extra.SubmittedTitle), false
	}
	if s.articles == nil {
		return "", false
	}
	article, err := s.articles.Get(record.TenantID, record.ArticleID)
	if err != nil || article == nil {
		return "", false
	}
	return strings.TrimSpace(article.Title), false
}

func stableVerificationPostID(value string) bool {
	value = strings.TrimSpace(value)
	if len(value) < 3 || len(value) > 120 || strings.ContainsAny(value, "\r\n\t ") {
		return false
	}
	switch strings.ToLower(value) {
	case "published", "unknown", "success", "succeeded", "ok", "true", "false", "none", "null":
		return false
	}
	for _, r := range value {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

var verifiedPublishedURLDomains = map[string][]string{
	"baijiahao":      {"baidu.com"},
	"bilibili":       {"bilibili.com"},
	"csdn":           {"csdn.net"},
	"douyin":         {"douyin.com"},
	"douyin_article": {"douyin.com"},
	"eastmoney":      {"eastmoney.com"},
	"jianshu":        {"jianshu.com"},
	"lieju":          {"lieju.com"},
	"netease":        {"163.com"},
	"qiehao":         {"qq.com"},
	"smzdm":          {"smzdm.com"},
	"sohu":           {"sohu.com"},
	"taojianghu":     {"taobao.com"},
	"topnews":        {"dingxinwen.cn", "dingxinwen.com"},
	"toutiao":        {"toutiao.com"},
	"weixin_mp":      {"qq.com"},
	"xiaohongshu":    {"xiaohongshu.com"},
	"yidian":         {"yidianzixun.com", "yidianzixun.cn"},
	"tonghuashun":    {"10jqka.com.cn"},
	"zhihu":          {"zhihu.com"},
}

func hostMatchesVerifiedDomain(host string, allowed []string) bool {
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	for _, domain := range allowed {
		domain = strings.ToLower(strings.TrimSpace(domain))
		if host == domain || strings.HasSuffix(host, "."+domain) {
			return true
		}
	}
	return false
}

func safeVerifiedPublishedURL(platformCode, value string) bool {
	value = strings.TrimSpace(value)
	if value == "" {
		return true
	}
	if len(value) > 500 {
		return false
	}
	u, err := url.Parse(value)
	if err != nil || u.Host == "" || u.User != nil {
		return false
	}
	if u.Scheme != "https" || u.Port() != "" {
		return false
	}
	allowed := verifiedPublishedURLDomains[strings.TrimSpace(platformCode)]
	return len(allowed) > 0 && hostMatchesVerifiedDomain(u.Hostname(), allowed)
}

func validateUnknownVerificationEvidence(
	record publish.Record,
	articleTitle string,
	evidence UnknownVerificationEvidence,
) error {
	if record.FinalSubmitStartedAt == nil {
		return fmt.Errorf("%w: record has no final-submit checkpoint", ErrUnknownVerificationRejected)
	}
	if record.Status != publish.StatusUnknown &&
		!(record.Status == publish.StatusFailed && (record.ErrorCode == "unknown" || record.ErrorCode == "submit_result_unknown")) {
		return fmt.Errorf("%w: record is not unknown", ErrUnknownVerificationRejected)
	}
	if evidence.UniqueMatches != 1 {
		return fmt.Errorf("%w: match count must be exactly one", ErrUnknownVerificationRejected)
	}
	if evidence.AccountID != record.AccountID || strings.TrimSpace(evidence.PlatformCode) != record.PlatformCode {
		return fmt.Errorf("%w: account or platform mismatch", ErrUnknownVerificationRejected)
	}
	if record.PlatformCode == "toutiao" && toutiaoRecordSubjectBound(record.PageRulesVersion) &&
		(!toutiaoSubjectHash.MatchString(record.AccountSubjectHash) || evidence.AccountSubjectHash != record.AccountSubjectHash) {
		return fmt.Errorf("%w: historical account subject mismatch", ErrUnknownVerificationRejected)
	}
	if normalizeVerificationTitle(evidence.Title) == "" ||
		normalizeVerificationTitle(evidence.Title) != normalizeVerificationTitle(articleTitle) {
		return fmt.Errorf("%w: title mismatch", ErrUnknownVerificationRejected)
	}
	postID := strings.TrimSpace(evidence.PlatformPostID)
	method := strings.TrimSpace(evidence.Method)
	switch method {
	case "", verificationMethodExact:
		if !stableVerificationPostID(postID) {
			return fmt.Errorf("%w: stable platform post id required", ErrUnknownVerificationRejected)
		}
	case verificationMethodUnique:
		if !evidence.ListingExhaustive || (postID != "" && !stableVerificationPostID(postID)) {
			return fmt.Errorf("%w: exhaustive listing required", ErrUnknownVerificationRejected)
		}
	case verificationMethodLegacy:
		if record.ExecutionChannel != publish.ExecutionOnline || !evidence.ListingExhaustive ||
			!evidence.CurrentAccountVerified ||
			(postID != "" && !stableVerificationPostID(postID)) {
			return fmt.Errorf("%w: legacy inference requires exhaustive online listing", ErrUnknownVerificationRejected)
		}
	default:
		return fmt.Errorf("%w: unknown verification method", ErrUnknownVerificationRejected)
	}
	if !safeVerifiedPublishedURL(record.PlatformCode, evidence.PublishedURL) {
		return fmt.Errorf("%w: published url is invalid", ErrUnknownVerificationRejected)
	}
	if evidence.PlatformPublishedAt.IsZero() {
		if method != verificationMethodLegacy {
			return fmt.Errorf("%w: platform post time required", ErrUnknownVerificationRejected)
		}
	} else if evidence.PlatformPublishedAt.Before(record.FinalSubmitStartedAt.Add(-unknownVerificationBeforeWindow)) ||
		evidence.PlatformPublishedAt.After(record.FinalSubmitStartedAt.Add(unknownVerificationAfterWindow)) {
		return fmt.Errorf("%w: platform post time outside checkpoint window", ErrUnknownVerificationRejected)
	}
	if evidence.VerifiedAt.IsZero() || (!evidence.PlatformPublishedAt.IsZero() && evidence.VerifiedAt.Before(evidence.PlatformPublishedAt)) {
		return fmt.Errorf("%w: verifier timestamp is invalid", ErrUnknownVerificationRejected)
	}
	return nil
}

// verificationEvidenceFromCandidates performs the authoritative match in this
// process instead of trusting a remote "found=true" flag. Only candidates that
// independently pass every evidence rule count. More than one qualifying row
// is ambiguity even when the rows share the same post ID.
func verificationEvidenceFromCandidates(
	record publish.Record,
	articleTitle string,
	expectedAccountSubjectHash string,
	candidates []UnknownReadOnlyCandidate,
	verifiedAt time.Time,
) (UnknownVerificationEvidence, unknownReconcileOutcome) {
	return verificationEvidenceFromCandidatesWithPolicy(record, articleTitle, expectedAccountSubjectHash,
		candidates, verifiedAt, false, false, false)
}

func verificationEvidenceFromCandidatesWithPolicy(
	record publish.Record,
	articleTitle string,
	expectedAccountSubjectHash string,
	candidates []UnknownReadOnlyCandidate,
	verifiedAt time.Time,
	listingExhaustive bool,
	legacyTitle bool,
	currentAccountVerified bool,
) (UnknownVerificationEvidence, unknownReconcileOutcome) {
	expectedAccountSubjectHash = strings.TrimSpace(expectedAccountSubjectHash)
	if expectedAccountSubjectHash == "" && !listingExhaustive {
		return UnknownVerificationEvidence{}, unknownReconcileNoMatch
	}
	matches := make([]UnknownVerificationEvidence, 0, 2)
	for _, candidate := range candidates {
		observedHash := strings.TrimSpace(candidate.AccountSubjectHash)
		if observedHash != "" && expectedAccountSubjectHash != "" &&
			!strings.EqualFold(observedHash, expectedAccountSubjectHash) {
			continue
		}
		identityBound := observedHash != "" && expectedAccountSubjectHash != ""
		if !identityBound && !listingExhaustive {
			continue
		}
		state := strings.TrimSpace(candidate.ListingState)
		reviewing := state == "reviewing" && record.PlatformCode == "toutiao"
		if state != "published" && !reviewing {
			continue
		}
		method := verificationMethodExact
		if legacyTitle || !identityBound || candidate.PlatformPublishedAt.IsZero() {
			method = verificationMethodLegacy
		} else if !stableVerificationPostID(candidate.PlatformPostID) {
			method = verificationMethodUnique
		}
		// Toutiao's 审核中 state proves that the platform received this
		// submission, but only when the row retains exact, non-legacy evidence.
		if reviewing && method != verificationMethodExact {
			continue
		}
		if method != verificationMethodExact && !listingExhaustive {
			continue
		}
		if method == verificationMethodLegacy && (record.ExecutionChannel != publish.ExecutionOnline ||
			!currentAccountVerified) {
			continue
		}
		evidence := UnknownVerificationEvidence{
			PlatformCode:           strings.TrimSpace(candidate.PlatformCode),
			AccountID:              candidate.AccountID,
			AccountSubjectHash:     observedHash,
			Title:                  candidate.Title,
			PlatformPostID:         strings.TrimSpace(candidate.PlatformPostID),
			PublishedURL:           strings.TrimSpace(candidate.PublishedURL),
			PlatformPublishedAt:    candidate.PlatformPublishedAt,
			VerifiedAt:             verifiedAt,
			UniqueMatches:          1,
			Method:                 method,
			ListingExhaustive:      listingExhaustive,
			CurrentAccountVerified: currentAccountVerified,
		}
		if validateUnknownVerificationEvidence(record, articleTitle, evidence) == nil {
			matches = append(matches, evidence)
		}
	}
	if len(matches) == 0 {
		return UnknownVerificationEvidence{}, unknownReconcileNoMatch
	}
	if len(matches) != 1 {
		return UnknownVerificationEvidence{}, unknownReconcileAmbiguous
	}
	matches[0].UniqueMatches = len(matches)
	return matches[0], unknownReconcileConfirmed
}

// SetUnknownReadOnlyVerifier installs the intentionally read-only adapter used
// by the background reconciler. Passing nil disables automatic lookup and is
// fail-closed: unknown records remain unknown.
func (s *Service) SetUnknownReadOnlyVerifier(verifier UnknownReadOnlyVerifier) {
	s.unknownReconcileMu.Lock()
	s.unknownVerifier = verifier
	// A newly installed adapter may support platforms the previous adapter did
	// not. Clear only the in-memory pacing state; database records are untouched.
	s.unknownReconcileNext = make(map[int64]time.Time)
	s.unknownReconcileCursorID = 0
	s.unknownReconcileMu.Unlock()
}

func (s *Service) unknownReconcileDue(recordID int64, now time.Time) bool {
	s.unknownReconcileMu.Lock()
	defer s.unknownReconcileMu.Unlock()
	return !s.unknownReconcileNext[recordID].After(now)
}

func (s *Service) unknownReconcileDueRecord(record publish.Record, now time.Time) bool {
	if record.ExecutionChannel == publish.ExecutionOnline || !s.unknownReconcileDue(record.ID, now) {
		return false
	}
	var extra recordExtra
	if json.Unmarshal(record.Extra, &extra) == nil && extra.Verification != nil {
		if extra.Verification.Stage == "manual_required" {
			return false
		}
		if extra.Verification.NextCheckAt != nil && extra.Verification.NextCheckAt.After(now) &&
			!shouldRecheckAfterVerifierUpgrade(record, *extra.Verification) {
			return false
		}
	}
	return true
}

func unknownReconcileDelay(outcome unknownReconcileOutcome) time.Duration {
	switch outcome {
	case unknownReconcileConfirmed:
		return 0
	case unknownReconcileBusy:
		return 2 * time.Minute
	case unknownReconcileError:
		return 5 * time.Minute
	case unknownReconcileNoMatch:
		return 10 * time.Minute
	case unknownReconcileAmbiguous, unknownReconcileUnsupported:
		return 30 * time.Minute
	default:
		return 10 * time.Minute
	}
}

func unknownReconcileRetryDelay(outcome unknownReconcileOutcome, attempts int) time.Duration {
	delay := unknownReconcileDelay(outcome)
	if attempts <= 3 || (outcome != unknownReconcileNoMatch && outcome != unknownReconcileError) {
		return delay
	}
	// A platform may index an accepted article late, and a temporary listing
	// error does not justify handing a protected record to manual review.
	// Continue read-only checks with a bounded backoff; never resubmit here.
	for i := 3; i < attempts && delay < 24*time.Hour; i++ {
		delay *= 2
	}
	if delay > 24*time.Hour {
		return 24 * time.Hour
	}
	return delay
}

func nextUnknownVerificationProgress(
	previous unknownVerificationProgress, outcome unknownReconcileOutcome, now time.Time,
) unknownVerificationProgress {
	previous.Attempts++
	previous.Reason = string(outcome)
	previous.FailureSubstage = ""
	previous.PagesScanned = 0
	previous.RowCountObserved = 0
	previous.RowCountExpected = 0
	previous.LastCheckedAt = &now
	next := now.Add(unknownReconcileRetryDelay(outcome, previous.Attempts))
	previous.NextCheckAt = &next
	previous.Stage = "auto_checking"
	if outcome == unknownReconcileUnsupported {
		previous.Stage = "waiting_for_adapter"
	}
	return previous
}

func (s *Service) paceUnknownReconciliation(recordID int64, outcome unknownReconcileOutcome, now time.Time) {
	delay := unknownReconcileDelay(outcome)
	s.unknownReconcileMu.Lock()
	if delay == 0 {
		delete(s.unknownReconcileNext, recordID)
	} else {
		if s.unknownReconcileNext == nil {
			s.unknownReconcileNext = make(map[int64]time.Time)
		}
		s.unknownReconcileNext[recordID] = now.Add(delay)
	}
	s.unknownReconcileMu.Unlock()
}

func (s *Service) persistUnknownVerificationProgress(recordID int64, outcome unknownReconcileOutcome, diagnostic unknownVerificationDiagnostic, now time.Time) error {
	if outcome == unknownReconcileConfirmed {
		return nil
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		var record publish.Record
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", recordID).First(&record).Error; err != nil {
			return err
		}
		if record.ExecutionChannel == publish.ExecutionOnline || record.FinalSubmitStartedAt == nil || record.PlatformPostID != "" ||
			!(record.Status == publish.StatusUnknown ||
				(record.Status == publish.StatusFailed && (record.ErrorCode == "unknown" || record.ErrorCode == "submit_result_unknown"))) {
			return nil
		}
		var extra map[string]json.RawMessage
		if err := json.Unmarshal(record.Extra, &extra); err != nil {
			return err
		}
		if extra == nil {
			extra = make(map[string]json.RawMessage)
		}
		var progress unknownVerificationProgress
		if previous := extra["verification"]; len(previous) > 0 {
			if err := json.Unmarshal(previous, &progress); err != nil {
				return err
			}
		}
		progress = nextUnknownVerificationProgress(progress, outcome, now)
		progress.VerifierRevision = unknownVerifierRevision(record.PlatformCode)
		if outcome == unknownReconcileError {
			progress.FailureSubstage = boundedUnknownVerificationSubstage(diagnostic.substage)
		}
		progress.PagesScanned = boundedUnknownPagesScanned(diagnostic.pagesScanned)
		if outcome == unknownReconcileError && (progress.FailureSubstage == "pagination_rows_initial_incomplete" ||
			progress.FailureSubstage == "pagination_rows_recheck_changed" ||
			progress.FailureSubstage == "pagination_rows_incomplete") {
			progress.RowCountObserved = boundedUnknownRowCount(diagnostic.rowCountObserved, 11)
			progress.RowCountExpected = boundedUnknownRowCount(diagnostic.rowCountExpected, 10)
		}
		encodedProgress, err := json.Marshal(progress)
		if err != nil {
			return err
		}
		extra["verification"] = encodedProgress
		encodedExtra, err := json.Marshal(extra)
		if err != nil {
			return err
		}
		return tx.Model(&publish.Record{}).Where("id = ? AND status = ?", recordID, record.Status).
			Updates(map[string]any{"extra": encodedExtra, "updated_at": now}).Error
	})
}

// startUnknownReadOnlyReconciliation starts at most one bounded lookup batch.
// It is called by the normal scheduler, but browser/network work runs outside
// that scheduler so publishing dispatch is never stalled by a management page.
func (s *Service) startUnknownReadOnlyReconciliation() {
	s.unknownReconcileMu.Lock()
	if s.unknownVerifier == nil || s.unknownReconcileRunning {
		s.unknownReconcileMu.Unlock()
		return
	}
	verifier := s.unknownVerifier
	s.unknownReconcileRunning = true
	s.unknownReconcileMu.Unlock()

	go func() {
		defer func() {
			s.unknownReconcileMu.Lock()
			s.unknownReconcileRunning = false
			s.unknownReconcileMu.Unlock()
			if recovered := recover(); recovered != nil && s.log != nil {
				// Do not log the recovered value: verifier panics may contain a URL,
				// page text, Cookie, or other platform-controlled data.
				s.log.Error("selfmedia unknown read-only reconciliation panicked")
			}
		}()
		s.reconcileUnknownBatch(s.rootCtx, verifier)
	}()
}

func (s *Service) reconcileUnknownBatch(ctx context.Context, verifier UnknownReadOnlyVerifier) {
	if verifier == nil || ctx == nil || ctx.Err() != nil {
		return
	}
	supported := make([]string, 0, len(AllCodes()))
	for _, platformCode := range AllCodes() {
		if verifier.Supports(platformCode) {
			supported = append(supported, platformCode)
		}
	}
	if len(supported) == 0 {
		return
	}
	// The PyBrowser supervisor starts asynchronously. A failed authenticated
	// read-only readiness probe must not acquire an account lease or advance
	// verification progress; the next scheduler tick can try again.
	if ready, ok := verifier.(interface{ Ready(context.Context) bool }); ok && !ready.Ready(ctx) {
		return
	}
	records, err := s.nextUnknownReconcileScanPage(ctx, supported)
	if err != nil {
		if s.log != nil {
			s.log.Warn("selfmedia unknown read-only reconciliation query failed")
		}
		return
	}
	processed := 0
	for i := range records {
		if ctx.Err() != nil {
			return
		}
		if processed >= unknownVerificationBatchSize {
			return
		}
		now := time.Now()
		if !s.unknownReconcileDueRecord(records[i], now) {
			continue
		}
		processed++
		outcome, diagnostic := s.reconcileUnknownRecordDiagnosed(ctx, verifier, records[i])
		checkedAt := time.Now()
		if err := s.persistUnknownVerificationProgress(records[i].ID, outcome, diagnostic, checkedAt); err != nil && s.log != nil {
			s.log.Warn("selfmedia unknown verification progress save failed", zap.Int64("record_id", records[i].ID))
		}
		s.paceUnknownReconciliation(records[i].ID, outcome, checkedAt)
		if s.log != nil && outcome != unknownReconcileNoMatch && outcome != unknownReconcileUnsupported {
			s.log.Info("selfmedia unknown read-only reconciliation finished",
				zap.Int64("record_id", records[i].ID),
				zap.String("platform", records[i].PlatformCode),
				zap.String("outcome", string(outcome)))
		}
	}
}

// Each batch visits one bounded keyset page. A batch may verify only five rows,
// but the cursor still advances past the scanned page so newer paced rows
// cannot permanently hide older unknowns beyond the first 100. After the
// oldest page, the scan wraps to the newest records.
func (s *Service) nextUnknownReconcileScanPage(ctx context.Context, supported []string) ([]publish.Record, error) {
	s.unknownReconcileMu.Lock()
	cursor := s.unknownReconcileCursorID
	s.unknownReconcileMu.Unlock()
	query := func(beforeID int64) ([]publish.Record, error) {
		var records []publish.Record
		q := s.db.WithContext(ctx).
			Where("execution_channel <> ?", publish.ExecutionOnline).
			Where("platform_code IN ? AND final_submit_started_at IS NOT NULL AND platform_post_id = ''", supported).
			Where("status = ? OR (status = ? AND error_code IN ?)", publish.StatusUnknown,
				publish.StatusFailed, []string{"unknown", "submit_result_unknown"}).
			// Protected browser sessions require explicit recovery and must not
			// occupy a scan slot.
			Where("COALESCE(JSON_UNQUOTE(JSON_EXTRACT(extra, '$.verification.stage')), '') <> ?", "manual_required")
		if beforeID > 0 {
			q = q.Where("id < ?", beforeID)
		}
		err := q.Order("id DESC").Limit(unknownVerificationScanSize).Find(&records).Error
		return records, err
	}
	records, err := query(cursor)
	if err != nil {
		return nil, err
	}
	if len(records) == 0 && cursor > 0 {
		records, err = query(0)
		if err != nil {
			return nil, err
		}
	}
	s.unknownReconcileMu.Lock()
	if len(records) > 0 {
		s.unknownReconcileCursorID = records[len(records)-1].ID
	} else {
		s.unknownReconcileCursorID = 0
	}
	s.unknownReconcileMu.Unlock()
	return records, nil
}

func (s *Service) reconcileUnknownRecord(
	parent context.Context,
	verifier UnknownReadOnlyVerifier,
	record publish.Record,
) unknownReconcileOutcome {
	outcome, _ := s.reconcileUnknownRecordDiagnosed(parent, verifier, record)
	return outcome
}

func (s *Service) reconcileUnknownRecordDiagnosed(
	parent context.Context,
	verifier UnknownReadOnlyVerifier,
	record publish.Record,
) (unknownReconcileOutcome, unknownVerificationDiagnostic) {
	if verifier == nil || !verifier.Supports(record.PlatformCode) {
		return unknownReconcileUnsupported, unknownVerificationDiagnostic{}
	}
	if record.FinalSubmitStartedAt == nil || record.PlatformPostID != "" {
		return unknownReconcileNoMatch, unknownVerificationDiagnostic{}
	}
	submittedTitle, strictTitle := s.verificationTitleForRecord(record)
	if submittedTitle == "" {
		return unknownReconcileNoMatch, unknownVerificationDiagnostic{}
	}

	ctx, cancel := context.WithTimeout(parent, unknownVerificationTimeout)
	defer cancel()
	leaseCtx, finishLease, err := s.acquireAccountBrowserLeaseControlled(ctx, record.TenantID, record.AccountID, "只读核验未知发布结果")
	if err != nil {
		if errors.Is(err, ErrAccountPublishing) {
			return unknownReconcileBusy, unknownVerificationDiagnostic{}
		}
		return unknownReconcileError, unknownVerificationDiagnostic{}
	}
	preserveLease := false
	defer func() { finishLease(preserveLease) }()

	account, bundle, err := s.accounts.GetWithCookiesForPublish(record.TenantID, record.AccountID)
	if err != nil || account.PlatformCode != record.PlatformCode {
		return unknownReconcileError, unknownVerificationDiagnostic{}
	}
	if strings.TrimSpace(account.PlatformSubjectHash) == "" && record.ExecutionChannel != publish.ExecutionOnline {
		return unknownReconcileNoMatch, unknownVerificationDiagnostic{}
	}
	expectedSubjectHash, subjectOK := expectedUnknownSubjectHash(record, account.PlatformSubjectHash)
	if !subjectOK {
		return unknownReconcileNoMatch, unknownVerificationDiagnostic{substage: "identity_unverified"}
	}
	proxyURL, err := s.proxyURLForAccount(record.TenantID, record.AccountID, record.PlatformCode)
	if err != nil {
		return unknownReconcileError, unknownVerificationDiagnostic{}
	}
	paccount := toPlatformAccount(account, bundle)
	if paccount == nil {
		return unknownReconcileError, unknownVerificationDiagnostic{}
	}
	paccount.PlatformSubjectHash = expectedSubjectHash
	request := UnknownReadOnlyVerificationRequest{
		TenantID: record.TenantID, RecordID: record.ID, PlatformCode: record.PlatformCode,
		Account: *paccount, ExpectedAccountSubjectHash: expectedSubjectHash,
		Title: submittedTitle, CheckpointAt: *record.FinalSubmitStartedAt,
		WindowStart: record.FinalSubmitStartedAt.Add(-unknownVerificationBeforeWindow),
		WindowEnd:   record.FinalSubmitStartedAt.Add(unknownVerificationAfterWindow),
		ProxyURL:    proxyURL,
	}
	verification, err := verifier.VerifyUnknown(leaseCtx, request)
	if err != nil {
		if errors.Is(err, ErrUnknownVerificationSessionUncertain) {
			preserveLease = true
		}
		if errors.Is(err, ErrUnknownVerificationUnsupported) {
			return unknownReconcileUnsupported, unknownVerificationDiagnostic{}
		}
		var diagnosed *unknownVerificationSubstageError
		if errors.As(err, &diagnosed) {
			return unknownReconcileError, unknownVerificationDiagnostic{
				substage:         boundedUnknownVerificationSubstage(diagnosed.substage),
				pagesScanned:     boundedUnknownPagesScanned(diagnosed.pagesScanned),
				rowCountObserved: boundedUnknownRowCount(diagnosed.rowCountObserved, 11),
				rowCountExpected: boundedUnknownRowCount(diagnosed.rowCountExpected, 10),
			}
		}
		return unknownReconcileError, unknownVerificationDiagnostic{}
	}
	if !completeUnknownVerificationWindow(request, verification) {
		return unknownReconcileAmbiguous, unknownVerificationDiagnostic{pagesScanned: boundedUnknownPagesScanned(verification.PagesScanned)}
	}
	evidence, outcome := verificationEvidenceFromCandidatesWithPolicy(record, submittedTitle,
		expectedSubjectHash, verification.Candidates, time.Now(),
		verification.ListingExhaustive, !strictTitle, verification.CurrentAccountVerified)
	if outcome != unknownReconcileConfirmed {
		return outcome, unknownVerificationDiagnostic{pagesScanned: boundedUnknownPagesScanned(verification.PagesScanned)}
	}
	if err := s.ReconcileUnknownFromReadOnlyVerification(record.TenantID, record.ID, evidence); err != nil {
		return unknownReconcileError, unknownVerificationDiagnostic{}
	}
	return unknownReconcileConfirmed, unknownVerificationDiagnostic{}
}

// ReconcileUnknownFromReadOnlyVerification is the only generic unknown→success path.
// It accepts evidence from a read-only platform content-list lookup and performs a locked,
// compare-and-swap update. Ambiguous/mismatched evidence leaves the record untouched.
func (s *Service) ReconcileUnknownFromReadOnlyVerification(
	tenantID, recordID int64,
	evidence UnknownVerificationEvidence,
) error {
	var articleID int64
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var record publish.Record
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND tenant_id = ?", recordID, tenantID).
			First(&record).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		var evidenceMeta map[string]json.RawMessage
		if err := json.Unmarshal(record.Extra, &evidenceMeta); err != nil {
			return err
		}
		if _, revoked := evidenceMeta["verification_revocation"]; revoked {
			return fmt.Errorf("%w: prior automatic confirmation was revoked", ErrUnknownVerificationRejected)
		}
		submittedTitle, strictTitle := s.verificationTitleForRecord(record)
		if submittedTitle == "" || (!strictTitle && evidence.Method != verificationMethodLegacy) {
			return fmt.Errorf("%w: submitted-title evidence missing", ErrUnknownVerificationRejected)
		}
		if err := validateUnknownVerificationEvidence(record, submittedTitle, evidence); err != nil {
			return err
		}

		postID := strings.TrimSpace(evidence.PlatformPostID)
		var duplicate int64
		if postID != "" {
			if err := tx.Model(&publish.Record{}).
				Where("tenant_id = ? AND platform_code = ? AND account_id = ? AND platform_post_id = ? AND id <> ?",
					tenantID, record.PlatformCode, record.AccountID, postID, record.ID).
				Count(&duplicate).Error; err != nil {
				return err
			}
			if duplicate != 0 {
				return fmt.Errorf("%w: platform post id is not unique", ErrUnknownVerificationRejected)
			}
		}

		now := time.Now()
		var extra recordExtra
		if err := json.Unmarshal(record.Extra, &extra); err != nil {
			return err
		}
		extra.VerificationMethod = evidence.Method
		if extra.VerificationMethod == "" {
			extra.VerificationMethod = verificationMethodExact
		}
		extra.VerificationConfirmedAt = &now
		if extra.Verification == nil {
			extra.Verification = &unknownVerificationProgress{}
		}
		extra.Verification.Stage = "confirmed"
		extra.Verification.Reason = extra.VerificationMethod
		extra.Verification.LastCheckedAt = &now
		extra.Verification.NextCheckAt = nil
		extra.Verification.Attempts++
		extraJSON, err := json.Marshal(extra)
		if err != nil {
			return err
		}
		updates := map[string]any{
			"status": publish.StatusSuccess, "platform_post_id": postID,
			"published_url": strings.TrimSpace(evidence.PublishedURL),
			"error_code":    "", "error_message": "", "current_step": "只读核验确认发布成功",
			"extra": extraJSON, "updated_at": now,
		}
		if !evidence.PlatformPublishedAt.IsZero() {
			updates["published_at"] = evidence.PlatformPublishedAt
		}
		result := tx.Model(&publish.Record{}).
			Where("id = ? AND tenant_id = ? AND article_id = ? AND platform_code = ? AND account_id = ?",
				record.ID, tenantID, record.ArticleID, record.PlatformCode, record.AccountID).
			Where("final_submit_started_at IS NOT NULL AND platform_post_id = ''").
			Where("status = ? OR (status = ? AND error_code IN ?)", publish.StatusUnknown,
				publish.StatusFailed, []string{"unknown", "submit_result_unknown"}).
			Updates(updates)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return fmt.Errorf("%w: record changed during reconciliation", ErrUnknownVerificationRejected)
		}
		articleID = record.ArticleID
		return nil
	})
	if err != nil {
		return err
	}
	if articleID != 0 {
		return s.articles.MarkPublished(tenantID, articleID)
	}
	return nil
}
