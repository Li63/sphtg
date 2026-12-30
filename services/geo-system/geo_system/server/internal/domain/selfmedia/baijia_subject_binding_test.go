package selfmedia

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/yuanxujie/geo-system/internal/domain/article"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
)

func TestBaijiaStableCheckpointRequiresExactAccountAndAttemptHash(t *testing.T) {
	hash := platformaccount.HashPlatformSubject("baijiahao", "bjh2.1234567890123456")
	other := platformaccount.HashPlatformSubject("baijiahao", "bjh2.9999999999999999")
	rec := publish.Record{PlatformCode: "baijiahao", PageRulesVersion: baijiahaoStableRulesVersion}
	if baijiaCheckpointBindingMatches(rec, hash, hash) {
		t.Fatal("unbound attempt admitted")
	}
	rec.AccountSubjectHash = hash
	if !baijiaCheckpointBindingMatches(rec, hash, hash) {
		t.Fatal("exact binding denied")
	}
	if baijiaCheckpointBindingMatches(rec, hash, "") || baijiaCheckpointBindingMatches(rec, other, hash) || baijiaCheckpointBindingMatches(rec, hash, other) {
		t.Fatal("changed or missing identity admitted")
	}
	rec.PageRulesVersion = baijiahaoNextStableRulesVersion
	if !baijiaCheckpointBindingMatches(rec, hash, hash) || baijiaCheckpointBindingMatches(rec, hash, other) {
		t.Fatal("next stable route did not enforce exact binding")
	}
	rec.PageRulesVersion = baijiahaoDelayedModelRulesVersion
	if !baijiaCheckpointBindingMatches(rec, hash, hash) || baijiaCheckpointBindingMatches(rec, hash, other) {
		t.Fatal("delayed model route did not enforce exact binding")
	}
	rec.PageRulesVersion = baijiahaoAllUnreadyRulesVersion
	if !baijiaCheckpointBindingMatches(rec, hash, hash) || baijiaCheckpointBindingMatches(rec, hash, other) {
		t.Fatal("all-unready model route did not enforce exact binding")
	}
	rec.PageRulesVersion = baijiahaoFocusReprobeRulesVersion
	if !baijiaCheckpointBindingMatches(rec, hash, hash) || baijiaCheckpointBindingMatches(rec, hash, other) {
		t.Fatal("focus reprobe route did not enforce exact binding")
	}
	rec.PageRulesVersion = baijiahaoOnlinePageRulesVersion
	if !baijiaCheckpointBindingMatches(rec, "", "") {
		t.Fatal("old in-flight route changed")
	}
}

func TestBaijiaStableBindingVersions(t *testing.T) {
	if !baijiahaoUsesStableSubjectBinding(baijiahaoStableRulesVersion) ||
		!baijiahaoUsesStableSubjectBinding(baijiahaoNextStableRulesVersion) ||
		!baijiahaoUsesStableSubjectBinding(baijiahaoDelayedModelRulesVersion) ||
		!baijiahaoUsesStableSubjectBinding(baijiahaoAllUnreadyRulesVersion) ||
		!baijiahaoUsesStableSubjectBinding(baijiahaoFocusReprobeRulesVersion) ||
		baijiahaoUsesStableSubjectBinding(baijiahaoOnlinePageRulesVersion) {
		t.Fatal("stable subject binding version set changed")
	}
}

func TestBaijiaStableCallbackRequiresCurrentAttempt(t *testing.T) {
	svc := &Service{}
	hash := platformaccount.HashPlatformSubject("baijiahao", "bjh2.1234567890123456")
	called := 0
	svc.registerStepSink(37, "attempt-new", func(string, string) error { return nil }, nil, nil, func(observed string) error {
		called++
		if observed != hash {
			t.Fatal("wrong hash")
		}
		return nil
	})
	if found, err := svc.OnRecordBaijiaSubjectBinding(37, "attempt-old", hash); found || err != nil {
		t.Fatal("stale attempt admitted")
	}
	if found, err := svc.OnRecordBaijiaSubjectBinding(37, "attempt-new", "bad"); found || err == nil {
		t.Fatal("invalid digest admitted")
	}
	if found, err := svc.OnRecordBaijiaSubjectBinding(37, "attempt-new", hash); !found || err != nil || called != 1 {
		t.Fatal("current attempt denied")
	}
	svc.unregisterStepSink(37, "attempt-new")
	if found, err := svc.OnRecordBaijiaSubjectBinding(37, "attempt-new", hash); found || err != nil {
		t.Fatal("late callback admitted")
	}
}

func TestBaijiaRuntimeBindingRefreshesFinalCheckpointEvidence(t *testing.T) {
	spec, ok := Get("baijiahao")
	if !ok {
		t.Fatal("baijiahao spec missing")
	}
	subjectHash := platformaccount.HashPlatformSubject("baijiahao", "bjh2.1234567890123456")
	otherHash := platformaccount.HashPlatformSubject("baijiahao", "bjh2.9999999999999999")
	acc := &platformaccount.Account{
		ID: 22, TenantID: 11, PlatformCode: "baijiahao", CredentialVersion: 7,
		BundleSchemaVersion: 2, ExtraConfig: json.RawMessage(`{}`),
	}
	art := &article.Article{
		ID: 33, TenantID: 11, Title: "bound subject article", Content: "stable body",
		ContentMD: "stable body", Summary: "summary", Keywords: json.RawMessage(`[]`),
	}
	rec := publish.Record{
		ID: 44, TenantID: 11, AccountID: acc.ID, ArticleID: art.ID,
		PlatformCode: "baijiahao", ExecutionChannel: publish.ExecutionOnline,
		PageRulesVersion: baijiahaoStableRulesVersion,
	}
	publicConfig := spec.AccountConfigWithDefaults(DecodeAccountConfig(acc.ExtraConfig))
	sensitiveConfig := map[string]string{}
	content, _ := prepareTablesForPlatform(articleContent(art), spec.TableMode)
	staleDigest, err := publishEvidenceDigest(
		spec, acc, art, content, publicConfig, sensitiveConfig, rec.DeclareAIGenerated,
	)
	if err != nil {
		t.Fatal(err)
	}

	// This is the in-memory refresh required immediately after the durable
	// runtime binding succeeds and before writeExtraWithCheckpoint revalidates.
	acc.PlatformSubjectHash = subjectHash
	refreshedDigest, err := publishEvidenceDigest(
		spec, acc, art, content, publicConfig, sensitiveConfig, rec.DeclareAIGenerated,
	)
	if err != nil {
		t.Fatal(err)
	}
	rec.AccountSubjectHash = subjectHash
	checkpoint := recordExtra{
		CheckpointSnapshotDigest: refreshedDigest,
		BaijiaSubjectHash:        subjectHash,
	}
	if staleDigest == refreshedDigest {
		t.Fatal("runtime subject binding did not change checkpoint evidence")
	}
	if !baijiaCheckpointBindingMatches(rec, checkpoint.BaijiaSubjectHash, acc.PlatformSubjectHash) {
		t.Fatal("bound account and attempt did not satisfy the checkpoint identity gate")
	}

	svc, mock := onlineRolloutMockService(t)
	svc.accounts = platformaccount.NewService(svc.db, nil)
	mock.ExpectQuery("SELECT .* FROM `platform_accounts`").
		WithArgs(acc.ID, rec.TenantID, 1).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "tenant_id", "platform_code", "credential_version", "bundle_schema_version",
			"platform_subject_hash", "extra_config", "sensitive_config_cipher",
		}).AddRow(
			acc.ID, acc.TenantID, acc.PlatformCode, acc.CredentialVersion, acc.BundleSchemaVersion,
			acc.PlatformSubjectHash, []byte(acc.ExtraConfig), "",
		))
	mock.ExpectQuery("SELECT .* FROM `articles`").
		WithArgs(rec.TenantID, rec.ArticleID, 1).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "tenant_id", "title", "content", "content_md", "summary", "cover_url", "keywords",
		}).AddRow(
			art.ID, art.TenantID, art.Title, art.Content, art.ContentMD, art.Summary, art.CoverURL,
			[]byte(art.Keywords),
		))
	currentDigest, err := svc.currentPublishEvidenceDigestTx(svc.db, rec)
	if err != nil {
		t.Fatal(err)
	}
	if currentDigest != checkpoint.CheckpointSnapshotDigest {
		t.Fatalf("bound checkpoint digest=%q current=%q", checkpoint.CheckpointSnapshotDigest, currentDigest)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}

	snapshot := finalSubmitAuthorizationSnapshot{
		OnlineGlobalGranted: true,
		OnlineGlobalEnabled: true,
		CurrentRecordDigest: currentDigest,
		CheckpointDigest:    checkpoint.CheckpointSnapshotDigest,
	}
	if err := validateFinalSubmitAuthorization(rec, snapshot); err != nil {
		t.Fatalf("refreshed checkpoint rejected: %v", err)
	}
	for name, digest := range map[string]string{
		"unrefreshed": staleDigest,
		"mismatched subject": func() string {
			changed := *acc
			changed.PlatformSubjectHash = otherHash
			got, digestErr := publishEvidenceDigest(
				spec, &changed, art, content, publicConfig, sensitiveConfig, rec.DeclareAIGenerated,
			)
			if digestErr != nil {
				t.Fatal(digestErr)
			}
			return got
		}(),
	} {
		t.Run(name, func(t *testing.T) {
			changed := snapshot
			changed.CheckpointDigest = digest
			if err := validateFinalSubmitAuthorization(rec, changed); !errors.Is(err, errFinalSubmitAuthorizationExpired) {
				t.Fatalf("stale binding admitted: %v", err)
			}
		})
	}
	if baijiaCheckpointBindingMatches(rec, otherHash, acc.PlatformSubjectHash) {
		t.Fatal("mismatched runtime subject passed the checkpoint identity gate")
	}
}
