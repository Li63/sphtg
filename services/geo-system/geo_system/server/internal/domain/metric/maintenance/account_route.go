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

// AccountRouteManifest deliberately contains no credentials or proxy password.
// It pins one account, its current route and every still-pending query count.
type AccountRouteManifest struct {
	Version           int       `json:"version"`
	GeneratedAt       time.Time `json:"generated_at"`
	AccountID         int64     `json:"account_id"`
	TenantID          int64     `json:"tenant_id"`
	PlatformCode      string    `json:"platform_code"`
	CredentialVersion uint64    `json:"credential_version"`
	AccountStatus     string    `json:"account_status"`
	SourceProxyID     int64     `json:"source_proxy_id"`
	SourcePinned      bool      `json:"source_pinned"`
	TargetProxyID     int64     `json:"target_proxy_id"`
	PendingQueries    int64     `json:"pending_queries"`
	SHA256            string    `json:"sha256"`
}

func (m *AccountRouteManifest) Digest() (string, error) {
	copy := *m
	copy.SHA256 = ""
	b, err := json.Marshal(copy)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

func (m *AccountRouteManifest) Verify() error {
	if m == nil || m.Version != 1 || len(m.SHA256) != 64 {
		return errors.New("invalid metric account route manifest")
	}
	hash, err := m.Digest()
	if err != nil || hash != m.SHA256 {
		return errors.New("metric account route manifest SHA-256 mismatch")
	}
	return nil
}

func readAccountRoute(ctx context.Context, db *gorm.DB, accountID, targetProxyID int64) (*AccountRouteManifest, error) {
	if db == nil || accountID <= 0 || targetProxyID <= 0 {
		return nil, errors.New("account and target proxy are required")
	}
	var account struct {
		ID                int64
		TenantID          int64
		PlatformCode      string
		IsPublicPool      int8
		CredentialVersion uint64
		Status            string
	}
	if err := db.WithContext(ctx).Table("platform_accounts").
		Select("id, tenant_id, platform_code, is_public_pool, credential_version, status").
		Where("id = ? AND deleted_at IS NULL", accountID).Take(&account).Error; err != nil {
		return nil, err
	}
	var org struct {
		ID             int64
		ProxyDedicated int8
	}
	if err := db.WithContext(ctx).Table("organizations").Select("id, proxy_dedicated").
		Where("org_type = 'internal' AND deleted_at IS NULL").Order("id ASC").Take(&org).Error; err != nil {
		return nil, err
	}
	if account.TenantID != org.ID || account.IsPublicPool != 0 || org.ProxyDedicated != 0 {
		return nil, errors.New("only shared-route central operator accounts may be migrated")
	}
	var target struct {
		ID        int64
		Status    string
		Enabled   int8
		ExpiresAt *time.Time
	}
	if err := db.WithContext(ctx).Table("proxy_pool").
		Select("id, status, enabled, expires_at").Where("id = ? AND deleted_at IS NULL", targetProxyID).
		Take(&target).Error; err != nil {
		return nil, err
	}
	if target.Status != "healthy" || target.Enabled != 1 || (target.ExpiresAt != nil && !time.Now().Before(*target.ExpiresAt)) {
		return nil, errors.New("target proxy is not healthy and enabled")
	}
	m := &AccountRouteManifest{Version: 1, AccountID: account.ID, TenantID: account.TenantID,
		PlatformCode: account.PlatformCode, CredentialVersion: account.CredentialVersion,
		AccountStatus: account.Status, TargetProxyID: targetProxyID}
	var binding struct{ ProxyID int64 }
	err := db.WithContext(ctx).Table("proxy_assignments").Select("proxy_id").
		Where("platform_code = ? AND account_id = ?", account.PlatformCode, account.ID).Take(&binding).Error
	if err == nil {
		m.SourcePinned = true
		m.SourceProxyID = binding.ProxyID
	} else if errors.Is(err, gorm.ErrRecordNotFound) {
		if err := db.WithContext(ctx).Table("proxy_assignments").Select("proxy_id").
			Where("platform_code = '*tenant-shared*' AND account_id = ?", account.TenantID).
			Take(&binding).Error; err != nil {
			return nil, fmt.Errorf("operator tenant route unavailable: %w", err)
		}
		m.SourceProxyID = binding.ProxyID
	} else {
		return nil, err
	}
	if m.SourceProxyID == targetProxyID {
		return nil, errors.New("account already uses target proxy")
	}
	if err := db.WithContext(ctx).Table("metric_queries").Where("account_id = ? AND status = 'pending'", accountID).
		Count(&m.PendingQueries).Error; err != nil {
		return nil, err
	}
	var busy int64
	if err := db.WithContext(ctx).Table("metric_queries").
		Where("account_id = ? AND (status = 'running' OR dispatch_owner <> '')", accountID).Count(&busy).Error; err != nil {
		return nil, err
	}
	if busy > 0 {
		return nil, errors.New("account still has an executing or protected query")
	}
	busy = 0
	if err := db.WithContext(ctx).Table("metric_login_sessions").
		Where("target_account_id = ? AND status IN ('waiting','scanned')", accountID).Count(&busy).Error; err != nil {
		return nil, err
	}
	if busy > 0 {
		return nil, errors.New("account has an active browser or health session")
	}
	busy = 0
	if err := db.WithContext(ctx).Table("desktop_login_sessions").
		Where("target_account_id = ? AND mode IN ('relogin','open') AND status IN ('waiting_credentials','uploaded','validating','confirmation_required')", accountID).
		Count(&busy).Error; err != nil {
		return nil, err
	}
	if busy > 0 {
		return nil, errors.New("account has an active desktop login session")
	}
	return m, nil
}

func BuildAccountRouteManifest(ctx context.Context, db *gorm.DB, accountID, targetProxyID int64) (*AccountRouteManifest, error) {
	m, err := readAccountRoute(ctx, db, accountID, targetProxyID)
	if err != nil {
		return nil, err
	}
	m.GeneratedAt = time.Now().UTC()
	m.SHA256, err = m.Digest()
	return m, err
}

// ApplyAccountRouteMigration requires an independently verified login check on
// the target proxy. The caller must stop all metric dispatchers and browser
// workers before validation. A snapshot mismatch fails without changing route.
func ApplyAccountRouteMigration(ctx context.Context, db *gorm.DB, m *AccountRouteManifest,
	confirmHash, backupHash, operatorName string, validate func(context.Context, int64, int64) error) error {
	if err := m.Verify(); err != nil {
		return err
	}
	if db == nil || confirmHash != m.SHA256 || validate == nil || len(backupHash) != 64 {
		return errors.New("route migration confirmation, backup hash or validator missing")
	}
	if _, err := hex.DecodeString(backupHash); err != nil {
		return errors.New("invalid backup SHA-256")
	}
	operatorName = strings.TrimSpace(operatorName)
	if operatorName == "" || len(operatorName) > 100 {
		return errors.New("operator identity required")
	}
	// Validate before taking the global admission lock; an online caller must
	// still stop all schedulers, and the transaction rechecks every snapshot.
	if err := validate(ctx, m.AccountID, m.TargetProxyID); err != nil {
		return fmt.Errorf("target proxy login check failed: %w", err)
	}
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var gate struct{ ID int64 }
		if err := tx.Table("metric_query_dispatch_gate").Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = 1").Take(&gate).Error; err != nil {
			return err
		}
		var account struct{ ID int64 }
		if err := tx.Table("platform_accounts").Select("id").Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", m.AccountID).Take(&account).Error; err != nil {
			return err
		}
		live, err := readAccountRoute(ctx, tx, m.AccountID, m.TargetProxyID)
		if err != nil {
			return err
		}
		// GeneratedAt and digest are not live database fields.
		live.GeneratedAt, live.SHA256 = m.GeneratedAt, m.SHA256
		if !reflect.DeepEqual(live, m) {
			return ErrManifestDrift
		}
		if err := tx.Exec(`INSERT INTO proxy_assignments (platform_code, account_id, proxy_id, assigned_at, note)
			VALUES (?, ?, ?, NOW(), 'metric operator account route')
			ON DUPLICATE KEY UPDATE proxy_id = VALUES(proxy_id), assigned_at = VALUES(assigned_at), note = VALUES(note)`,
			m.PlatformCode, m.AccountID, m.TargetProxyID).Error; err != nil {
			return err
		}
		if err := tx.Exec(`UPDATE metric_queries SET proxy_id = ?
			WHERE account_id = ? AND status = 'pending' AND dispatch_owner = ''`,
			m.TargetProxyID, m.AccountID).Error; err != nil {
			return err
		}
		if err := tx.Exec(`UPDATE metric_query_waiters AS w
			JOIN metric_queries AS q ON q.id = w.query_id
			SET w.proxy_id = ?, w.next_eligible_at = NULL
			WHERE q.account_id = ? AND q.status = 'pending'`, m.TargetProxyID, m.AccountID).Error; err != nil {
			return err
		}
		return tx.Table("metric_account_route_audits").Create(map[string]any{
			"manifest_hash": m.SHA256, "account_id": m.AccountID, "tenant_id": m.TenantID,
			"platform_code": m.PlatformCode, "source_proxy_id": m.SourceProxyID,
			"target_proxy_id": m.TargetProxyID, "credential_version": m.CredentialVersion,
			"pending_queries": m.PendingQueries, "backup_sha256": backupHash,
			"operator_name": operatorName, "validated_at": time.Now(),
		}).Error
	})
}
