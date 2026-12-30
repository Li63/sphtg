package selfmedia

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func unknownScanRows(from, through int) *sqlmock.Rows {
	rows := sqlmock.NewRows([]string{"id"})
	for id := from; id >= through; id-- {
		rows.AddRow(id)
	}
	return rows
}

func TestUnknownReconcileScanReachesOlderThanFirstHundredAndWraps(t *testing.T) {
	svc, mock := onlineRolloutMockService(t)
	query := "ORDER BY id DESC LIMIT"
	mock.ExpectQuery(query).WillReturnRows(unknownScanRows(125, 26))
	first, err := svc.nextUnknownReconcileScanPage(context.Background(), []string{"toutiao"})
	if err != nil || len(first) != 100 || first[0].ID != 125 || first[99].ID != 26 {
		t.Fatalf("first scan: len=%d err=%v", len(first), err)
	}
	mock.ExpectQuery("id < \\? ORDER BY id DESC LIMIT").WillReturnRows(unknownScanRows(25, 1))
	older, err := svc.nextUnknownReconcileScanPage(context.Background(), []string{"toutiao"})
	if err != nil || len(older) != 25 || older[0].ID != 25 || older[24].ID != 1 {
		t.Fatalf("older scan: len=%d err=%v", len(older), err)
	}
	mock.ExpectQuery("id < \\? ORDER BY id DESC LIMIT").WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectQuery(query).WillReturnRows(unknownScanRows(125, 26))
	wrapped, err := svc.nextUnknownReconcileScanPage(context.Background(), []string{"toutiao"})
	if err != nil || len(wrapped) != 100 || wrapped[0].ID != 125 {
		t.Fatalf("wrapped scan: len=%d err=%v", len(wrapped), err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
