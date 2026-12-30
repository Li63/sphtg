package pricing

import (
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/domain/credit"
)

func TestEnsureCreditEnough(t *testing.T) {
	for _, tc := range []struct {
		name      string
		available int64
		queryErr  error
		priceErr  error
		wantShort bool
	}{
		{name: "zero balance", wantShort: true},
		{name: "below whole batch", available: 14, wantShort: true},
		{name: "exactly enough", available: 15},
		{name: "balance query fails", queryErr: errors.New("database unavailable")},
		{name: "price query fails", priceErr: errors.New("pricing unavailable")},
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
			mock.ExpectQuery("FROM `organizations`").WillReturnRows(sqlmock.NewRows([]string{"parent_agent_id"}).AddRow(0))
			price := mock.ExpectQuery("FROM `credit_pricing`")
			if tc.priceErr != nil {
				price.WillReturnError(tc.priceErr)
			} else {
				price.WillReturnRows(sqlmock.NewRows([]string{"amount"}).AddRow(5))
				balance := mock.ExpectQuery("FROM `credit_balances`")
				if tc.queryErr != nil {
					balance.WillReturnError(tc.queryErr)
				} else {
					balance.WillReturnRows(sqlmock.NewRows([]string{"credits"}).AddRow(tc.available))
				}
			}

			svc := NewService(db, nil, credit.NewService(db, nil, nil, nil), nil)
			err = svc.EnsureCreditEnough(7, ActionArticle, 3)
			var shortage *CreditShortfall
			switch {
			case tc.wantShort:
				if !errors.As(err, &shortage) || shortage.Required != 15 || shortage.Available != tc.available || !errors.Is(err, ErrInsufficientCredits) {
					t.Fatalf("shortage = %v, want required 15 available %d", err, tc.available)
				}
			case tc.queryErr != nil || tc.priceErr != nil:
				if !errors.Is(err, ErrCreditPreflight) || errors.Is(err, ErrInsufficientCredits) {
					t.Fatalf("query failure = %v", err)
				}
			case err != nil:
				t.Fatalf("exact balance rejected: %v", err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestCreditBalanceCanChangeAfterPreflight(t *testing.T) {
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
	mock.ExpectQuery("FROM `organizations`").WillReturnRows(sqlmock.NewRows([]string{"parent_agent_id"}).AddRow(0))
	mock.ExpectQuery("FROM `credit_pricing`").WillReturnRows(sqlmock.NewRows([]string{"amount"}).AddRow(5))
	mock.ExpectQuery("FROM `credit_balances`").WillReturnRows(sqlmock.NewRows([]string{"credits"}).AddRow(15))
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `credit_balances` SET .* WHERE tenant_id = \\? AND credits >= \\?").
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectRollback()

	credits := credit.NewService(db, nil, nil, nil)
	svc := NewService(db, nil, credits, nil)
	if err := svc.EnsureCreditEnough(7, ActionArticle, 3); err != nil {
		t.Fatalf("preflight rejected exact balance: %v", err)
	}
	tx := db.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	_, err = credits.DeductTx(tx, credit.TxnInput{TenantID: 7, Credits: 15})
	if !errors.Is(err, credit.ErrInsufficientCredits) {
		t.Fatalf("conditional debit after balance change = %v", err)
	}
	if err := tx.Rollback().Error; err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestCreditPriceForPreflightUsesAgentFallback(t *testing.T) {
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
	mock.ExpectQuery("FROM `organizations`").WillReturnRows(sqlmock.NewRows([]string{"parent_agent_id"}).AddRow(9))
	mock.ExpectQuery("FROM `credit_pricing`").WillReturnRows(sqlmock.NewRows([]string{"amount"}).AddRow(7))
	mock.ExpectQuery("FROM `credit_pricing`").WillReturnRows(sqlmock.NewRows([]string{"amount"}).AddRow(0))
	svc := NewService(db, nil, credit.NewService(db, nil, nil, nil), nil)
	price, err := svc.creditPriceForPreflight(7, ActionArticle)
	if err != nil || price != 7 {
		t.Fatalf("agent fallback price = %d, err = %v", price, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
