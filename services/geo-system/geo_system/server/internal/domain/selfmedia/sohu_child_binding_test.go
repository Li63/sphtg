package selfmedia

import (
	"encoding/json"
	"github.com/DATA-DOG/go-sqlmock"
	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
	"testing"
)

func TestSohuChildIDClaimBinding(t *testing.T) {
	parent := `{"id":123,"name":"parent","status":1}`
	bundle := &platform.CookieBundle{PrimaryOrigin: "https://mp.sohu.com", SessionStorage: map[string]string{"currentAccount": parent}, Extra: map[string]string{sohuChildNameExtraKey: "child", sohuChildIDExtraKey: "456"}}
	parentHash := platformaccount.HashPlatformSubject("sohu", "123")
	hash, err := sohuChildHashFromBundle(bundle, parentHash)
	if err != nil || !sohuHexHash.MatchString(hash) {
		t.Fatalf("valid binding rejected: %v", err)
	}
	original := json.RawMessage(`{"kind":"selfmedia","other":{"keep":true}}`)
	bound, err := bindSohuRecordChildHash(original, hash)
	if err != nil || sohuHistoricalChildHash(bound) != hash {
		t.Fatal("claim hash absent")
	}
	var data map[string]json.RawMessage
	if json.Unmarshal(bound, &data) != nil || string(data["other"]) != `{"keep":true}` {
		t.Fatal("other evidence lost")
	}
	if _, err := bindSohuRecordChildHash(bound, platformaccount.HashPlatformSubject("sohu-child", "789")); err == nil {
		t.Fatal("changed historical child accepted")
	}
	bundle.Extra[sohuChildIDExtraKey] = "789"
	if _, err := sohuChildHashFromBundle(bundle, platformaccount.HashPlatformSubject("sohu", "999")); err == nil {
		t.Fatal("wrong parent accepted")
	}
	delete(bundle.Extra, sohuChildIDExtraKey)
	if old, err := sohuChildHashFromBundle(bundle, parentHash); err != nil || old != "" {
		t.Fatal("legacy credential should stay unbound")
	}
	if sohuHistoricalChildHash(original) != "" {
		t.Fatal("old record was backfilled")
	}
	if _, err := bindSohuRecordChildHash(bound, ""); err == nil {
		t.Fatal("unbound new credential replaced historical child")
	}
	var shaped recordExtra
	if json.Unmarshal(bound, &shaped) != nil || shaped.SohuChildIDHash != hash {
		t.Fatal("record extra decoder dropped child binding")
	}
	roundTrip, _ := json.Marshal(shaped)
	if sohuHistoricalChildHash(roundTrip) != hash {
		t.Fatal("record extra rewrite dropped child binding")
	}
}

// Claim -> step base -> final checkpoint snapshot -> unknown readback.
func TestSohuStepSnapshotsRetainClaimedChildBinding(t *testing.T) {
	bundle := &platform.CookieBundle{PrimaryOrigin: "https://mp.sohu.com", SessionStorage: map[string]string{"currentAccount": `{"id":123,"name":"parent"}`}, Extra: map[string]string{sohuChildNameExtraKey: "child", sohuChildIDExtraKey: "456"}}
	parentHash := platformaccount.HashPlatformSubject("sohu", "123")
	childHash, err := sohuChildHashFromBundle(bundle, parentHash)
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := bindSohuRecordChildHash(json.RawMessage(`{"kind":"selfmedia"}`), childHash)
	if err != nil {
		t.Fatal(err)
	}
	base := newPublishStepBase("account", "搜狐号", "sample title", "digest", sohuHistoricalChildHash(claimed), false, true)
	base.CurrentStep = "填写正文"
	step, err := json.Marshal(base)
	if err != nil || sohuHistoricalChildHash(step) != childHash {
		t.Fatal("step erased child binding")
	}
	base.CurrentStep = "最终提交"
	base.SubmitState = submitStateFinalStarted
	checkpoint, err := json.Marshal(base)
	if err != nil || sohuHistoricalChildHash(checkpoint) != childHash {
		t.Fatal("checkpoint erased child binding")
	}
	var unknown recordExtra
	if json.Unmarshal(checkpoint, &unknown) != nil || unknown.SohuChildIDHash != childHash {
		t.Fatal("unknown outcome cannot recover historical child binding")
	}
}

func TestSohuCheckpointRequiresSameDurableParentAndChild(t *testing.T) {
	parentHash := platformaccount.HashPlatformSubject("sohu", "123")
	childHash := platformaccount.HashPlatformSubject("sohu-child", "456")
	rec := publish.Record{PlatformCode: "sohu", PageRulesVersion: sohuOnlinePageRulesVersion,
		AccountSubjectHash: parentHash}
	extra := recordExtra{SohuChildIDHash: childHash}
	if sohuCheckpointBindingMatches(rec, extra, parentHash) {
		t.Fatal("missing durable child binding passed checkpoint")
	}
	bound, err := bindSohuRecordChildHash(json.RawMessage(`{"kind":"selfmedia"}`), childHash)
	if err != nil {
		t.Fatal(err)
	}
	rec.Extra = bound
	if !sohuCheckpointBindingMatches(rec, extra, parentHash) {
		t.Fatal("valid binding denied")
	}
	if !sohuCheckpointBindingMatches(rec, extra, "") {
		t.Fatal("attempt-bound parent after credential refresh denied")
	}
	unboundRec := rec
	unboundRec.AccountSubjectHash = ""
	if sohuCheckpointBindingMatches(unboundRec, extra, "") {
		t.Fatal("missing attempt parent binding passed checkpoint")
	}
	if sohuCheckpointBindingMatches(rec, recordExtra{}, parentHash) {
		t.Fatal("empty snapshot passed")
	}
	if sohuCheckpointBindingMatches(rec, recordExtra{SohuChildIDHash: platformaccount.HashPlatformSubject("sohu-child", "789")}, parentHash) {
		t.Fatal("changed child passed")
	}
	if sohuCheckpointBindingMatches(rec, extra, platformaccount.HashPlatformSubject("sohu", "999")) {
		t.Fatal("changed parent passed")
	}
	rec.PageRulesVersion = sohuIntermediatePageRulesVersion
	if !sohuCheckpointBindingMatches(rec, recordExtra{}, "") {
		t.Fatal("old in-flight route changed")
	}
}

func TestSohuPostRefreshRuntimeParentAndChildPersistence(t *testing.T) {
	parentHash := platformaccount.HashPlatformSubject("sohu", "123")
	childHash := platformaccount.HashPlatformSubject("sohu-child", "456")
	baseRec := publish.Record{
		ID:               8336,
		TenantID:         1,
		AccountID:        469,
		PlatformCode:     "sohu",
		PageRulesVersion: sohuOnlinePageRulesVersion,
		AttemptID:        "attempt-8336",
		Status:           publish.StatusRunning,
		Extra:            json.RawMessage(`{"kind":"selfmedia"}`),
	}

	t.Run("pre_bound_account_and_attempt", func(t *testing.T) {
		rec := baseRec
		rec.AccountSubjectHash = parentHash
		svc, mock := onlineRolloutMockService(t)
		mock.ExpectBegin()
		mock.ExpectQuery("SELECT .* FROM `platform_accounts`").
			WillReturnRows(sqlmock.NewRows([]string{"id", "platform_subject_hash"}).AddRow(469, parentHash))
		mock.ExpectQuery("SELECT .* FROM `publish_records`").
			WillReturnRows(sqlmock.NewRows([]string{"id", "account_subject_hash", "extra"}).AddRow(8336, parentHash, []byte(`{"kind":"selfmedia"}`)))
		mock.ExpectExec("UPDATE `publish_records`").WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()
		if err := svc.persistSohuRuntimeChildHash(rec, childHash, parentHash); err != nil {
			t.Fatalf("pre-bound runtime bind failed: %v", err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("post_refresh_unbound_account_binds_attempt_and_is_idempotent", func(t *testing.T) {
		rec := baseRec
		rec.AccountSubjectHash = ""
		svc, mock := onlineRolloutMockService(t)
		mock.ExpectBegin()
		mock.ExpectQuery("SELECT .* FROM `platform_accounts`").
			WillReturnRows(sqlmock.NewRows([]string{"id", "platform_subject_hash"}).AddRow(469, ""))
		mock.ExpectQuery("SELECT .* FROM `publish_records`").
			WillReturnRows(sqlmock.NewRows([]string{"id", "account_subject_hash", "extra"}).AddRow(8336, "", []byte(`{"kind":"selfmedia"}`)))
		mock.ExpectExec("UPDATE `publish_records` SET `account_subject_hash`=\\?,`extra`=\\?,`updated_at`=\\?").
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()
		if err := svc.persistSohuRuntimeChildHash(rec, childHash, parentHash); err != nil {
			t.Fatalf("post-refresh runtime bind failed: %v", err)
		}

		boundExtra, _ := bindSohuRecordChildHash(rec.Extra, childHash)
		rec.AccountSubjectHash = parentHash
		mock.ExpectBegin()
		mock.ExpectQuery("SELECT .* FROM `platform_accounts`").
			WillReturnRows(sqlmock.NewRows([]string{"id", "platform_subject_hash"}).AddRow(469, ""))
		mock.ExpectQuery("SELECT .* FROM `publish_records`").
			WillReturnRows(sqlmock.NewRows([]string{"id", "account_subject_hash", "extra"}).AddRow(8336, parentHash, []byte(boundExtra)))
		mock.ExpectExec("UPDATE `publish_records` SET `extra`=\\?,`updated_at`=\\?").
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()
		if err := svc.persistSohuRuntimeChildHash(rec, childHash, parentHash); err != nil {
			t.Fatalf("idempotent duplicate runtime bind failed: %v", err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("post_refresh_unbound_account_rejects_missing_parent_hash", func(t *testing.T) {
		rec := baseRec
		rec.AccountSubjectHash = ""
		svc, mock := onlineRolloutMockService(t)
		mock.ExpectBegin()
		mock.ExpectQuery("SELECT .* FROM `platform_accounts`").
			WillReturnRows(sqlmock.NewRows([]string{"id", "platform_subject_hash"}).AddRow(469, ""))
		mock.ExpectRollback()
		if err := svc.persistSohuRuntimeChildHash(rec, childHash); err == nil {
			t.Fatal("unbound account admitted without parent hash")
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("mismatched_parent_rejected", func(t *testing.T) {
		rec := baseRec
		rec.AccountSubjectHash = parentHash
		svc, mock := onlineRolloutMockService(t)
		mock.ExpectBegin()
		mock.ExpectQuery("SELECT .* FROM `platform_accounts`").
			WillReturnRows(sqlmock.NewRows([]string{"id", "platform_subject_hash"}).AddRow(469, parentHash))
		mock.ExpectRollback()
		if err := svc.persistSohuRuntimeChildHash(rec, childHash, platformaccount.HashPlatformSubject("sohu", "999")); err == nil {
			t.Fatal("different parent subject admitted")
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
	})
}

func TestSohuCallbackRequiresCurrentAttempt(t *testing.T) {
	svc := &Service{}
	calls := 0
	hash := platformaccount.HashPlatformSubject("sohu-child", "456")
	parentHash := platformaccount.HashPlatformSubject("sohu", "123")
	svc.registerStepSink(17, "attempt-2", func(string, string) error { return nil }, func(got string) error {
		calls++
		if got != hash {
			t.Fatal("wrong child hash")
		}
		return nil
	})
	if found, err := svc.OnRecordSohuChildBinding(17, "attempt-1", hash); found || err != nil {
		t.Fatal("stale callback admitted")
	}
	if found, err := svc.OnRecordSohuChildBinding(17, "attempt-2", "bad"); found || err == nil {
		t.Fatal("unbounded hash admitted")
	}
	if found, err := svc.OnRecordSohuChildBinding(17, "attempt-2", hash, "bad-parent"); found || err == nil {
		t.Fatal("invalid parent hash admitted")
	}
	for i := 0; i < 2; i++ {
		if found, err := svc.OnRecordSohuChildBinding(17, "attempt-2", hash); !found || err != nil {
			t.Fatal("idempotent callback denied")
		}
	}
	if calls != 2 {
		t.Fatalf("callback count=%d", calls)
	}
	fullCalls := 0
	svc.setSohuFullSink(17, "attempt-2", func(gotChild, gotParent string) error {
		fullCalls++
		if gotChild != hash || gotParent != parentHash {
			t.Fatalf("unexpected hashes child=%s parent=%s", gotChild, gotParent)
		}
		return nil
	})
	if found, err := svc.OnRecordSohuChildBinding(17, "attempt-2", hash, parentHash); !found || err != nil || fullCalls != 1 {
		t.Fatalf("full sink callback failed: found=%v err=%v calls=%d", found, err, fullCalls)
	}
	svc.unregisterStepSink(17, "attempt-2")
	if found, err := svc.OnRecordSohuChildBinding(17, "attempt-2", hash); found || err != nil {
		t.Fatal("late callback admitted")
	}
}
