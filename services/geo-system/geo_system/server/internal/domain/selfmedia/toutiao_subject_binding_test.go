package selfmedia

import (
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"

	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
)

func TestToutiaoUnknownCannotUsePostHocAccountBinding(t *testing.T) {
	for _, version := range []string{toutiaoOnlinePageRulesVersion, toutiaoStableCoverRulesVersion} {
		t.Run(version, func(t *testing.T) {
			now := time.Now()
			rec := publish.Record{PlatformCode: "toutiao", PageRulesVersion: version,
				AccountID: 17, Status: publish.StatusUnknown, FinalSubmitStartedAt: &now}
			hash := platformaccount.HashPlatformSubject("toutiao", "123")
			evidence := UnknownVerificationEvidence{PlatformCode: "toutiao", AccountID: 17,
				AccountSubjectHash: hash, Title: "title", UniqueMatches: 1}
			if validateUnknownVerificationEvidence(rec, "title", evidence) == nil {
				t.Fatal("post-hoc subject accepted for unbound record")
			}
			rec.AccountSubjectHash = platformaccount.HashPlatformSubject("toutiao", "456")
			if validateUnknownVerificationEvidence(rec, "title", evidence) == nil {
				t.Fatal("changed subject accepted")
			}
		})
	}
}

func TestToutiaoCheckpointRequiresHistoricalSubject(t *testing.T) {
	for _, version := range []string{toutiaoOnlinePageRulesVersion, toutiaoStableCoverRulesVersion} {
		t.Run(version, func(t *testing.T) {
			hash := platformaccount.HashPlatformSubject("toutiao", "123")
			rec := publish.Record{PlatformCode: "toutiao", PageRulesVersion: version}
			if toutiaoCheckpointBindingMatches(rec, hash, "") {
				t.Fatal("missing historical binding admitted")
			}
			rec.AccountSubjectHash = hash
			if !toutiaoCheckpointBindingMatches(rec, hash, "") || !toutiaoCheckpointBindingMatches(rec, hash, hash) {
				t.Fatal("attempt-bound subject denied")
			}
			if toutiaoCheckpointBindingMatches(rec, platformaccount.HashPlatformSubject("toutiao", "456"), "") ||
				toutiaoCheckpointBindingMatches(rec, hash, platformaccount.HashPlatformSubject("toutiao", "456")) {
				t.Fatal("changed editor or account subject admitted")
			}
		})
	}
	rec := publish.Record{PlatformCode: "toutiao", PageRulesVersion: toutiaoFourRulesVersion}
	if !toutiaoCheckpointBindingMatches(rec, "", "") {
		t.Fatal("old in-flight version changed")
	}
}

func TestToutiaoStableCoverRuntimeSubjectPersistence(t *testing.T) {
	hash := platformaccount.HashPlatformSubject("toutiao", "123")
	rec := publish.Record{ID: 42, TenantID: 1, AccountID: 17, PlatformCode: "toutiao",
		PageRulesVersion: toutiaoStableCoverRulesVersion, AttemptID: "attempt-1",
		Status: publish.StatusRunning, AccountSubjectHash: hash}

	for _, tc := range []struct{ name, pinned string }{
		{"matching_account_and_attempt", hash},
		{"unbound_account_binds_this_attempt", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			current := rec
			current.AccountSubjectHash = tc.pinned
			svc, mock := onlineRolloutMockService(t)
			mock.ExpectBegin()
			mock.ExpectQuery("SELECT .* FROM `platform_accounts`").
				WillReturnRows(sqlmock.NewRows([]string{"id", "platform_subject_hash"}).AddRow(17, tc.pinned))
			mock.ExpectQuery("SELECT .* FROM `publish_records`").
				WillReturnRows(sqlmock.NewRows([]string{"id", "account_subject_hash"}).AddRow(42, tc.pinned))
			mock.ExpectExec("UPDATE `publish_records`").WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectCommit()
			if err := svc.persistToutiaoRuntimeSubject(current, hash); err != nil {
				t.Fatalf("matching subject denied: %v", err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}

	t.Run("different_account", func(t *testing.T) {
		svc, mock := onlineRolloutMockService(t)
		mock.ExpectBegin()
		mock.ExpectQuery("SELECT .* FROM `platform_accounts`").
			WillReturnRows(sqlmock.NewRows([]string{"id", "platform_subject_hash"}).AddRow(17, hash))
		mock.ExpectRollback()
		if err := svc.persistToutiaoRuntimeSubject(rec, platformaccount.HashPlatformSubject("toutiao", "456")); err == nil {
			t.Fatal("different account subject admitted")
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
	})
}

func TestToutiaoBindingCallbackRequiresCurrentAttempt(t *testing.T) {
	svc := &Service{}
	hash := platformaccount.HashPlatformSubject("toutiao", "123")
	calls := 0
	svc.registerStepSink(17, "attempt-2", func(string, string) error { return nil }, nil, func(got string) error {
		calls++
		if got != hash {
			t.Fatal("wrong hash")
		}
		return nil
	})
	if found, err := svc.OnRecordToutiaoSubjectBinding(17, "attempt-1", hash); found || err != nil {
		t.Fatal("stale callback admitted")
	}
	if found, err := svc.OnRecordToutiaoSubjectBinding(17, "attempt-2", "bad"); found || err == nil {
		t.Fatal("invalid hash admitted")
	}
	if found, err := svc.OnRecordToutiaoSubjectBinding(17, "attempt-2", hash); !found || err != nil || calls != 1 {
		t.Fatal("live callback denied")
	}
	svc.unregisterStepSink(17, "attempt-2")
	if found, err := svc.OnRecordToutiaoSubjectBinding(17, "attempt-2", hash); found || err != nil {
		t.Fatal("late callback admitted")
	}
}
