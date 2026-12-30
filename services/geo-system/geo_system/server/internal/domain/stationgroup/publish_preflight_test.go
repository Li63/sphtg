package stationgroup

import (
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/domain/credit"
	"github.com/yuanxujie/geo-system/internal/domain/pricing"
)

func preflightTestDB(t *testing.T) (*gorm.DB, sqlmock.Sqlmock) {
	t.Helper()
	conn, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	db, err := gorm.Open(mysql.New(mysql.Config{Conn: conn, SkipInitializeWithVersion: true}),
		&gorm.Config{DisableAutomaticPing: true, SkipDefaultTransaction: true})
	if err != nil {
		t.Fatal(err)
	}
	return db, mock
}

func TestCreatePublishTaskIdempotentReplaySkipsCreditPreflight(t *testing.T) {
	db, mock := preflightTestDB(t)
	in := CreatePublishTaskInput{
		TenantID: 7, IdempotencyKey: "same-request", SubsiteIDs: []uint64{11},
		Keyword: "关键词", WordCountRange: "7000-9000",
	}
	if err := normalizeCreateInput(&in); err != nil {
		t.Fatal(err)
	}
	hash, _, err := requestHash(in)
	if err != nil {
		t.Fatal(err)
	}
	mock.ExpectQuery("FROM `station_group_publish_tasks`").
		WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "idempotency_key", "request_hash"}).
			AddRow(23, 7, in.IdempotencyKey, hash))
	svc := NewService(db, nil)
	svc.SetPricing(&pricing.Service{}) // A preflight call would fail because dependencies are absent.
	task, replayed, err := svc.CreatePublishTask(in)
	if err != nil || !replayed || task == nil || task.ID != 23 {
		t.Fatalf("replay = task:%+v replayed:%v err:%v", task, replayed, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestRetryPublishTaskChecksOnlyBillableFailedItems(t *testing.T) {
	db, mock := preflightTestDB(t)
	mock.ExpectBegin()
	mock.ExpectQuery("FROM `station_group_publish_tasks`").
		WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "word_count_range"}).AddRow(23, 7, "7000-9000"))
	mock.ExpectQuery("SELECT count\\(\\*\\) FROM `station_group_publish_items`").
		WillReturnRows(sqlmock.NewRows([]string{"count(*)"}).AddRow(2))
	mock.ExpectQuery("FROM `organizations`").WillReturnRows(sqlmock.NewRows([]string{"parent_agent_id"}).AddRow(0))
	mock.ExpectQuery("FROM `credit_pricing`").WillReturnRows(sqlmock.NewRows([]string{"amount"}).AddRow(5))
	mock.ExpectQuery("FROM `credit_balances`").WillReturnRows(sqlmock.NewRows([]string{"credits"}).AddRow(19))
	mock.ExpectRollback()

	svc := NewService(db, nil)
	svc.SetPricing(pricing.NewService(db, nil, credit.NewService(db, nil, nil, nil), nil))
	err := svc.RetryPublishTask(7, 23)
	var shortage *pricing.CreditShortfall
	if !errors.As(err, &shortage) || shortage.Required != 20 || shortage.Available != 19 {
		t.Fatalf("retry preflight = %v, want required 20 available 19", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestCreatePublishTaskChecksSelectedTargetsBeforeInsert(t *testing.T) {
	for _, tc := range []struct {
		name, strategy string
		wantRequired   int64
	}{
		{name: "all targets", strategy: PublishStrategyEach, wantRequired: 30},
		{name: "one random target", strategy: PublishStrategyRandom, wantRequired: 10},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock := preflightTestDB(t)
			mock.ExpectQuery("FROM `station_group_publish_tasks`").
				WillReturnRows(sqlmock.NewRows([]string{"id"}))
			mock.ExpectBegin()
			mock.ExpectQuery("FROM `tenant_station_subsites`").
				WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "account_id", "status"}).
					AddRow(11, 7, 99, 1).AddRow(12, 7, 99, 1).AddRow(13, 7, 99, 1))
			mock.ExpectQuery("FROM `tenant_station_group`").WillReturnRows(sqlmock.NewRows([]string{"count(*)"}).AddRow(1))
			mock.ExpectQuery("FROM `station_group_accounts`").WillReturnRows(sqlmock.NewRows([]string{"count(*)"}).AddRow(1))
			mock.ExpectQuery("FROM `organizations`").WillReturnRows(sqlmock.NewRows([]string{"parent_agent_id"}).AddRow(0))
			mock.ExpectQuery("FROM `credit_pricing`").WillReturnRows(sqlmock.NewRows([]string{"amount"}).AddRow(5))
			mock.ExpectQuery("FROM `credit_balances`").WillReturnRows(sqlmock.NewRows([]string{"credits"}).AddRow(9))
			mock.ExpectRollback()

			svc := NewService(db, nil)
			svc.SetPricing(pricing.NewService(db, nil, credit.NewService(db, nil, nil, nil), nil))
			_, _, err := svc.CreatePublishTask(CreatePublishTaskInput{
				TenantID: 7, IdempotencyKey: "new-task", SubsiteIDs: []uint64{11, 12, 13},
				Keyword: "关键词", WordCountRange: "7000-9000", Strategy: tc.strategy,
			})
			var shortage *pricing.CreditShortfall
			if !errors.As(err, &shortage) || shortage.Required != tc.wantRequired || shortage.Available != 9 {
				t.Fatalf("create preflight = %v, want required %d available 9", err, tc.wantRequired)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
