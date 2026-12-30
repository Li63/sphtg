package selfmedia

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"go.uber.org/zap"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
)

func TestStaleManualCleanupDrainsWorkerBeforeTerminalStateIntegration(t *testing.T) {
	dsn := os.Getenv("GEO_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("未设 GEO_TEST_MYSQL_DSN(真 MySQL),跳过集成测试")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name       string
		confirm    int8
		expiresAt  time.Time
		wantStatus string
		run        func(*Service, int64, time.Time)
	}{
		{
			name: "account targeted confirmed save", confirm: 1,
			expiresAt: time.Now().Add(time.Minute), wantStatus: LoginStatusSuccess,
			run: func(svc *Service, accountID int64, now time.Time) {
				svc.expireManualSessionsForAccount(accountID, now)
			},
		},
		{
			name: "periodic expired session", confirm: 0,
			expiresAt: time.Now().Add(-time.Minute), wantStatus: LoginStatusExpired,
			run: func(svc *Service, _ int64, _ time.Time) {
				svc.expireStaleManualBrowserSessions()
			},
		},
	}
	for i, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Now().Truncate(time.Second)
			seed := (now.UnixNano() & 0x1fffffffffffffff) + int64(i+1)*100
			row := selfmediaManualSessionFixture{
				ID: seed + 20, TenantID: seed, PlatformCode: "toutiao",
				TargetAccountID: seed + 1, Status: LoginStatusWaiting,
				Phase: LoginPhaseManualSaving, ManualConfirm: tc.confirm,
				ExpiresAt: &tc.expiresAt, CreatedBy: seed,
				WorkerID:  fmt.Sprintf("drain-%d", seed),
				CreatedAt: now.Add(-time.Minute), UpdatedAt: now.Add(-time.Minute),
			}
			if err := db.Create(&row).Error; err != nil {
				t.Fatal(err)
			}
			defer db.Delete(&selfmediaManualSessionFixture{}, row.ID)

			svc := &Service{
				db: db, log: zap.NewNop(),
				loginWorkers: map[int64]context.CancelFunc{},
				loginViewers: map[int64]*platform.ViewerSession{},
				manualDone:   map[int64]chan struct{}{},
			}
			workerCtx, cancelWorker := context.WithCancel(context.Background())
			defer cancelWorker()
			svc.registerLoginRuntime(row.ID, workerCtx, cancelWorker)
			svc.manualDone[row.ID] = make(chan struct{})

			finished := make(chan struct{})
			go func() {
				tc.run(svc, row.TargetAccountID, now)
				close(finished)
			}()
			select {
			case <-workerCtx.Done():
			case <-time.After(2 * time.Second):
				t.Fatal("cleanup did not cancel the stale worker")
			}

			var during selfmediaManualSessionFixture
			if err := db.First(&during, row.ID).Error; err != nil {
				t.Fatal(err)
			}
			if during.Status != LoginStatusWaiting || during.Phase != LoginPhaseManualSaving || during.Note != manualSessionCleanupNote {
				t.Fatalf("slot released before worker drain: %+v", during)
			}
			select {
			case <-finished:
				t.Fatal("cleanup returned before worker drain")
			default:
			}

			svc.finishManualWorker(row.ID)
			select {
			case <-finished:
			case <-time.After(2 * time.Second):
				t.Fatal("cleanup did not finish after worker drain")
			}
			svc.unregisterLoginRuntime(row.ID)

			var after selfmediaManualSessionFixture
			if err := db.First(&after, row.ID).Error; err != nil {
				t.Fatal(err)
			}
			if after.Status != tc.wantStatus {
				t.Fatalf("terminal status = %q, want %q", after.Status, tc.wantStatus)
			}
		})
	}
}

func TestReconcileSelfmediaManualSessionsIntegration(t *testing.T) {
	dsn := os.Getenv("GEO_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("未设 GEO_TEST_MYSQL_DSN(真 MySQL),跳过集成测试")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Truncate(time.Second)
	seed := now.UnixNano() & 0x1fffffffffffffff
	errRollback := errors.New("rollback selfmedia manual reconcile test")
	err = db.Transaction(func(tx *gorm.DB) error {
		rows := []*selfmediaManualSessionFixture{
			{ID: seed + 10, TenantID: seed, PlatformCode: "toutiao", TargetAccountID: seed + 1, Status: LoginStatusWaiting, Phase: LoginPhaseManualSaving, ManualConfirm: 1, ExpiresAt: timePtr(now.Add(time.Minute)), CreatedBy: seed, WorkerID: fmt.Sprintf("confirmed-%d", seed)},
			{ID: seed + 11, TenantID: seed, PlatformCode: "toutiao", TargetAccountID: seed + 2, Status: LoginStatusWaiting, Phase: LoginPhaseManualBrowse, ExpiresAt: timePtr(now.Add(-time.Minute)), CreatedBy: seed, WorkerID: fmt.Sprintf("expired-%d", seed)},
			{ID: seed + 12, TenantID: seed, PlatformCode: "toutiao", TargetAccountID: seed + 3, Status: LoginStatusWaiting, Phase: LoginPhaseManualSaving, ManualConfirm: 1, ExpiresAt: timePtr(now.Add(time.Minute)), CreatedBy: seed, WorkerID: fmt.Sprintf("fresh-%d", seed)},
		}
		if err := tx.Create(&rows).Error; err != nil {
			return err
		}
		if err := tx.Model(&LoginSession{}).Where("id = ?", rows[0].ID).
			UpdateColumn("updated_at", now.Add(-time.Minute)).Error; err != nil {
			return err
		}

		drainedConfirmed := make(chan struct{})
		drainedExpired := make(chan struct{})
		close(drainedConfirmed)
		close(drainedExpired)
		svc := &Service{db: tx, log: zap.NewNop(), manualDone: map[int64]chan struct{}{
			rows[0].ID: drainedConfirmed,
			rows[1].ID: drainedExpired,
		}}
		_, saved, expired, err := svc.reconcileStaleManualBrowserSessions(0, now)
		if err != nil {
			t.Fatal(err)
		}
		if saved != 1 || expired != 1 {
			t.Fatalf("saved=%d expired=%d, want 1/1", saved, expired)
		}
		var got []selfmediaManualSessionFixture
		if err := tx.Where("id IN ?", []int64{rows[0].ID, rows[1].ID, rows[2].ID}).Order("id").Find(&got).Error; err != nil {
			return err
		}
		byID := map[int64]selfmediaManualSessionFixture{}
		for _, row := range got {
			byID[row.ID] = row
		}
		if row := byID[rows[0].ID]; row.Status != LoginStatusSuccess || row.AccountID != row.TargetAccountID {
			t.Fatalf("confirmed row not recovered: %+v", row)
		}
		if row := byID[rows[1].ID]; row.Status != LoginStatusExpired {
			t.Fatalf("expired row not terminalized: %+v", row)
		}
		if row := byID[rows[2].ID]; row.Status != LoginStatusWaiting {
			t.Fatalf("fresh row changed: %+v", row)
		}
		if _, saved, expired, err = svc.reconcileStaleManualBrowserSessions(0, now); err != nil || saved != 0 || expired != 0 {
			t.Fatalf("second reconcile saved=%d expired=%d err=%v", saved, expired, err)
		}
		return errRollback
	})
	if !errors.Is(err, errRollback) {
		t.Fatalf("transaction: %v", err)
	}
}

func TestMissingLocalManualWorkerIsNotProofOfDrain(t *testing.T) {
	svc := &Service{manualDone: map[int64]chan struct{}{}}
	if svc.waitManualWorker(123, time.Millisecond) {
		t.Fatal("missing local worker handle may belong to another process and must remain fail-closed")
	}
}

func timePtr(t time.Time) *time.Time { return &t }

// Keep this fixture intentionally limited to pre-0195 columns so the
// reconciliation behavior can be verified independently from proxy_id
// migration coverage.
type selfmediaManualSessionFixture struct {
	ID              int64 `gorm:"primaryKey"`
	TenantID        int64
	PlatformCode    string
	AccountID       int64
	TargetAccountID int64
	Status          string
	Phase           string
	Note            string
	ManualConfirm   int8
	ExpiresAt       *time.Time
	WorkerID        string
	CreatedBy       int64
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

func (selfmediaManualSessionFixture) TableName() string { return "selfmedia_login_sessions" }
