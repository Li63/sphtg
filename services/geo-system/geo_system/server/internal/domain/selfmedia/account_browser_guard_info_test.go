package selfmedia

import (
	"testing"
	"time"
)

func TestOrphanAccountGuardInfoOnlyReportsRecoverableSlots(t *testing.T) {
	now := time.Now()
	activeUntil := now.Add(time.Minute)
	session := LoginSession{
		ID: 4975, TenantID: 20, TargetAccountID: 192,
		PlatformCode: "eastmoney", Status: LoginStatusWaiting,
		Phase: LoginPhaseManualSaving,
		WorkerID: "account-operation:transport-ambiguous:7166",
		ExpiresAt: &activeUntil,
	}
	if info := orphanAccountGuardInfo(session, now); info != nil {
		t.Fatalf("active lease reported as orphan: %+v", info)
	}
	session.ExpiresAt = nil
	info := orphanAccountGuardInfo(session, now)
	if info == nil || info.ID != 4975 || info.TenantID != 20 || info.AccountID != 192 ||
		info.RecordID != 7166 || info.Reason != "transport_ambiguous" {
		t.Fatalf("unexpected recovery summary: %+v", info)
	}
	session.WorkerID = "ordinary-manual-worker"
	if info := orphanAccountGuardInfo(session, now); info != nil {
		t.Fatalf("ordinary manual session reported as orphan: %+v", info)
	}
}
