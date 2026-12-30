package platformaccount

import (
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

func TestSetAccountNameZeroChangedRows(t *testing.T) {
	for _, tc := range []struct {
		name         string
		tenantID     int64
		changedRows  int64
		accountFound bool
		wantNotFound bool
	}{
		{name: "same name remains valid", tenantID: 7, accountFound: true},
		{name: "missing account", tenantID: 7, wantNotFound: true},
		{name: "other tenant account", tenantID: 8, wantNotFound: true},
		{name: "changed name", tenantID: 7, changedRows: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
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

			const accountID int64 = 11
			mock.ExpectBegin()
			mock.ExpectExec("UPDATE `platform_accounts` SET .* WHERE tenant_id = \\? AND id = \\?").
				WithArgs("existing name", sqlmock.AnyArg(), tc.tenantID, accountID).
				WillReturnResult(sqlmock.NewResult(0, tc.changedRows))
			if tc.changedRows == 0 {
				rows := sqlmock.NewRows([]string{"id"})
				if tc.accountFound {
					rows.AddRow(accountID)
				}
				mock.ExpectQuery("SELECT .* FROM `platform_accounts` WHERE \\(tenant_id = \\? AND id = \\?\\) AND .*deleted_at.*").
					WithArgs(tc.tenantID, accountID, 1).WillReturnRows(rows)
			}
			if tc.wantNotFound {
				mock.ExpectRollback()
			} else {
				mock.ExpectCommit()
			}

			tx := db.Begin()
			if tx.Error != nil {
				t.Fatal(tx.Error)
			}
			err = NewService(db, nil).SetAccountNameInTx(tx, tc.tenantID, accountID, "existing name")
			if tc.wantNotFound {
				if !errors.Is(err, gorm.ErrRecordNotFound) {
					t.Fatalf("SetAccountName error = %v, want record not found", err)
				}
				if err := tx.Rollback().Error; err != nil {
					t.Fatal(err)
				}
			} else if err != nil {
				t.Fatalf("SetAccountName error = %v, want success", err)
			} else if err := tx.Commit().Error; err != nil {
				t.Fatal(err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
