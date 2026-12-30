package selfmedia

import (
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
)

func expectDouyinPairQueries(mock sqlmock.Sqlmock, status string) {
	mock.ExpectQuery("SELECT .* FROM `platform_accounts`").
		WillReturnRows(sqlmock.NewRows([]string{"id", "platform_code", "douyin_group_id"}).AddRow(11, "douyin", 11))
	mock.ExpectQuery("SELECT .* FROM `platform_accounts`").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(11).AddRow(12))
	mock.ExpectQuery("SELECT .* FROM `platform_accounts`").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(11).AddRow(12))
	mock.ExpectQuery("SELECT .* FROM `publish_records`").
		WillReturnRows(sqlmock.NewRows([]string{"id", "status"}).AddRow(41, status))
}

func TestDouyinRecordCreationSerializesAndRejectsFailedSibling(t *testing.T) {
	svc, mock := onlineRolloutMockService(t)
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT .* FROM `articles`").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(99))
	expectDouyinPairQueries(mock, publish.StatusFailed)
	mock.ExpectRollback()
	rec := &publish.Record{TenantID: 7, ArticleID: 99, AccountID: 11, PlatformCode: "douyin_article"}
	err := svc.createPublishRecord(rec, &platformaccount.Account{DouyinGroupID: 11}, nil)
	if !errors.Is(err, errDouyinGroupDuplicate) {
		t.Fatalf("got %v, want group duplicate", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestDouyinPairHardDedupAcrossFormats(t *testing.T) {
	for _, tc := range []struct {
		name        string
		recordID    int64
		status      string
		final       bool
		wantBlocked bool
	}{
		{name: "dispatch sees an existing article", recordID: 0, status: publish.StatusFailed, wantBlocked: true},
		{name: "later claim loses even after pre-submit failure", recordID: 42, status: publish.StatusFailed, wantBlocked: true},
		{name: "oldest pending claim wins", recordID: 40, status: publish.StatusPending, wantBlocked: false},
		{name: "final checkpoint rejects a newer receipt", recordID: 40, status: publish.StatusSuccess, final: true, wantBlocked: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, mock := onlineRolloutMockService(t)
			expectDouyinPairQueries(mock, tc.status)
			blocked, err := douyinGroupRecordConflict(svc.db, publish.Record{
				ID: tc.recordID, TenantID: 7, ArticleID: 99, AccountID: 11, PlatformCode: "douyin",
			}, tc.final)
			if err != nil || blocked != tc.wantBlocked {
				t.Fatalf("blocked=%v err=%v want=%v", blocked, err, tc.wantBlocked)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
