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

const manualSessionReleaseVersion = 1
const manualSessionClosingNote = "正在直接关闭,本次登录态不会保存"

// ManualSessionReleaseSnapshot contains no credentials, page data or raw note.
type ManualSessionReleaseSnapshot struct {
	ID              int64     `json:"id"`
	TenantID        int64     `json:"tenant_id"`
	TargetAccountID int64     `json:"target_account_id"`
	AccountID       int64     `json:"account_id"`
	ProxyID         int64     `json:"proxy_id"`
	PlatformCode    string    `json:"platform_code"`
	WorkerID        string    `json:"worker_id"`
	Status          string    `json:"status"`
	Phase           string    `json:"phase"`
	ManualConfirm   int8      `json:"manual_confirm"`
	NoteSHA256      string    `json:"note_sha256"`
	ExpiresAt       time.Time `json:"expires_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

type ManualSessionReleaseManifest struct {
	Version                    int                          `json:"version"`
	GeneratedAt                time.Time                    `json:"generated_at"`
	Session                    ManualSessionReleaseSnapshot `json:"session"`
	AbortUnconfirmedValidation bool                         `json:"abort_unconfirmed_validation"`
	SHA256                     string                       `json:"sha256"`
}

type ManualSessionReleaseResult struct {
	SessionID      int64  `json:"session_id"`
	OriginalStatus string `json:"original_status"`
	FinalStatus    string `json:"final_status"`
	ManifestSHA256 string `json:"manifest_sha256"`
	AlreadyApplied bool   `json:"already_applied"`
}

func readManualSessionReleaseSnapshot(db *gorm.DB, sessionID int64, lock bool) (ManualSessionReleaseSnapshot, error) {
	var row struct {
		ID, TenantID, TargetAccountID, AccountID, ProxyID int64
		PlatformCode, WorkerID, Status, Phase, Note       string
		ManualConfirm                                     int8
		ExpiresAt, UpdatedAt                              time.Time
	}
	q := db.Table("metric_login_sessions").
		Select("id, tenant_id, target_account_id, account_id, proxy_id, platform_code, worker_id, status, phase, manual_confirm, note, expires_at, updated_at").
		Where("id = ?", sessionID)
	if lock {
		q = q.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	if err := q.Take(&row).Error; err != nil {
		return ManualSessionReleaseSnapshot{}, err
	}
	noteHash := sha256.Sum256([]byte(row.Note))
	return ManualSessionReleaseSnapshot{
		ID: row.ID, TenantID: row.TenantID, TargetAccountID: row.TargetAccountID,
		AccountID: row.AccountID, ProxyID: row.ProxyID, PlatformCode: row.PlatformCode,
		WorkerID: row.WorkerID, Status: row.Status, Phase: row.Phase,
		ManualConfirm: row.ManualConfirm, NoteSHA256: hex.EncodeToString(noteHash[:]),
		ExpiresAt: row.ExpiresAt.UTC(), UpdatedAt: row.UpdatedAt.UTC(),
	}, nil
}

func manualSessionReleaseFinalStatus(s ManualSessionReleaseSnapshot, expectedWorker string, abortValidation bool) (string, error) {
	if s.ID <= 0 || s.TargetAccountID <= 0 || s.WorkerID == "" || s.WorkerID != expectedWorker ||
		s.Status != "waiting" || s.Phase != "manual_saving" {
		return "", fmt.Errorf("%w: session %d is not the expected stranded manual window", ErrManifestDrift, s.ID)
	}
	switch s.ManualConfirm {
	case 1:
		if abortValidation {
			break
		}
		return "success", nil
	case 0:
		closeHash := sha256.Sum256([]byte(manualSessionClosingNote))
		if s.NoteSHA256 == hex.EncodeToString(closeHash[:]) && !abortValidation {
			return "cancelled", nil
		}
		if s.NoteSHA256 != hex.EncodeToString(closeHash[:]) && abortValidation {
			return "cancelled", nil
		}
	}
	return "", fmt.Errorf("%w: session %d has no durable save or close intent", ErrManifestDrift, s.ID)
}

// BuildManualSessionReleaseManifest previews exactly one stranded session.
// Age alone never proves its browser process has exited.
func BuildManualSessionReleaseManifest(ctx context.Context, db *gorm.DB, sessionID int64, expectedWorker string) (*ManualSessionReleaseManifest, error) {
	return BuildManualSessionReleaseManifestWithAbort(ctx, db, sessionID, expectedWorker, false)
}

func BuildManualSessionReleaseManifestWithAbort(ctx context.Context, db *gorm.DB, sessionID int64, expectedWorker string,
	abortUnconfirmedValidation bool) (*ManualSessionReleaseManifest, error) {
	if db == nil || sessionID <= 0 || strings.TrimSpace(expectedWorker) == "" {
		return nil, errors.New("database, session ID and exact worker ID are required")
	}
	s, err := readManualSessionReleaseSnapshot(db.WithContext(ctx), sessionID, false)
	if err != nil {
		return nil, err
	}
	if _, err := manualSessionReleaseFinalStatus(s, expectedWorker, abortUnconfirmedValidation); err != nil {
		return nil, err
	}
	m := &ManualSessionReleaseManifest{Version: manualSessionReleaseVersion, GeneratedAt: time.Now().UTC(),
		Session: s, AbortUnconfirmedValidation: abortUnconfirmedValidation}
	m.SHA256, err = m.Digest()
	return m, err
}

func (m *ManualSessionReleaseManifest) Digest() (string, error) {
	if m == nil {
		return "", errors.New("manual session release manifest is nil")
	}
	copy := *m
	copy.SHA256 = ""
	encoded, err := json.Marshal(copy)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:]), nil
}

func (m *ManualSessionReleaseManifest) VerifyDigest() error {
	if m == nil || m.Version != manualSessionReleaseVersion || len(m.SHA256) != 64 {
		return errors.New("unsupported or incomplete manual session release manifest")
	}
	actual, err := m.Digest()
	if err != nil {
		return err
	}
	if actual != m.SHA256 {
		return errors.New("manual session release manifest SHA-256 mismatch")
	}
	_, err = manualSessionReleaseFinalStatus(m.Session, m.Session.WorkerID, m.AbortUnconfirmedValidation)
	return err
}

// ApplyManualSessionRelease is an exceptional, externally approved recovery.
// It changes only one manual session and writes an immutable audit atomically.
func ApplyManualSessionRelease(ctx context.Context, db *gorm.DB, m *ManualSessionReleaseManifest,
	confirmHash, backupHash, operatorName, exitEvidence string) (*ManualSessionReleaseResult, error) {
	if err := m.VerifyDigest(); err != nil {
		return nil, err
	}
	if db == nil || confirmHash != m.SHA256 {
		return nil, errors.New("database or confirmed SHA-256 differs from manifest")
	}
	if _, err := hex.DecodeString(backupHash); err != nil || len(backupHash) != 64 {
		return nil, errors.New("verified 64-character backup SHA-256 is required")
	}
	operatorName, exitEvidence = strings.TrimSpace(operatorName), strings.TrimSpace(exitEvidence)
	if operatorName == "" || len(operatorName) > 100 || exitEvidence == "" || len(exitEvidence) > 500 {
		return nil, errors.New("operator and old Go/Chrome process-exit evidence are required")
	}
	result := &ManualSessionReleaseResult{SessionID: m.Session.ID, OriginalStatus: m.Session.Status, ManifestSHA256: m.SHA256}
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return applyManualSessionReleaseLocked(tx, m, backupHash, operatorName, exitEvidence, result)
	})
	return result, err
}

func applyManualSessionReleaseLocked(tx *gorm.DB, m *ManualSessionReleaseManifest,
	backupHash, operatorName, exitEvidence string, result *ManualSessionReleaseResult) error {
	// Match query admission and manual creation lock order. The command still
	// requires all schedulers and the old browser owner to be stopped.
	var gate struct{ ID int64 }
	if err := tx.Table("metric_query_dispatch_gate").Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("id = 1").Take(&gate).Error; err != nil {
		return fmt.Errorf("metric dispatch migration required: %w", err)
	}
	var audit struct {
		SessionID   int64
		WorkerID    string
		FinalStatus string
	}
	err := tx.Table("metric_manual_session_release_audits").
		Select("session_id, worker_id, final_status").Where("manifest_hash = ?", m.SHA256).Take(&audit).Error
	if err == nil {
		if audit.SessionID != m.Session.ID || audit.WorkerID != m.Session.WorkerID {
			return errors.New("manual session audit hash collision or mismatch")
		}
		result.FinalStatus, result.AlreadyApplied = audit.FinalStatus, true
		return nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	live, err := readManualSessionReleaseSnapshot(tx, m.Session.ID, true)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(live, m.Session) {
		return ErrManifestDrift
	}
	finalStatus, err := manualSessionReleaseFinalStatus(live, m.Session.WorkerID, m.AbortUnconfirmedValidation)
	if err != nil {
		return err
	}
	return persistManualSessionRelease(tx, m, live, finalStatus, backupHash, operatorName, exitEvidence, result)
}

func persistManualSessionRelease(tx *gorm.DB, m *ManualSessionReleaseManifest, live ManualSessionReleaseSnapshot,
	finalStatus, backupHash, operatorName, exitEvidence string, result *ManualSessionReleaseResult) error {
	if err := tx.Table("metric_manual_session_release_audits").Create(map[string]any{
		"manifest_hash": m.SHA256, "session_id": live.ID, "tenant_id": live.TenantID,
		"target_account_id": live.TargetAccountID, "worker_id": live.WorkerID,
		"original_status": live.Status, "original_phase": live.Phase,
		"manual_confirm": live.ManualConfirm, "abort_unconfirmed_validation": m.AbortUnconfirmedValidation,
		"final_status":  finalStatus,
		"backup_sha256": backupHash, "operator_name": operatorName,
		"exit_evidence": exitEvidence,
	}).Error; err != nil {
		return err
	}
	note := "手动操作已取消（人工确认旧浏览器退出）"
	patch := map[string]any{"status": finalStatus, "note": note, "updated_at": time.Now()}
	if finalStatus == "success" {
		patch["account_id"] = live.TargetAccountID
		patch["note"] = "登录态已保存（人工确认旧浏览器退出）"
	}
	updated := tx.Table("metric_login_sessions").
		Where("id = ? AND status = ? AND phase = ? AND manual_confirm = ? AND worker_id = ? AND target_account_id = ?",
			live.ID, live.Status, live.Phase, live.ManualConfirm, live.WorkerID, live.TargetAccountID).
		Updates(patch)
	if updated.Error != nil {
		return updated.Error
	}
	if updated.RowsAffected != 1 {
		return ErrManifestDrift
	}
	result.FinalStatus = finalStatus
	return nil
}
