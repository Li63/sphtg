package maintenance

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const leaseReleaseManifestVersion = 1

// LeaseReleaseSnapshot deliberately excludes question text, answers and cookies.
// The owner and instance identify one exact browser execution, not an account.
type LeaseReleaseSnapshot struct {
	ID                 int64      `json:"id"`
	TaskID             int64      `json:"task_id"`
	TenantID           int64      `json:"tenant_id"`
	AccountID          int64      `json:"account_id"`
	Status             string     `json:"status"`
	DispatchOwner      string     `json:"dispatch_owner"`
	DispatchInstanceID string     `json:"dispatch_instance_id"`
	DispatchEngine     string     `json:"dispatch_engine"`
	StartedAt          *time.Time `json:"started_at,omitempty"`
	CompletedAt        *time.Time `json:"completed_at,omitempty"`
	HeartbeatAt        *time.Time `json:"heartbeat_at,omitempty"`
}

type LeaseReleaseManifest struct {
	Version     int                  `json:"version"`
	GeneratedAt time.Time            `json:"generated_at"`
	Query       LeaseReleaseSnapshot `json:"query"`
	SHA256      string               `json:"sha256"`
}

type LeaseReleaseResult struct {
	QueryID        int64  `json:"query_id"`
	OriginalStatus string `json:"original_status"`
	FinalStatus    string `json:"final_status"`
	ManifestSHA256 string `json:"manifest_sha256"`
	AlreadyApplied bool   `json:"already_applied"`
}

// BuildLeaseReleaseManifest reads one exact lease. It never decides that a
// browser has exited from a heartbeat age; that proof must come from a human.
func BuildLeaseReleaseManifest(ctx context.Context, db *gorm.DB, queryID int64, expectedOwner, expectedInstance string) (*LeaseReleaseManifest, error) {
	if db == nil || queryID <= 0 || expectedOwner == "" {
		return nil, errors.New("database, query ID and nonempty expected owner are required")
	}
	q, err := readLeaseReleaseSnapshot(db.WithContext(ctx), queryID, false)
	if err != nil {
		return nil, err
	}
	if err := validateLeaseReleaseSnapshot(q, expectedOwner, expectedInstance); err != nil {
		return nil, err
	}
	m := &LeaseReleaseManifest{Version: leaseReleaseManifestVersion, GeneratedAt: time.Now().UTC(), Query: q}
	m.SHA256, err = m.Digest()
	return m, err
}

func readLeaseReleaseSnapshot(db *gorm.DB, queryID int64, lock bool) (LeaseReleaseSnapshot, error) {
	var q LeaseReleaseSnapshot
	query := db.Table("metric_queries").Select("id, task_id, tenant_id, account_id, status, dispatch_owner, dispatch_instance_id, dispatch_engine, started_at, completed_at, heartbeat_at").Where("id = ?", queryID)
	if lock {
		query = query.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	if err := query.Take(&q).Error; err != nil {
		return q, err
	}
	for _, p := range []**time.Time{&q.StartedAt, &q.CompletedAt, &q.HeartbeatAt} {
		if *p != nil {
			normalized := (**p).UTC()
			*p = &normalized
		}
	}
	return q, nil
}

func validateLeaseReleaseSnapshot(q LeaseReleaseSnapshot, expectedOwner, expectedInstance string) error {
	if q.DispatchOwner == "" || q.DispatchOwner != expectedOwner || q.DispatchInstanceID != expectedInstance {
		return fmt.Errorf("%w: query %d lease owner or instance differs", ErrManifestDrift, q.ID)
	}
	switch q.Status {
	case "running", "done", "failed", "skipped":
		return nil
	default:
		return fmt.Errorf("query %d status %q does not own a releasable lease", q.ID, q.Status)
	}
}

func (m *LeaseReleaseManifest) Digest() (string, error) {
	copy := *m
	copy.SHA256 = ""
	encoded, err := json.Marshal(copy)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:]), nil
}

func (m *LeaseReleaseManifest) VerifyDigest() error {
	if m == nil || m.Version != leaseReleaseManifestVersion || len(m.SHA256) != 64 {
		return errors.New("unsupported or incomplete lease release manifest")
	}
	actual, err := m.Digest()
	if err != nil {
		return err
	}
	if actual != m.SHA256 {
		return errors.New("lease release manifest SHA-256 mismatch")
	}
	return validateLeaseReleaseSnapshot(m.Query, m.Query.DispatchOwner, m.Query.DispatchInstanceID)
}

// ApplyLeaseRelease runs only after the CLI verified the backup and explicit
// human confirmations. A running query becomes failed/unknown and is never
// returned to pending; a terminal query keeps its result and only loses its
// stale browser lease. The audit and mutation commit together.
func ApplyLeaseRelease(ctx context.Context, db *gorm.DB, m *LeaseReleaseManifest, confirmHash, backupHash, operatorName, exitEvidence string) (*LeaseReleaseResult, error) {
	if err := m.VerifyDigest(); err != nil {
		return nil, err
	}
	if db == nil || confirmHash != m.SHA256 {
		return nil, errors.New("database or --confirm-sha256 does not match lease release manifest")
	}
	if _, err := hex.DecodeString(backupHash); err != nil || len(backupHash) != 64 {
		return nil, errors.New("verified 64-character backup SHA-256 is required")
	}
	operatorName, exitEvidence = strings.TrimSpace(operatorName), strings.TrimSpace(exitEvidence)
	if operatorName == "" || len(operatorName) > 100 || exitEvidence == "" || len(exitEvidence) > 500 {
		return nil, errors.New("operator and process-exit evidence are required within audit field limits")
	}
	result := &LeaseReleaseResult{QueryID: m.Query.ID, OriginalStatus: m.Query.Status, ManifestSHA256: m.SHA256}
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Match the lock order used by scheduler admissions. The command still
		// requires all schedulers stopped; this gate only covers a stray claim
		// during our transaction, not an executor process outside the database.
		var gate struct{ ID int64 }
		if err := tx.Table("metric_query_dispatch_gate").Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = 1").Take(&gate).Error; err != nil {
			return fmt.Errorf("metric dispatch migration required: %w", err)
		}
		var audit struct {
			QueryID            int64
			DispatchOwner      string
			DispatchInstanceID string
			FinalStatus        string
		}
		err := tx.Table("metric_query_lease_release_audits").Select("query_id, dispatch_owner, dispatch_instance_id, final_status").Where("manifest_hash = ?", m.SHA256).Take(&audit).Error
		if err == nil {
			if audit.QueryID != m.Query.ID || audit.DispatchOwner != m.Query.DispatchOwner || audit.DispatchInstanceID != m.Query.DispatchInstanceID {
				return errors.New("lease release audit hash collision or mismatch")
			}
			result.FinalStatus, result.AlreadyApplied = audit.FinalStatus, true
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		live, err := readLeaseReleaseSnapshot(tx, m.Query.ID, true)
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(live, m.Query) {
			return ErrManifestDrift
		}
		if err := validateLeaseReleaseSnapshot(live, m.Query.DispatchOwner, m.Query.DispatchInstanceID); err != nil {
			return err
		}
		finalStatus := live.Status
		patch := map[string]any{"dispatch_owner": "", "dispatch_instance_id": "", "heartbeat_at": nil}
		if live.Status == "running" {
			finalStatus = "failed"
			patch["status"] = finalStatus
			patch["error"] = "管理员已确认旧执行器退出；询问发送结果不明，本次不自动重发"
			patch["failure_stage"] = "worker_interrupted"
			patch["failure_reason"] = "result_unknown"
			patch["dispatch_state"] = "unknown"
			patch["completed_at"] = time.Now()
		}
		if err := tx.Table("metric_query_lease_release_audits").Create(map[string]any{
			"manifest_hash": m.SHA256, "query_id": live.ID, "task_id": live.TaskID,
			"tenant_id": live.TenantID, "account_id": live.AccountID,
			"dispatch_owner": live.DispatchOwner, "dispatch_instance_id": live.DispatchInstanceID,
			"dispatch_engine": live.DispatchEngine, "original_status": live.Status,
			"final_status": finalStatus, "backup_sha256": backupHash,
			"operator_name": operatorName, "exit_evidence": exitEvidence,
		}).Error; err != nil {
			return err
		}
		updated := tx.Table("metric_queries").Where("id = ? AND status = ? AND dispatch_owner = ? AND dispatch_instance_id = ?",
			live.ID, live.Status, live.DispatchOwner, live.DispatchInstanceID).Updates(patch)
		if updated.Error != nil {
			return updated.Error
		}
		if updated.RowsAffected != 1 {
			return ErrManifestDrift
		}
		result.FinalStatus = finalStatus
		return nil
	})
	return result, err
}
