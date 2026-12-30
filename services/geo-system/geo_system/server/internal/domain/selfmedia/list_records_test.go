package selfmedia

import (
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

func TestListRecordsAppliesDateRangeFilter(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer sqlDB.Close()

	db, err := gorm.Open(mysql.New(mysql.Config{
		Conn:                      sqlDB,
		SkipInitializeWithVersion: true,
	}), &gorm.Config{})
	if err != nil {
		t.Fatalf("gorm.Open: %v", err)
	}

	svc := &Service{db: db}
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, beijingZone)
	end := time.Date(2026, 12, 8, 0, 0, 0, 0, beijingZone)

	mock.ExpectQuery(regexp.QuoteMeta("SELECT count(*) FROM `publish_records` WHERE (tenant_id = ? AND platform_code IN (") +
		".*" + regexp.QuoteMeta(")) AND created_at >= ? AND created_at < ?")).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))

	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM `publish_records` WHERE (tenant_id = ? AND platform_code IN (") +
		".*" + regexp.QuoteMeta(")) AND created_at >= ? AND created_at < ? ORDER BY id DESC LIMIT ?")).
		WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "article_id", "platform_code", "status"}).
			AddRow(42, 7, 100, "toutiao", "success"))

	rows, total, err := svc.ListRecords(ListRecordsOpts{
		TenantID: 7,
		StartAt:  &start,
		EndAt:    &end,
		Page:     1,
		PageSize: 20,
	})
	if err != nil {
		t.Fatalf("ListRecords returned error: %v", err)
	}
	if total != 1 || len(rows) != 1 || rows[0].ID != 42 {
		t.Fatalf("unexpected result: total=%d rows=%+v", total, rows)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet sqlmock expectations: %v", err)
	}
}
