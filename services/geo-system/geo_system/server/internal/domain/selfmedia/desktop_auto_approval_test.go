package selfmedia

import (
	"strings"
	"testing"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/publish"
)

func TestDesktopAutoObservedIdentifiedReceiptRequiresMatchingAudit(t *testing.T) {
	checkpoint := time.Now().UTC().Add(-26 * time.Hour)
	reviewObserved := checkpoint.Add(time.Hour)
	snapshotObserved := reviewObserved
	snapshotStatus := "published"
	rec := publish.Record{PlatformCode: "baijiahao", PlatformPostID: "1880725322464123451",
		PublishedURL:         "https://baijiahao.baidu.com/s?id=1880725322464123451",
		FinalSubmitStartedAt: &checkpoint, UpdatedAt: reviewObserved}
	review := &manualRecordReview{Outcome: "success", ExactAccountArticleVerified: true,
		PlatformPostID: rec.PlatformPostID, PublishedURL: rec.PublishedURL,
		PlatformReviewStatus: "published", PlatformObservedAt: &reviewObserved}
	valid := func() bool {
		return desktopAutoObservedIdentifiedReceipt(rec, review, snapshotStatus, snapshotObserved)
	}
	if !valid() {
		t.Fatal("audited Baijiahao content-list publication should qualify without a fabricated platform time")
	}
	for _, tc := range []struct {
		name   string
		change func()
	}{
		{"other platform", func() { rec.PlatformCode = "sohu" }},
		{"fabricated platform time", func() { rec.PublishedAt = &reviewObserved }},
		{"missing checkpoint", func() { rec.FinalSubmitStartedAt = nil }},
		{"failed review", func() { review.Outcome = "failed" }},
		{"account article unverified", func() { review.ExactAccountArticleVerified = false }},
		{"pending review", func() { review.PlatformReviewStatus = "pending_review" }},
		{"missing observed time", func() { review.PlatformObservedAt = nil }},
		{"other post ID", func() { review.PlatformPostID = "other" }},
		{"other URL", func() { review.PublishedURL = "https://baijiahao.baidu.com/s?id=other" }},
		{"snapshot status mismatch", func() { snapshotStatus = "pending_review" }},
		{"snapshot time mismatch", func() { snapshotObserved = snapshotObserved.Add(time.Second) }},
		{"observed before checkpoint", func() { reviewObserved = checkpoint.Add(-time.Second); snapshotObserved = reviewObserved }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			originalRec, originalReview := rec, *review
			originalReviewObserved, originalSnapshotObserved, originalSnapshotStatus := reviewObserved, snapshotObserved, snapshotStatus
			tc.change()
			if valid() {
				t.Fatal("unaudited or mismatched receipt qualified for automatic approval")
			}
			rec, *review = originalRec, originalReview
			reviewObserved, snapshotObserved, snapshotStatus = originalReviewObserved, originalSnapshotObserved, originalSnapshotStatus
		})
	}
}

func TestDesktopAutoObservedRejectedReceiptCountsPlatformAcceptance(t *testing.T) {
	checkpoint := time.Now().UTC().Add(-26 * time.Hour)
	observed := checkpoint.Add(time.Hour)
	rec := publish.Record{PlatformCode: "csdn", PlatformPostID: "169946159",
		PublishedURL:         "https://blog.csdn.net/li778888/article/details/169946159",
		FinalSubmitStartedAt: &checkpoint, UpdatedAt: observed}
	review := &manualRecordReview{Outcome: "success", ExactAccountArticleVerified: true,
		PlatformPostID: rec.PlatformPostID, PublishedURL: rec.PublishedURL,
		PlatformReviewStatus: "review_rejected", PlatformObservedAt: &observed}
	snapshotStatus := "review_rejected"
	valid := func() bool { return desktopAutoObservedIdentifiedReceipt(rec, review, snapshotStatus, observed) }
	if !valid() {
		t.Fatal("audited CSDN acceptance must count even when moderation rejects the article")
	}
	for _, tc := range []struct {
		name   string
		change func()
	}{
		{"pending review", func() { review.PlatformReviewStatus = "pending_review" }},
		{"other receipt status", func() { review.PlatformReviewStatus = "published" }},
		{"snapshot mismatch", func() { snapshotStatus = "published" }},
		{"missing post ID", func() { rec.PlatformPostID = ""; review.PlatformPostID = "" }},
		{"wrong post ID", func() { review.PlatformPostID = "169946160" }},
		{"wrong URL", func() { review.PublishedURL = "https://blog.csdn.net/other/article/details/169946159" }},
		{"account article unverified", func() { review.ExactAccountArticleVerified = false }},
		{"unknown platform", func() { rec.PlatformCode = "unknown" }},
		{"no final checkpoint", func() { rec.FinalSubmitStartedAt = nil }},
		{"observation predates submit", func() { observed = checkpoint.Add(-time.Second); review.PlatformObservedAt = &observed }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			originalRec, originalReview, originalObserved, originalStatus := rec, *review, observed, snapshotStatus
			tc.change()
			if valid() {
				t.Fatal("untrusted receipt qualified for automatic approval")
			}
			rec, *review, observed, snapshotStatus = originalRec, originalReview, originalObserved, originalStatus
		})
	}
}

func TestDesktopAutoApprovalFailClosed(t *testing.T) {
	for _, code := range []string{"csdn", "baijiahao", "sohu", "toutiao", "jianshu", "zhihu", "eastmoney"} {
		if !DesktopAutoSupported(code) {
			t.Fatalf("desktop adapter %s cannot receive a future audited approval", code)
		}
	}
	for _, code := range []string{"", "unknown", "ZHihu"} {
		if DesktopAutoSupported(code) {
			t.Fatalf("unknown desktop adapter %q may receive automatic approval", code)
		}
	}
	if DesktopRevisionAtLeast("0.2.26", minDesktopAutoRevision) || !DesktopRevisionAtLeast("0.2.27", minDesktopAutoRevision) {
		t.Fatal("automatic submit must require the first mode-aware client")
	}
	lease := &DesktopPublishLease{FinalSubmitMode: "unrecognized"}
	if desktopLeaseMode(lease) != DesktopFinalSubmitManual || desktopLeaseMode(nil) != DesktopFinalSubmitManual {
		t.Fatal("missing or unknown lease mode must remain manual")
	}
	event := DesktopAutoApprovalEvent{ID: 10, PlatformCode: "sohu", Status: DesktopAutoApproved,
		MinimumExecutorRevision: minDesktopAutoRevision, EvidenceURL: "https://reports.example.test/sohu.json",
		EvidenceSHA256: strings.Repeat("a", 64), CanaryRecordID: 5963, ActorUserID: 7, CreatedAt: time.Now()}
	state := DesktopAutoApprovalState{PlatformCode: "sohu", Status: DesktopAutoApproved, EventID: event.ID}
	if !desktopAutoEventValid(state, event) {
		t.Fatal("complete approved event should be valid")
	}
	state.Status = DesktopAutoRevoked
	if desktopAutoEventValid(state, event) {
		t.Fatal("revoked state must deny a historical approval")
	}
}

func TestDesktopTaskSnapshotDigestIncludesSubmitMode(t *testing.T) {
	task := &DesktopPublishTask{RecordID: 11, AttemptID: "attempt", PlatformCode: "sohu",
		FinalSubmitMode: DesktopFinalSubmitManual, Article: DesktopTaskArticle{ID: 22, Title: "title"},
		Account: DesktopTaskAccount{ID: 33}}
	manual, err := desktopTaskSnapshotDigest(task, 1, 1, "subject")
	if err != nil {
		t.Fatal(err)
	}
	task.FinalSubmitMode = DesktopFinalSubmitAuto
	auto, err := desktopTaskSnapshotDigest(task, 1, 1, "subject")
	if err != nil || manual == auto {
		t.Fatal("submit mode must be bound into immutable snapshot")
	}
}

func TestDesktopSubmissionReceiptAllowlist(t *testing.T) {
	for _, value := range []string{"", "publish_api_accepted", "scoped_success_ui", "post_submit_content_list", "post_submit_navigation"} {
		if !validDesktopSubmissionReceipt(value) {
			t.Fatalf("valid receipt %q rejected", value)
		}
	}
	for _, value := range []string{"success", "verified", strings.Repeat("x", 100)} {
		if validDesktopSubmissionReceipt(value) {
			t.Fatalf("unrecognized receipt %q accepted", value)
		}
	}
}

func TestDesktopEastmoneyActionBoundAcceptanceCanLackPublicURL(t *testing.T) {
	id, url, err := desktopCompletionEvidence("eastmoney", "publish_api_accepted", "", "")
	if err != nil || id != "" || url != "" {
		t.Fatalf("accepted Eastmoney API response rejected: id=%q url=%q err=%v", id, url, err)
	}
	for _, tc := range []struct{ platform, receipt string }{
		{"eastmoney", "post_submit_navigation"},
		{"eastmoney", "post_submit_content_list"},
		{"sohu", "publish_api_accepted"},
		{"zhihu", "post_submit_navigation"},
	} {
		if _, _, err := desktopCompletionEvidence(tc.platform, tc.receipt, "", ""); err == nil {
			t.Fatalf("ID-less %s receipt %s accepted", tc.platform, tc.receipt)
		}
	}
}
