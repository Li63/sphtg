package selfmedia

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
)

func TestSubmittedTitleEvidenceUsesCheckpointSnapshotNotMutableArticle(t *testing.T) {
	raw, err := json.Marshal(recordExtra{
		SubmittedTitle:           "实际提交标题",
		CheckpointSnapshotDigest: testSnapshotDigest,
	})
	if err != nil {
		t.Fatal(err)
	}
	title, ok := submittedTitleEvidence(publish.Record{Extra: raw})
	if !ok || title != "实际提交标题" {
		t.Fatalf("submitted title evidence = %q, %v", title, ok)
	}
	intervention := time.Now()
	if _, ok := submittedTitleEvidence(publish.Record{Extra: raw, ManualInterventionAt: &intervention}); ok {
		t.Fatal("task title cannot identify a post after manual intervention")
	}
	legacy, _ := json.Marshal(recordExtra{SubmittedTitle: "后来修改的标题"})
	if _, ok := submittedTitleEvidence(publish.Record{Extra: legacy}); ok {
		t.Fatal("legacy record without immutable checkpoint digest must stay unknown")
	}
}

func TestOnlineRecordsNeverReenterAutomaticVerification(t *testing.T) {
	svc := &Service{}
	for _, status := range []string{publish.StatusUnknown, publish.StatusFailed} {
		record := publish.Record{ID: 1, ExecutionChannel: publish.ExecutionOnline, Status: status,
			ErrorCode: "submit_result_unknown", Extra: json.RawMessage(`{"verification":{"stage":"auto_checking"}}`)}
		if svc.unknownReconcileDueRecord(record, time.Now()) {
			t.Fatalf("online %s selected for verification", status)
		}
	}
}

func TestToutiaoPaginationVerifierUpgradeRechecksOnceWithoutSubmitting(t *testing.T) {
	now := time.Date(2026, 12, 5, 13, 0, 0, 0, time.Local)
	future := now.Add(2 * time.Hour)
	tests := []struct {
		name     string
		platform string
		progress unknownVerificationProgress
		wantDue  bool
	}{
		{"old pagination failure", "toutiao", unknownVerificationProgress{Stage: "auto_checking", FailureSubstage: "pagination_incomplete", NextCheckAt: &future}, true},
		{"current pagination failure", "toutiao", unknownVerificationProgress{Stage: "auto_checking", FailureSubstage: "pagination_incomplete", VerifierRevision: toutiaoPaginationVerifierRevision, NextCheckAt: &future}, false},
		{"old mixed-page failure", "toutiao", unknownVerificationProgress{Stage: "auto_checking", FailureSubstage: "pagination_rows_incomplete", VerifierRevision: "toutiao-pagination-v2", NextCheckAt: &future}, true},
		{"current mixed-page failure", "toutiao", unknownVerificationProgress{Stage: "auto_checking", FailureSubstage: "pagination_rows_incomplete", VerifierRevision: toutiaoPaginationVerifierRevision, NextCheckAt: &future}, false},
		{"changed mixed-page readback", "toutiao", unknownVerificationProgress{Stage: "auto_checking", FailureSubstage: "pagination_rows_recheck_changed", VerifierRevision: "toutiao-pagination-v2", NextCheckAt: &future}, true},
		{"old unverified row", "toutiao", unknownVerificationProgress{Stage: "auto_checking", FailureSubstage: "row_unverified", VerifierRevision: "toutiao-pagination-v3", NextCheckAt: &future}, true},
		{"v5 unverified row needs bounded diagnosis", "toutiao", unknownVerificationProgress{Stage: "auto_checking", FailureSubstage: "row_unverified", VerifierRevision: "toutiao-pagination-v5", NextCheckAt: &future}, true},
		{"v6 row kind needs bounded diagnosis", "toutiao", unknownVerificationProgress{Stage: "auto_checking", FailureSubstage: "row_kind_unverified", VerifierRevision: "toutiao-pagination-v6", NextCheckAt: &future}, true},
		{"v7 multi-tag article state rechecks once", "toutiao", unknownVerificationProgress{Stage: "auto_checking", FailureSubstage: "article_state_multiple", VerifierRevision: "toutiao-pagination-v7", NextCheckAt: &future}, true},
		{"v7 legacy article state rechecks once", "toutiao", unknownVerificationProgress{Stage: "auto_checking", FailureSubstage: "article_state_unverified", VerifierRevision: "toutiao-pagination-v7", NextCheckAt: &future}, true},
		{"v7 page unavailable rechecks once", "toutiao", unknownVerificationProgress{Stage: "auto_checking", FailureSubstage: "page_unavailable", VerifierRevision: "toutiao-pagination-v7", NextCheckAt: &future}, true},
		{"v7 pagination turn rechecks once", "toutiao", unknownVerificationProgress{Stage: "auto_checking", FailureSubstage: "pagination_turn_unverified", VerifierRevision: "toutiao-pagination-v7", NextCheckAt: &future}, true},
		{"v8 reviewing result rechecks once", "toutiao", unknownVerificationProgress{Stage: "auto_checking", FailureSubstage: "same_title_reviewing_ambiguous", VerifierRevision: "toutiao-pagination-v8", NextCheckAt: &future}, true},
		{"current multi-tag article state waits backoff", "toutiao", unknownVerificationProgress{Stage: "auto_checking", FailureSubstage: "article_state_multiple", VerifierRevision: toutiaoPaginationVerifierRevision, NextCheckAt: &future}, false},
		{"current page unavailable waits backoff", "toutiao", unknownVerificationProgress{Stage: "auto_checking", FailureSubstage: "page_unavailable", VerifierRevision: toutiaoPaginationVerifierRevision, NextCheckAt: &future}, false},
		{"unversioned unverified row", "toutiao", unknownVerificationProgress{Stage: "auto_checking", FailureSubstage: "row_unverified", NextCheckAt: &future}, true},
		{"current unverified row", "toutiao", unknownVerificationProgress{Stage: "auto_checking", FailureSubstage: "row_unverified", VerifierRevision: toutiaoPaginationVerifierRevision, NextCheckAt: &future}, false},
		{"other failure", "toutiao", unknownVerificationProgress{Stage: "auto_checking", FailureSubstage: "account_busy", NextCheckAt: &future}, false},
		{"other platform", "sohu", unknownVerificationProgress{Stage: "auto_checking", FailureSubstage: "row_unverified", NextCheckAt: &future}, false},
		{"guarded", "toutiao", unknownVerificationProgress{Stage: "manual_required", FailureSubstage: "row_unverified", VerifierRevision: "toutiao-pagination-v3", NextCheckAt: &future}, false},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			extra, err := json.Marshal(recordExtra{Verification: &tt.progress})
			if err != nil {
				t.Fatal(err)
			}
			record := publish.Record{ID: int64(i + 1), PlatformCode: tt.platform, Extra: extra}
			svc := &Service{}
			if got := svc.unknownReconcileDueRecord(record, now); got != tt.wantDue {
				t.Fatalf("due=%v, want=%v", got, tt.wantDue)
			}
			if tt.wantDue {
				svc.unknownReconcileNext = map[int64]time.Time{record.ID: now.Add(5 * time.Minute)}
				if svc.unknownReconcileDueRecord(record, now) {
					t.Fatal("in-memory pacing must bound a failed progress write")
				}
			}
		})
	}
	if toutiaoPaginationVerifierRevision != "toutiao-pagination-v9" {
		t.Fatalf("unexpected Toutiao verifier revision=%q", toutiaoPaginationVerifierRevision)
	}
	if got := unknownVerifierRevision("toutiao"); got != toutiaoPaginationVerifierRevision {
		t.Fatalf("persisted revision=%q", got)
	}
}

func TestToutiaoLegacyBoundSubjectSurvivesLaterEmptyAccountBinding(t *testing.T) {
	bound := strings.Repeat("a", 64)
	other := strings.Repeat("b", 64)
	tests := []struct {
		name     string
		version  string
		recorded string
		current  string
		want     string
		ok       bool
	}{
		{"old bound version", toutiaoEarlierRulesVersion, bound, "", bound, true},
		{"later bound version", toutiaoFourRulesVersion, bound, "", bound, true},
		{"matching current account", toutiaoEarlierRulesVersion, bound, bound, bound, true},
		{"different current account", toutiaoEarlierRulesVersion, bound, other, "", false},
		{"missing historical binding", toutiaoEarlierRulesVersion, "", "", "", false},
		{"invalid historical binding", toutiaoEarlierRulesVersion, "invalid", "", "", false},
		{"older unbound version", toutiaoIntermediateRulesVersion, bound, "", "", true},
		{"other platform unchanged", "", bound, other, other, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			platform := "toutiao"
			if tt.name == "other platform unchanged" {
				platform = "sohu"
			}
			got, ok := expectedUnknownSubjectHash(publish.Record{
				PlatformCode: platform, PageRulesVersion: tt.version, AccountSubjectHash: tt.recorded,
			}, tt.current)
			if got != tt.want || ok != tt.ok {
				t.Fatalf("subject=%q ok=%v, want %q/%v", got, ok, tt.want, tt.ok)
			}
		})
	}
}

func TestToutiaoLegacyIdentityFailureRechecksOnceAtVersionUpgrade(t *testing.T) {
	bound := strings.Repeat("a", 64)
	for _, tt := range []struct {
		name     string
		version  string
		recorded string
		failure  string
		revision string
		want     bool
	}{
		{"legacy identity", toutiaoEarlierRulesVersion, bound, "identity_unverified", "toutiao-pagination-v4", true},
		{"already rechecked", toutiaoEarlierRulesVersion, bound, "identity_unverified", toutiaoPaginationVerifierRevision, false},
		{"legacy row v4 unchanged", toutiaoEarlierRulesVersion, bound, "row_unverified", "toutiao-pagination-v4", false},
		{"unbound identity", toutiaoIntermediateRulesVersion, bound, "identity_unverified", "toutiao-pagination-v4", false},
		{"invalid recorded hash", toutiaoEarlierRulesVersion, "invalid", "identity_unverified", "toutiao-pagination-v4", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			record := publish.Record{PlatformCode: "toutiao", PageRulesVersion: tt.version, AccountSubjectHash: tt.recorded}
			progress := unknownVerificationProgress{Stage: "auto_checking", FailureSubstage: tt.failure, VerifierRevision: tt.revision}
			if got := shouldRecheckAfterVerifierUpgrade(record, progress); got != tt.want {
				t.Fatalf("recheck=%v, want %v", got, tt.want)
			}
		})
	}
}

func TestToutiaoLegacyVerificationEvidenceRequiresPinnedSubject(t *testing.T) {
	checkpoint := time.Date(2026, 12, 5, 6, 0, 0, 0, time.Local)
	bound := strings.Repeat("a", 64)
	record := publish.Record{
		AccountID: 7, PlatformCode: "toutiao", PageRulesVersion: toutiaoEarlierRulesVersion,
		AccountSubjectHash: bound, Status: publish.StatusUnknown, FinalSubmitStartedAt: &checkpoint,
	}
	evidence := UnknownVerificationEvidence{
		PlatformCode: "toutiao", AccountID: 7, AccountSubjectHash: bound,
		Title: "测试文章", PlatformPostID: "post-123", UniqueMatches: 1,
		PlatformPublishedAt: checkpoint.Add(time.Minute), VerifiedAt: checkpoint.Add(2 * time.Minute),
	}
	if err := validateUnknownVerificationEvidence(record, "测试文章", evidence); err != nil {
		t.Fatalf("matching pinned subject rejected: %v", err)
	}
	evidence.AccountSubjectHash = strings.Repeat("b", 64)
	if err := validateUnknownVerificationEvidence(record, "测试文章", evidence); !errors.Is(err, ErrUnknownVerificationRejected) {
		t.Fatalf("different page subject accepted: %v", err)
	}
}

func TestUncertainReadOnlyResultsKeepCheckingWithoutAnotherSubmit(t *testing.T) {
	now := time.Date(2026, 12, 5, 9, 0, 0, 0, time.Local)
	for _, outcome := range []unknownReconcileOutcome{
		unknownReconcileNoMatch, unknownReconcileAmbiguous,
		unknownReconcileError, unknownReconcileUnsupported,
	} {
		progress := unknownVerificationProgress{}
		for attempt := 1; attempt <= 6; attempt++ {
			progress = nextUnknownVerificationProgress(progress, outcome, now)
			wantStage := "auto_checking"
			if outcome == unknownReconcileUnsupported {
				wantStage = "waiting_for_adapter"
			}
			if progress.Stage != wantStage || progress.NextCheckAt == nil || !progress.NextCheckAt.After(now) {
				t.Fatalf("outcome=%s attempt=%d progress=%+v", outcome, attempt, progress)
			}
		}
	}
	if delay := unknownReconcileRetryDelay(unknownReconcileNoMatch, 100); delay != 24*time.Hour {
		t.Fatalf("read-only retry delay=%s, want 24h cap", delay)
	}
}

func TestValidateUnknownVerificationEvidenceRequiresUniqueExactMatch(t *testing.T) {
	checkpoint := time.Date(2026, 10, 11, 17, 40, 0, 0, time.Local)
	record := publish.Record{
		AccountID: 7, PlatformCode: "toutiao", Status: publish.StatusUnknown,
		FinalSubmitStartedAt: &checkpoint,
	}
	valid := UnknownVerificationEvidence{
		PlatformCode: "toutiao", AccountID: 7, Title: "测试 文章", PlatformPostID: "post-123",
		PlatformPublishedAt: checkpoint.Add(time.Minute), VerifiedAt: checkpoint.Add(10 * time.Minute), UniqueMatches: 1,
	}
	if err := validateUnknownVerificationEvidence(record, " 测试\n文章 ", valid); err != nil {
		t.Fatalf("valid evidence rejected: %v", err)
	}

	cases := map[string]UnknownVerificationEvidence{
		"ambiguous":      func() UnknownVerificationEvidence { v := valid; v.UniqueMatches = 2; return v }(),
		"wrong account":  func() UnknownVerificationEvidence { v := valid; v.AccountID++; return v }(),
		"wrong platform": func() UnknownVerificationEvidence { v := valid; v.PlatformCode = "csdn"; return v }(),
		"wrong title":    func() UnknownVerificationEvidence { v := valid; v.Title = "另一篇"; return v }(),
		"unstable id":    func() UnknownVerificationEvidence { v := valid; v.PlatformPostID = "published"; return v }(),
		"outside window": func() UnknownVerificationEvidence {
			v := valid
			v.PlatformPublishedAt = checkpoint.Add(3 * time.Hour)
			return v
		}(),
		"query time only": func() UnknownVerificationEvidence { v := valid; v.PlatformPublishedAt = time.Time{}; return v }(),
		"unsafe url":      func() UnknownVerificationEvidence { v := valid; v.PublishedURL = "javascript:alert(1)"; return v }(),
		"generic id":      func() UnknownVerificationEvidence { v := valid; v.PlatformPostID = "success"; return v }(),
		"id with spaces":  func() UnknownVerificationEvidence { v := valid; v.PlatformPostID = "post 123"; return v }(),
	}
	for name, evidence := range cases {
		t.Run(name, func(t *testing.T) {
			if err := validateUnknownVerificationEvidence(record, "测试文章", evidence); !errors.Is(err, ErrUnknownVerificationRejected) {
				t.Fatalf("error=%v, want ErrUnknownVerificationRejected", err)
			}
		})
	}
}

func TestVerificationEvidenceFromCandidatesRequiresOneFullyQualifiedRow(t *testing.T) {
	checkpoint := time.Date(2026, 10, 11, 17, 40, 0, 0, time.UTC)
	record := publish.Record{
		AccountID: 7, PlatformCode: "toutiao", Status: publish.StatusUnknown,
		FinalSubmitStartedAt: &checkpoint,
	}
	valid := UnknownReadOnlyCandidate{
		PlatformCode: "toutiao", AccountID: 7, Title: "测试 文章",
		AccountSubjectHash: "subject-hash-7",
		PlatformPostID:     "post-123", PublishedURL: "https://www.toutiao.com/article/post-123",
		PlatformPublishedAt: checkpoint.Add(time.Minute),
		ListingState:        "published",
	}
	verifiedAt := checkpoint.Add(10 * time.Minute)

	evidence, outcome := verificationEvidenceFromCandidates(record, "测试\n文章", "subject-hash-7", []UnknownReadOnlyCandidate{
		{PlatformCode: "csdn", AccountID: 7, Title: "测试 文章", PlatformPostID: "noise-1", PlatformPublishedAt: checkpoint},
		valid,
		{PlatformCode: "toutiao", AccountID: 8, Title: "测试 文章", PlatformPostID: "noise-2", PlatformPublishedAt: checkpoint},
	}, verifiedAt)
	if outcome != unknownReconcileConfirmed || evidence.PlatformPostID != "post-123" || evidence.UniqueMatches != 1 {
		t.Fatalf("outcome=%q evidence=%+v", outcome, evidence)
	}
	reviewing := valid
	reviewing.ListingState = "reviewing"
	evidence, outcome = verificationEvidenceFromCandidates(record, "测试\n文章", "subject-hash-7", []UnknownReadOnlyCandidate{reviewing}, verifiedAt)
	if outcome != unknownReconcileConfirmed || evidence.PlatformPostID != "post-123" || evidence.UniqueMatches != 1 {
		t.Fatalf("reviewing outcome=%q evidence=%+v", outcome, evidence)
	}

	duplicate := valid
	duplicate.PlatformPostID = "post-456"
	if _, outcome = verificationEvidenceFromCandidates(record, "测试 文章", "subject-hash-7", []UnknownReadOnlyCandidate{valid, duplicate}, verifiedAt); outcome != unknownReconcileAmbiguous {
		t.Fatalf("two exact rows outcome=%q, want ambiguous", outcome)
	}
	reviewingDuplicate := reviewing
	reviewingDuplicate.PlatformPostID = "post-789"
	if _, outcome = verificationEvidenceFromCandidates(record, "测试 文章", "subject-hash-7", []UnknownReadOnlyCandidate{reviewing, reviewingDuplicate}, verifiedAt); outcome != unknownReconcileAmbiguous {
		t.Fatalf("two reviewing rows outcome=%q, want ambiguous", outcome)
	}

	for name, candidates := range map[string][]UnknownReadOnlyCandidate{
		"empty": nil,
		"accepted but not published": {func() UnknownReadOnlyCandidate {
			v := valid
			v.ListingState = "accepted"
			return v
		}()},
		"wrong title": {func() UnknownReadOnlyCandidate { v := valid; v.Title = "另一篇"; return v }()},
		"outside window": {func() UnknownReadOnlyCandidate {
			v := valid
			v.PlatformPublishedAt = checkpoint.Add(3 * time.Hour)
			return v
		}()},
		"unstable id": {func() UnknownReadOnlyCandidate { v := valid; v.PlatformPostID = "unknown"; return v }()},
		"wrong subject": {func() UnknownReadOnlyCandidate {
			v := valid
			v.AccountSubjectHash = "subject-hash-8"
			return v
		}()},
		"future row": {func() UnknownReadOnlyCandidate {
			v := valid
			v.PlatformPublishedAt = verifiedAt.Add(time.Minute)
			return v
		}()},
	} {
		t.Run(name, func(t *testing.T) {
			if _, got := verificationEvidenceFromCandidates(record, "测试 文章", "subject-hash-7", candidates, verifiedAt); got != unknownReconcileNoMatch {
				t.Fatalf("outcome=%q, want no_match", got)
			}
		})
	}
	if _, got := verificationEvidenceFromCandidates(record, "测试 文章", "", []UnknownReadOnlyCandidate{valid}, verifiedAt); got != unknownReconcileNoMatch {
		t.Fatalf("missing account subject binding outcome=%q, want no_match", got)
	}
	reviewing.PlatformPostID = ""
	if _, got := verificationEvidenceFromCandidates(record, "测试 文章", "subject-hash-7", []UnknownReadOnlyCandidate{reviewing}, verifiedAt); got != unknownReconcileNoMatch {
		t.Fatalf("reviewing without exact post id outcome=%q, want no_match", got)
	}
}

func TestStableVerificationPostIDAndURLFailClosed(t *testing.T) {
	for _, id := range []string{"post-123", "123456", "article_abc"} {
		if !stableVerificationPostID(id) {
			t.Fatalf("stable id %q rejected", id)
		}
	}
	for _, id := range []string{"", "ok", "published", "post 123", "post\n123", strings.Repeat("x", 121)} {
		if stableVerificationPostID(id) {
			t.Fatalf("unstable id %q accepted", id)
		}
	}
	for _, rawURL := range []string{"", "https://www.toutiao.com/article/1", "https://mp.toutiao.com/profile_v4/graphic/publish"} {
		if !safeVerifiedPublishedURL("toutiao", rawURL) {
			t.Fatalf("safe URL %q rejected", rawURL)
		}
	}
	for _, rawURL := range []string{
		"/relative", "javascript:alert(1)", "http://www.toutiao.com/article/1",
		"https://user:pass@www.toutiao.com/p", "https://toutiao.com:8443/p",
		"https://toutiao.com.evil.test/p", "https://evil.test/p", strings.Repeat("x", 501),
	} {
		if safeVerifiedPublishedURL("toutiao", rawURL) {
			t.Fatalf("unsafe URL %q accepted", rawURL)
		}
	}
}

func TestUnknownVerificationRequiresCompletePaginatedWindow(t *testing.T) {
	start := time.Date(2026, 10, 11, 17, 35, 0, 0, time.UTC)
	end := start.Add(2*time.Hour + 5*time.Minute)
	request := UnknownReadOnlyVerificationRequest{WindowStart: start, WindowEnd: end}
	complete := UnknownReadOnlyVerificationResult{
		Complete: true, PagesScanned: 3, CoveredStart: start, CoveredEnd: end,
	}
	if !completeUnknownVerificationWindow(request, complete) {
		t.Fatal("fully exhausted requested window was rejected")
	}
	for name, mutate := range map[string]func(*UnknownReadOnlyVerificationResult){
		"not complete": func(result *UnknownReadOnlyVerificationResult) { result.Complete = false },
		"no pages":     func(result *UnknownReadOnlyVerificationResult) { result.PagesScanned = 0 },
		"late start":   func(result *UnknownReadOnlyVerificationResult) { result.CoveredStart = start.Add(time.Second) },
		"early end":    func(result *UnknownReadOnlyVerificationResult) { result.CoveredEnd = end.Add(-time.Second) },
	} {
		t.Run(name, func(t *testing.T) {
			candidate := complete
			mutate(&candidate)
			if completeUnknownVerificationWindow(request, candidate) {
				t.Fatal("truncated verification window was accepted")
			}
		})
	}
}

func TestLegacyInferenceRequiresCurrentAccountAndExhaustiveUniqueSubmittedRow(t *testing.T) {
	checkpoint := time.Date(2026, 10, 11, 17, 40, 0, 0, time.UTC)
	record := publish.Record{
		AccountID: 7, PlatformCode: "toutiao", ExecutionChannel: publish.ExecutionOnline,
		Status: publish.StatusUnknown, FinalSubmitStartedAt: &checkpoint,
	}
	row := UnknownReadOnlyCandidate{
		PlatformCode: "toutiao", AccountID: 7, Title: "同标题旧稿",
		ListingState: "published",
	}
	verifiedAt := checkpoint.Add(time.Hour)
	for _, tc := range []struct {
		name            string
		exhaustive      bool
		observedAccount bool
	}{
		{"partial list", false, true},
		{"unverified session", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, outcome := verificationEvidenceFromCandidatesWithPolicy(record, row.Title, "", []UnknownReadOnlyCandidate{row},
				verifiedAt, tc.exhaustive, true, tc.observedAccount)
			if outcome != unknownReconcileNoMatch {
				t.Fatalf("outcome=%q, want no_match", outcome)
			}
		})
	}
	evidence, outcome := verificationEvidenceFromCandidatesWithPolicy(record, row.Title, "", []UnknownReadOnlyCandidate{row},
		verifiedAt, true, true, true)
	if outcome != unknownReconcileConfirmed || evidence.Method != verificationMethodLegacy || !evidence.ListingExhaustive {
		t.Fatalf("outcome=%q evidence=%+v", outcome, evidence)
	}
	_, outcome = verificationEvidenceFromCandidatesWithPolicy(record, row.Title, "", []UnknownReadOnlyCandidate{row, row},
		verifiedAt, true, true, true)
	if outcome != unknownReconcileAmbiguous {
		t.Fatalf("two same-title rows outcome=%q, want ambiguous", outcome)
	}
	for _, state := range []string{"accepted", "reviewing", "draft"} {
		row.ListingState = state
		_, outcome = verificationEvidenceFromCandidatesWithPolicy(record, row.Title, "", []UnknownReadOnlyCandidate{row},
			verifiedAt, true, true, true)
		if outcome != unknownReconcileNoMatch {
			t.Fatalf("%s outcome=%q, want no_match", state, outcome)
		}
	}
}

func TestUnknownReconcileBatchSkipsLeaseAndProgressWhenPyBrowserNotReady(t *testing.T) {
	client := &recordingUnknownPyBrowserClient{stats: json.RawMessage(`{"available":false}`)}
	// No database or account repository is installed. Reaching either would
	// panic, so this proves the batch returns before lease acquisition and
	// progress persistence while PyBrowser is unavailable.
	(&Service{}).reconcileUnknownBatch(context.Background(), NewPyBrowserUnknownReadOnlyVerifier(client))
	if client.statsCalls != 1 || client.calls != 0 {
		t.Fatalf("not-ready batch dispatched verification: probe=%d verify=%d", client.statsCalls, client.calls)
	}
}

func TestUnknownReconcileBatchResumesAfterPyBrowserReady(t *testing.T) {
	client := &recordingUnknownPyBrowserClient{stats: json.RawMessage(`{"available":true,"slot_count":0}`)}
	svc, mock := onlineRolloutMockService(t)
	mock.ExpectQuery("SELECT .* FROM `publish_records` .*execution_channel <>").WillReturnRows(sqlmock.NewRows([]string{"id"}))
	svc.reconcileUnknownBatch(context.Background(), NewPyBrowserUnknownReadOnlyVerifier(client))
	if client.statsCalls != 1 || client.calls != 0 {
		t.Fatalf("ready empty-pool batch did not query records: probe=%d verify=%d", client.statsCalls, client.calls)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

type unsupportedUnknownVerifier struct{}

func (unsupportedUnknownVerifier) Supports(string) bool { return false }
func (unsupportedUnknownVerifier) VerifyUnknown(context.Context, UnknownReadOnlyVerificationRequest) (UnknownReadOnlyVerificationResult, error) {
	panic("unsupported verifier must never be called")
}

func TestReconcileUnknownRecordUnsupportedDoesNotTouchDependencies(t *testing.T) {
	svc := &Service{}
	record := publish.Record{ID: 1, PlatformCode: "toutiao", Status: publish.StatusUnknown}
	if got := svc.reconcileUnknownRecord(context.Background(), unsupportedUnknownVerifier{}, record); got != unknownReconcileUnsupported {
		t.Fatalf("outcome=%q, want unsupported", got)
	}
}

func TestUnknownReconciliationPacingPreventsHotLoop(t *testing.T) {
	now := time.Date(2026, 10, 11, 18, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		outcome unknownReconcileOutcome
		blocked time.Duration
	}{
		{unknownReconcileBusy, 2 * time.Minute},
		{unknownReconcileError, 5 * time.Minute},
		{unknownReconcileNoMatch, 10 * time.Minute},
		{unknownReconcileAmbiguous, 30 * time.Minute},
		{unknownReconcileUnsupported, 30 * time.Minute},
	} {
		svc := &Service{unknownReconcileNext: map[int64]time.Time{}}
		svc.paceUnknownReconciliation(9, tc.outcome, now)
		if svc.unknownReconcileDue(9, now.Add(tc.blocked-time.Nanosecond)) {
			t.Fatalf("outcome=%q became due before %s", tc.outcome, tc.blocked)
		}
		if !svc.unknownReconcileDue(9, now.Add(tc.blocked)) {
			t.Fatalf("outcome=%q did not become due at %s", tc.outcome, tc.blocked)
		}
	}

	svc := &Service{unknownReconcileNext: map[int64]time.Time{9: now.Add(time.Hour)}}
	svc.paceUnknownReconciliation(9, unknownReconcileConfirmed, now)
	if !svc.unknownReconcileDue(9, now) {
		t.Fatal("confirmed record pacing entry must be removed")
	}
}

func TestManualRequiredProgressNeverRescansAfterRestart(t *testing.T) {
	now := time.Now()
	extra, err := json.Marshal(recordExtra{Verification: &unknownVerificationProgress{
		Stage: "manual_required", Reason: "verification_revoked",
	}})
	if err != nil {
		t.Fatal(err)
	}
	svc := &Service{}
	if svc.unknownReconcileDueRecord(publish.Record{ID: 9, Extra: extra}, now) {
		t.Fatal("manual correction must not be automatically confirmed again")
	}
}

func TestValidateUnknownVerificationEvidenceRequiresCheckpointAndUnknown(t *testing.T) {
	now := time.Now()
	evidence := UnknownVerificationEvidence{
		PlatformCode: "toutiao", AccountID: 7, Title: "标题", PlatformPostID: "post-123",
		PlatformPublishedAt: now, VerifiedAt: now.Add(time.Minute), UniqueMatches: 1,
	}
	for name, record := range map[string]publish.Record{
		"no checkpoint": {AccountID: 7, PlatformCode: "toutiao", Status: publish.StatusUnknown},
		"not unknown":   {AccountID: 7, PlatformCode: "toutiao", Status: publish.StatusRunning, FinalSubmitStartedAt: &now},
	} {
		t.Run(name, func(t *testing.T) {
			if err := validateUnknownVerificationEvidence(record, "标题", evidence); !errors.Is(err, ErrUnknownVerificationRejected) {
				t.Fatalf("error=%v, want ErrUnknownVerificationRejected", err)
			}
		})
	}
}

func TestUnknownReadOnlyFailureSubstagePersistsWithoutChangingUnknown(t *testing.T) {
	svc, mock := onlineRolloutMockService(t)
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	checkpoint := now.Add(-time.Minute)
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT .* FROM `publish_records`").WillReturnRows(
		sqlmock.NewRows([]string{"id", "status", "platform_post_id", "final_submit_started_at", "extra"}).
			AddRow(42, "unknown", "", checkpoint, []byte(`{"kind":"selfmedia"}`)),
	)
	mock.ExpectExec("UPDATE `publish_records`").WithArgs(unknownVerificationProgressJSON{"pagination_rows_initial_incomplete", 3, 6, 10}, now, 42, "unknown").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	if err := svc.persistUnknownVerificationProgress(42, unknownReconcileError, unknownVerificationDiagnostic{substage: "pagination_rows_initial_incomplete", pagesScanned: 3, rowCountObserved: 6, rowCountExpected: 10}, now); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestUnknownReadOnlyPagesScannedBounds(t *testing.T) {
	for _, tc := range []struct{ input, want int }{
		{-1, 0}, {0, 0}, {11, 11}, {50, 50}, {51, 0},
	} {
		if got := boundedUnknownPagesScanned(tc.input); got != tc.want {
			t.Fatalf("pages scanned %d => %d, want %d", tc.input, got, tc.want)
		}
	}
}

func TestUnknownReadOnlyRowCountBounds(t *testing.T) {
	for _, tc := range []struct{ input, max, want int }{
		{-1, 11, 0}, {0, 11, 0}, {6, 11, 6}, {11, 11, 11},
		{12, 11, 0}, {10, 10, 10}, {11, 10, 0},
	} {
		if got := boundedUnknownRowCount(tc.input, tc.max); got != tc.want {
			t.Fatalf("row count %d => %d, want %d", tc.input, got, tc.want)
		}
	}
}

func TestUnknownReadOnlyFailureSubstageClearsOnLaterOutcome(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	previous := unknownVerificationProgress{FailureSubstage: "pagination_rows_initial_incomplete", PagesScanned: 3, RowCountObserved: 6, RowCountExpected: 10}
	later := nextUnknownVerificationProgress(previous, unknownReconcileNoMatch, now)
	if later.FailureSubstage != "" || later.PagesScanned != 0 || later.RowCountObserved != 0 || later.RowCountExpected != 0 || later.Stage != "auto_checking" {
		t.Fatalf("stale diagnostic remained: %+v", later)
	}
	if got := boundedUnknownVerificationSubstage("pagination_incomplete: private title"); got != "" {
		t.Fatalf("unbounded diagnostic stored: %q", got)
	}
}

type unknownVerificationProgressJSON struct {
	wantSubstage     string
	wantPages        int
	wantRowsObserved int
	wantRowsExpected int
}

func (m unknownVerificationProgressJSON) Match(value driver.Value) bool {
	var raw []byte
	switch typed := value.(type) {
	case []byte:
		raw = typed
	case string:
		raw = []byte(typed)
	default:
		return false
	}
	var extra struct {
		Verification unknownVerificationProgress `json:"verification"`
	}
	if json.Unmarshal(raw, &extra) != nil {
		return false
	}
	return extra.Verification.Stage == "auto_checking" &&
		extra.Verification.Reason == string(unknownReconcileError) &&
		extra.Verification.FailureSubstage == m.wantSubstage &&
		extra.Verification.PagesScanned == m.wantPages &&
		extra.Verification.RowCountObserved == m.wantRowsObserved &&
		extra.Verification.RowCountExpected == m.wantRowsExpected
}
