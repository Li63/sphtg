package metric

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// TestLoginSessionAndQueryClaimAreMutuallyExclusiveMySQL exercises the real
// InnoDB row-lock boundary. Whichever operation claims the account first may
// proceed; the other must fail before a login worker can replace credentials
// underneath an active Ask.
func TestLoginSessionAndQueryClaimAreMutuallyExclusiveMySQL(t *testing.T) {
	dsn := os.Getenv("GEO_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("set GEO_TEST_MYSQL_DSN to run login/query concurrency test")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	for _, model := range []any{&LoginSession{}, &Query{}, &Task{}, &platformaccount.Account{}} {
		_ = db.Migrator().DropTable(model)
	}
	if err := db.AutoMigrate(&platformaccount.Account{}, &Task{}, &Query{}, &LoginSession{}); err != nil {
		t.Fatal(err)
	}
	repo := NewRepository(db)

	newPair := func(label string) (*platformaccount.Account, *Query, *LoginSession) {
		t.Helper()
		account := &platformaccount.Account{
			TenantID: 701, PlatformCode: "doubao", AccountName: label,
			CookiesCipher: "credential", CredentialVersion: 1,
		}
		if err := db.Create(account).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Session(&gorm.Session{SkipHooks: true}).Create(&Task{
			ID: account.ID, TenantID: account.TenantID, Name: label,
			Platforms: "doubao", Status: TaskStatusRunning,
		}).Error; err != nil {
			t.Fatal(err)
		}
		query := &Query{
			TaskID: account.ID, TenantID: account.TenantID, QuestionID: account.ID,
			PlatformCode: account.PlatformCode, AccountID: account.ID, Status: QueryStatusPending,
		}
		if err := db.Create(query).Error; err != nil {
			t.Fatal(err)
		}
		session := &LoginSession{
			TenantID: account.TenantID, PlatformCode: account.PlatformCode,
			TargetAccountID: account.ID, Status: LoginStatusWaiting,
			Phase: LoginPhaseInteractiveLogin, ExpiresAt: time.Now().Add(time.Minute),
		}
		return account, query, session
	}

	t.Run("running query rejects relogin", func(t *testing.T) {
		_, query, session := newPair("running-first")
		if err := repo.SetQueryRunning(context.Background(), query.ID); err != nil {
			t.Fatal(err)
		}
		if err := repo.CreateLoginSession(context.Background(), session); !errors.Is(err, ErrAccountBusy) {
			t.Fatalf("CreateLoginSession error=%v, want ErrAccountBusy", err)
		}
	})

	t.Run("active relogin rejects query claim", func(t *testing.T) {
		_, query, session := newPair("login-first")
		if err := repo.CreateLoginSession(context.Background(), session); err != nil {
			t.Fatal(err)
		}
		if err := repo.SetQueryRunning(context.Background(), query.ID); !errors.Is(err, ErrAccountManualBrowsing) {
			t.Fatalf("SetQueryRunning error=%v, want active-session rejection", err)
		}
	})

	for i := 0; i < 8; i++ {
		t.Run(fmt.Sprintf("race-%d", i), func(t *testing.T) {
			account, query, session := newPair(fmt.Sprintf("race-%d", i))
			blocker := db.Begin()
			if blocker.Error != nil {
				t.Fatal(blocker.Error)
			}
			var locked platformaccount.Account
			if err := blocker.Select("id").Clauses(clause.Locking{Strength: "UPDATE"}).First(&locked, account.ID).Error; err != nil {
				_ = blocker.Rollback().Error
				t.Fatal(err)
			}

			started := make(chan struct{}, 2)
			queryResult := make(chan error, 1)
			loginResult := make(chan error, 1)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			go func() {
				started <- struct{}{}
				queryResult <- repo.SetQueryRunning(ctx, query.ID)
			}()
			go func() {
				started <- struct{}{}
				loginResult <- repo.CreateLoginSession(ctx, session)
			}()
			<-started
			<-started
			// Give both transactions a chance to reach the account mutex.
			time.Sleep(50 * time.Millisecond)
			if err := blocker.Commit().Error; err != nil {
				t.Fatal(err)
			}

			queryErr := <-queryResult
			loginErr := <-loginResult
			queryWon := queryErr == nil && errors.Is(loginErr, ErrAccountBusy)
			loginWon := loginErr == nil && errors.Is(queryErr, ErrAccountManualBrowsing)
			if !queryWon && !loginWon {
				t.Fatalf("mutual exclusion failed: query=%v login=%v", queryErr, loginErr)
			}
		})
	}
}
