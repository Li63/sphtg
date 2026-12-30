package selfmedia

import (
	"encoding/json"
	"testing"
	"time"
)

const testSnapshotDigest = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func TestDecodeSafeProbeTargetsRejectsInvalidAndUnknownTargets(t *testing.T) {
	targets, err := decodeSafeProbeTargets(`{
	  "toutiao":{"tenant_id":1,"account_id":2,"article_id":3,"declare_ai":true}
	}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(targets) != 1 || targets["toutiao"].AccountID != 2 || !targets["toutiao"].DeclareAI {
		t.Fatalf("unexpected validated targets: %#v", targets)
	}
	for _, raw := range []string{
		`{"toutiao":{"tenant_id":1,"account_id":2,"article_id":3,"declare_ai":false},"unknown":{"tenant_id":1,"account_id":2,"article_id":3,"declare_ai":false}}`,
		`{"toutiao":{"tenant_id":1,"account_id":2,"article_id":3,"declare_ai":false},"csdn":{"tenant_id":0,"account_id":2,"article_id":3,"declare_ai":false}}`,
		`{"toutiao":{"tenant_id":1,"account_id":2,"article_id":3}}`,
		`{"toutiao":{"tenant_id":1,"account_id":2,"article_id":3,"declare_ai":null}}`,
	} {
		if got, err := decodeSafeProbeTargets(raw); err == nil || got != nil {
			t.Fatalf("partially invalid target map must fail closed: targets=%#v err=%v", got, err)
		}
	}
	if _, err := decodeSafeProbeTargets(`{"toutiao":`); err == nil {
		t.Fatal("invalid JSON must not start a partially configured probe")
	}
}

func TestSafeProbeOutcomeIsBoundToExactTarget(t *testing.T) {
	target := safeProbeTarget{TenantID: 1, AccountID: 2, ArticleID: 3, DeclareAI: true, SnapshotDigest: testSnapshotDigest}
	outcome := safeProbeOutcome{Status: "passed", TenantID: 1, AccountID: 2, ArticleID: 3, DeclareAI: true, SnapshotDigest: testSnapshotDigest}
	if !outcome.matchesTarget(target) {
		t.Fatal("exact configured target did not match its probe outcome")
	}
	for _, other := range []safeProbeTarget{
		{TenantID: 9, AccountID: 2, ArticleID: 3},
		{TenantID: 1, AccountID: 9, ArticleID: 3},
		{TenantID: 1, AccountID: 2, ArticleID: 9},
		{TenantID: 1, AccountID: 2, ArticleID: 3, DeclareAI: false},
		{},
	} {
		if outcome.matchesTarget(other) {
			t.Fatalf("different probe target matched outcome: %#v", other)
		}
	}
}

func TestSafeProbeOutcomeJSONCarriesDeclareAIIdentity(t *testing.T) {
	target := safeProbeTarget{TenantID: 1, AccountID: 2, ArticleID: 3, DeclareAI: true, SnapshotDigest: testSnapshotDigest}
	outcome := safeProbeOutcome{
		Status: "passed", TenantID: target.TenantID, AccountID: target.AccountID,
		ArticleID: target.ArticleID, DeclareAI: target.DeclareAI, SnapshotDigest: target.SnapshotDigest,
	}
	if !outcome.matchesTarget(target) {
		t.Fatal("same AI declaration must match")
	}
	target.DeclareAI = false
	if outcome.matchesTarget(target) {
		t.Fatal("changing AI declaration must invalidate prior probe evidence")
	}
}

func TestSafeProbeOutcomeRejectsChangedSnapshotDigest(t *testing.T) {
	target := safeProbeTarget{TenantID: 1, AccountID: 2, ArticleID: 3, SnapshotDigest: testSnapshotDigest}
	outcome := safeProbeOutcome{
		Status: "passed", TenantID: 1, AccountID: 2, ArticleID: 3,
		SnapshotDigest: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
	}
	if outcome.matchesTarget(target) {
		t.Fatal("changed article/config/credential snapshot reused prior safe-probe evidence")
	}
}

func TestLegacySafeProbeOutcomeCannotArmCurrentTarget(t *testing.T) {
	var outcome safeProbeOutcome
	if err := json.Unmarshal([]byte(`{
		"status":"passed","tenant_id":1,"account_id":2,"article_id":3,
		"checked_at":"2026-10-11T00:00:00Z"
	}`), &outcome); err != nil {
		t.Fatal(err)
	}
	if outcome.matchesTarget(safeProbeTarget{TenantID: 1, AccountID: 2, ArticleID: 3}) {
		t.Fatal("legacy evidence without declare_ai identity must fail closed")
	}
}

func TestFailureControlCategorySeparatesEditorAndControlFailures(t *testing.T) {
	if got := failureControlCategory("写入正文 ProseMirror", "platform_down"); got != "body_editor" {
		t.Fatalf("body category=%q", got)
	}
	if got := failureControlCategory("填写标题", "platform_down"); got != "title_control" {
		t.Fatalf("title category=%q", got)
	}
	if got := failureControlCategory("上传封面", "platform_down"); got != "media_control" {
		t.Fatalf("media category=%q", got)
	}
}

func TestSafeProbeFailureOverrideIsFailClosedUntilPersistedSuccess(t *testing.T) {
	svc := &Service{safeProbeFailures: map[string]safeProbeOutcome{}}
	target := safeProbeTarget{TenantID: 1, AccountID: 2, ArticleID: 3}
	svc.setSafeProbeFailureOverride("toutiao", target, "platform_down")
	outcome, ok := svc.safeProbeFailureOverride("toutiao")
	if !ok || outcome.Status != "failed" || outcome.ErrorCode != "platform_down" || outcome.CheckedAt.After(time.Now()) {
		t.Fatalf("failure override not retained: %+v, %v", outcome, ok)
	}
	svc.clearSafeProbeFailureOverride("toutiao")
	if _, ok := svc.safeProbeFailureOverride("toutiao"); ok {
		t.Fatal("persisted successful probe did not clear fail-closed override")
	}
}
