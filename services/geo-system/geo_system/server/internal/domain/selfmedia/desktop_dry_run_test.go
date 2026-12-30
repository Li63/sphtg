package selfmedia

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
)

func TestDesktopTaskAccountSharesPlatformDefaults(t *testing.T) {
	svc := &Service{accounts: platformaccount.NewService(nil, nil)}
	account := &platformaccount.Account{ID: 17, PlatformCode: "taojianghu", AccountName: "test",
		ExtraConfig: json.RawMessage(`{"category_code":"fitment"}`)}
	bundle := &platform.CookieBundle{}
	payload, err := svc.desktopTaskAccount(42, account, bundle)
	if err != nil {
		t.Fatal(err)
	}
	if payload.ExtraConfig["topic_id"] != "122601" || payload.ExtraConfig["category_code"] != "fitment" {
		t.Fatalf("formal/dry-run account payload lost default or override: %#v", payload.ExtraConfig)
	}
	if payload.ID != account.ID || payload.TenantID != 42 || payload.PlatformCode != account.PlatformCode {
		t.Fatalf("shared account payload changed target identity: %#v", payload)
	}
	if strings.Contains(string(account.ExtraConfig), "topic_id") {
		t.Fatal("adding a task default must not mutate stored account configuration")
	}
}

func TestDesktopTaskAccountIncludesOnlyBoundSubjectHash(t *testing.T) {
	svc := &Service{accounts: platformaccount.NewService(nil, nil)}
	const rawSubject = "zhihu-stable-subject-458"
	boundHash := platformaccount.HashPlatformSubject("zhihu", rawSubject)
	for _, tc := range []struct {
		name string
		hash string
	}{
		{name: "bound", hash: boundHash},
		{name: "unbound", hash: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := &platformaccount.Account{
				ID: 458, TenantID: 3, PlatformCode: "zhihu", AccountName: "author",
				PlatformSubjectHash: tc.hash,
			}
			payload, err := svc.desktopTaskAccount(3, account, &platform.CookieBundle{})
			if err != nil {
				t.Fatal(err)
			}
			if payload.ID != account.ID || payload.TenantID != account.TenantID || payload.PlatformCode != account.PlatformCode ||
				payload.PlatformSubjectHash != tc.hash {
				t.Fatalf("shared formal/dry-run account payload lost target binding: %#v", payload)
			}
			raw, err := json.Marshal(payload)
			if err != nil {
				t.Fatal(err)
			}
			var encoded map[string]any
			if err := json.Unmarshal(raw, &encoded); err != nil {
				t.Fatal(err)
			}
			if encoded["platform_subject_hash"] != tc.hash {
				t.Fatalf("task JSON omitted subject hash: %s", raw)
			}
			if strings.Contains(string(raw), rawSubject) {
				t.Fatal("task JSON exposed raw platform subject")
			}
		})
	}
}

func TestDesktopPublishInputDigestIgnoresAttemptButBindsInputs(t *testing.T) {
	task := &DesktopPublishTask{
		RecordID: 12, AttemptID: "first", PlatformCode: "csdn",
		Article: DesktopTaskArticle{ID: 31, Title: "title", Content: "body"},
		Account: DesktopTaskAccount{ID: 42, ExtraConfig: map[string]string{"category": "tech"},
			SensitiveConfig: map[string]string{"phone": "secret"}},
		Assets: []DesktopTaskAsset{{ID: "cover", SourceRef: "https://cdn.example.test/one.png", Kind: "cover"}},
	}
	base, err := desktopPublishInputDigest(task, 7, 2, "subject")
	if err != nil || len(base) != 64 {
		t.Fatalf("base digest=%q err=%v", base, err)
	}
	task.RecordID, task.AttemptID = 99, "second"
	if got, err := desktopPublishInputDigest(task, 7, 2, "subject"); err != nil || got != base {
		t.Fatalf("new record must match the prepared input: %q %v", got, err)
	}
	task.Article.Content = "edited"
	if got, _ := desktopPublishInputDigest(task, 7, 2, "subject"); got == base {
		t.Fatal("article edit did not invalidate dry-run evidence")
	}
	task.Article.Content = "body"
	task.Account.ExtraConfig["category"] = "finance"
	if got, _ := desktopPublishInputDigest(task, 7, 2, "subject"); got == base {
		t.Fatal("account config edit did not invalidate dry-run evidence")
	}
	task.Account.ExtraConfig["category"] = "tech"
	if got, _ := desktopPublishInputDigest(task, 8, 2, "subject"); got == base {
		t.Fatal("credential version change did not invalidate dry-run evidence")
	}
	if got, _ := desktopPublishInputDigest(task, 7, 2, "different-subject"); got == base {
		t.Fatal("platform subject binding change did not invalidate dry-run evidence")
	}
	task.DeclareAIGenerated = true
	if got, _ := desktopPublishInputDigest(task, 7, 2, "subject"); got == base {
		t.Fatal("AI declaration change did not invalidate dry-run evidence")
	}
	challenge, err := desktopTaskSnapshotDigest(task, 7, 2, "subject")
	if err != nil || challenge == base {
		t.Fatal("final-submit snapshot must retain its record/attempt binding")
	}
}

func TestDesktopDryRunEvidenceRequiresExactFreshSafeResult(t *testing.T) {
	now := time.Date(2026, 10, 27, 9, 0, 0, 0, time.UTC)
	completed := now.Add(-time.Hour)
	evidence := DesktopDryRun{Status: desktopDryRunPassed, PlatformPostID: "dry-run",
		OpenedEditor: true, ClientVersion: "0.2.17", SnapshotDigest: strings.Repeat("a", 64), CompletedAt: &completed}
	if !desktopDryRunEvidenceMatches(evidence, "0.2.17", evidence.SnapshotDigest, now) {
		t.Fatal("matching desktop evidence was denied")
	}
	for name, mutate := range map[string]func(*DesktopDryRun){
		"missing editor": func(e *DesktopDryRun) { e.OpenedEditor = false },
		"checkpoint":     func(e *DesktopDryRun) { e.CheckpointRequested = true },
		"failed":         func(e *DesktopDryRun) { e.Status = desktopDryRunFailed },
		"wrong receipt":  func(e *DesktopDryRun) { e.PlatformPostID = "post-1" },
		"stale":          func(e *DesktopDryRun) { stale := now.Add(-12*time.Hour - time.Second); e.CompletedAt = &stale },
		"future":         func(e *DesktopDryRun) { future := now.Add(time.Second); e.CompletedAt = &future },
	} {
		t.Run(name, func(t *testing.T) {
			copy := evidence
			mutate(&copy)
			if desktopDryRunEvidenceMatches(copy, "0.2.17", copy.SnapshotDigest, now) {
				t.Fatal("unsafe evidence was accepted")
			}
		})
	}
	if desktopDryRunEvidenceMatches(evidence, "0.2.16", evidence.SnapshotDigest, now) {
		t.Fatal("older desktop client inherited newer evidence")
	}
	if desktopDryRunEvidenceMatches(evidence, "0.2.17", strings.Repeat("b", 64), now) {
		t.Fatal("changed publication input inherited old evidence")
	}
}
