package metric

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"go.uber.org/zap"
)

// These tests use an isolated migrated MySQL database when
// TEST_MYSQL_ADMIN_DSN is available.
func TestStaleMetricManualSessionsAreAuditedWithoutReleaseMySQL(t *testing.T) {
	db := openMetricSchedulerMySQL(t)
	now := time.Now().Truncate(time.Second)
	seed := now.UnixNano() & 0x1fffffffffffffff
	rows := []*LoginSession{
		{TenantID: seed, PlatformCode: "doubao", TargetAccountID: seed + 1,
			Status: LoginStatusWaiting, Phase: LoginPhaseManualSaving, ManualConfirm: 1,
			ExpiresAt: now.Add(time.Minute), CreatedBy: seed, WorkerID: fmt.Sprintf("saved-%d", seed)},
		{TenantID: seed, PlatformCode: "doubao", TargetAccountID: seed + 2,
			Status: LoginStatusWaiting, Phase: LoginPhaseManualBrowse,
			ExpiresAt: now.Add(-time.Minute), CreatedBy: seed, WorkerID: fmt.Sprintf("expired-%d", seed)},
		{TenantID: seed, PlatformCode: "doubao", TargetAccountID: seed + 3,
			Status: LoginStatusWaiting, Phase: LoginPhaseManualBrowse,
			ExpiresAt: now.Add(time.Minute), CreatedBy: seed, WorkerID: fmt.Sprintf("fresh-%d", seed)},
	}
	if err := db.Create(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&LoginSession{}).Where("id = ?", rows[0].ID).
		UpdateColumn("updated_at", now.Add(-time.Minute)).Error; err != nil {
		t.Fatal(err)
	}
	stale, err := staleMetricManualSessions(db, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(stale) != 2 || stale[0].ID != rows[0].ID || stale[1].ID != rows[1].ID {
		t.Fatalf("stale sessions=%v, want saved and expired rows", stale)
	}
	for _, row := range rows {
		var current LoginSession
		if err := db.Where("id = ?", row.ID).Take(&current).Error; err != nil {
			t.Fatal(err)
		}
		if current.Status != LoginStatusWaiting || current.WorkerID != row.WorkerID {
			t.Fatalf("audit released or changed session %d: %+v", row.ID, current)
		}
	}
}

func TestForeignInstanceCannotCloseOrSaveManualSessionMySQL(t *testing.T) {
	db := openMetricSchedulerMySQL(t)
	sess := &LoginSession{TenantID: 98101, PlatformCode: "doubao", TargetAccountID: 98102,
		Status: LoginStatusWaiting, Phase: LoginPhaseManualBrowse,
		ExpiresAt: time.Now().Add(20 * time.Minute), CreatedBy: 98103, WorkerID: "remote-worker"}
	if err := db.Create(sess).Error; err != nil {
		t.Fatal(err)
	}
	foreign := &Service{repo: NewRepository(db), manualDone: map[int64]chan struct{}{}}
	if err := foreign.CloseManualBrowserSession(context.Background(), sess.TenantID, sess.CreatedBy, sess.ID); !errors.Is(err, ErrManualSessionBusy) {
		t.Fatalf("foreign close error=%v, want busy", err)
	}
	if _, err := foreign.SaveManualBrowserSession(context.Background(), sess.TenantID, sess.CreatedBy, sess.ID); !errors.Is(err, ErrManualSessionBusy) {
		t.Fatalf("foreign save error=%v, want busy", err)
	}
	var current LoginSession
	if err := db.Where("id = ?", sess.ID).Take(&current).Error; err != nil {
		t.Fatal(err)
	}
	if current.Status != LoginStatusWaiting || current.Phase != LoginPhaseManualBrowse || current.WorkerID != sess.WorkerID {
		t.Fatalf("foreign instance changed active session: %+v", current)
	}
}

func TestManualCloseTimeoutRetainsAccountUntilCleanupMySQL(t *testing.T) {
	db := openMetricSchedulerMySQL(t)
	sess := &LoginSession{TenantID: 98201, PlatformCode: "doubao", TargetAccountID: 98202,
		Status: LoginStatusWaiting, Phase: LoginPhaseManualBrowse,
		ExpiresAt: time.Now().Add(20 * time.Minute), CreatedBy: 98203, WorkerID: "local-worker"}
	if err := db.Create(sess).Error; err != nil {
		t.Fatal(err)
	}
	svc := &Service{repo: NewRepository(db), log: zap.NewNop(), manualDone: map[int64]chan struct{}{sess.ID: make(chan struct{})}}
	if err := svc.closeManualBrowserSession(context.Background(), sess.TenantID, sess.CreatedBy, sess.ID, 5*time.Millisecond); !errors.Is(err, ErrManualSessionBusy) {
		t.Fatalf("close timeout error=%v, want busy", err)
	}
	var current LoginSession
	if err := db.Where("id = ?", sess.ID).Take(&current).Error; err != nil {
		t.Fatal(err)
	}
	if current.Status != LoginStatusWaiting || current.Phase != LoginPhaseManualSaving ||
		current.ManualConfirm != 0 || current.Note != manualDirectCloseNote {
		t.Fatalf("timeout released or changed close marker: %+v", current)
	}
	// The worker may terminalize only after it has completed its cleanup.
	if err := svc.finalizeMetricManualSessionAfterCleanup(sess.ID, ""); err != nil {
		t.Fatal(err)
	}
	svc.finishMetricManualWorker(sess.ID, true, true)
	if !svc.waitMetricManualWorker(sess.ID, 5*time.Millisecond) {
		t.Fatal("cleaned worker did not signal completion")
	}
	if err := db.Where("id = ?", sess.ID).Take(&current).Error; err != nil {
		t.Fatal(err)
	}
	if current.Status != LoginStatusCancelled {
		t.Fatalf("cleaned close did not terminalize: %+v", current)
	}
}

func TestManualSaveTimeoutMarkerRemainsBlockingMySQL(t *testing.T) {
	db := openMetricSchedulerMySQL(t)
	sess := &LoginSession{TenantID: 98301, PlatformCode: "doubao", TargetAccountID: 98302,
		Status: LoginStatusWaiting, Phase: LoginPhaseManualSaving, ManualConfirm: 1,
		Note: "登录态已保存,正在关闭浏览器", ExpiresAt: time.Now().Add(20 * time.Minute),
		CreatedBy: 98303, WorkerID: "saving-worker"}
	if err := db.Create(sess).Error; err != nil {
		t.Fatal(err)
	}
	svc := &Service{repo: NewRepository(db), manualDone: map[int64]chan struct{}{sess.ID: make(chan struct{})}}
	if svc.waitMetricManualWorker(sess.ID, 5*time.Millisecond) {
		t.Fatal("unfinished worker was treated as clean")
	}
	var current LoginSession
	if err := db.Where("id = ?", sess.ID).Take(&current).Error; err != nil {
		t.Fatal(err)
	}
	if current.Status != LoginStatusWaiting || current.Phase != LoginPhaseManualSaving ||
		current.ManualConfirm != 1 || current.WorkerID != sess.WorkerID {
		t.Fatalf("save timeout marker drifted: %+v", current)
	}
	svc.finishMetricManualWorker(sess.ID, false, false)
	if svc.waitMetricManualWorker(sess.ID, 5*time.Millisecond) {
		t.Fatal("failed cleanup signalled completion")
	}
	// A second save can become successful only after its own cleanup has
	// completed. The first failed-cleanup session remains blocked.
	saved := &LoginSession{TenantID: 98301, PlatformCode: "doubao", TargetAccountID: 98312,
		Status: LoginStatusWaiting, Phase: LoginPhaseManualSaving, ManualConfirm: 1,
		Note: "登录态已保存,正在关闭浏览器", ExpiresAt: time.Now().Add(20 * time.Minute),
		CreatedBy: 98303, WorkerID: "cleaned-worker"}
	if err := db.Create(saved).Error; err != nil {
		t.Fatal(err)
	}
	svc.manualDone[saved.ID] = make(chan struct{})
	if err := svc.finalizeMetricManualSessionAfterCleanup(saved.ID, ""); err != nil {
		t.Fatal(err)
	}
	svc.finishMetricManualWorker(saved.ID, true, true)
	current = LoginSession{}
	if err := db.Where("id = ?", saved.ID).Take(&current).Error; err != nil {
		t.Fatal(err)
	}
	if current.Status != LoginStatusSuccess || current.AccountID != saved.TargetAccountID {
		t.Fatalf("cleaned save did not commit terminal state: %+v", current)
	}
}
