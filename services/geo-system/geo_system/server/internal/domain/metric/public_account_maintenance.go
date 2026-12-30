package metric

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
)

const loginPhasePublicAccountMaintenance = "public_maintenance"

// publicAccountMaintenanceSessionTTL is longer than CheckHealth's own 45s
// timeout. It is only a crash safety net: the normal path always releases the
// durable lease immediately after the check finishes.
const publicAccountMaintenanceSessionTTL = 2 * time.Minute

// withLockedIdlePublicMetricAccount is the common multi-instance boundary for
// destructive public-pool maintenance. The platform_accounts row is the same
// mutex used by query claiming/enqueue and login session creation.
func (s *Service) withLockedIdlePublicMetricAccount(
	ctx context.Context,
	accountID int64,
	fn func(tx *gorm.DB, account *platformaccount.Account) error,
) error {
	if s == nil || s.repo == nil || s.accountsSvc == nil {
		return errors.New("metric public account maintenance unavailable")
	}
	if accountID <= 0 {
		return errors.New("account_id required")
	}
	return s.repo.DB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var account platformaccount.Account
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND tenant_id = 0 AND is_public_pool = 1", accountID).
			First(&account).Error; err != nil {
			return err
		}
		if err := ensurePublicMetricAccountIdle(tx, accountID); err != nil {
			return err
		}
		return fn(tx, &account)
	})
}

func ensurePublicMetricAccountIdle(tx *gorm.DB, accountID int64) error {
	var queryCount int64
	if err := tx.Model(&Query{}).
		Where("account_id = ? AND status IN ?", accountID, []string{QueryStatusPending, QueryStatusRunning}).
		Count(&queryCount).Error; err != nil {
		return err
	}
	if queryCount > 0 {
		return ErrAccountBusy
	}

	var metricSessionCount int64
	if err := tx.Model(&LoginSession{}).
		Where("target_account_id = ? AND status IN ?", accountID, []string{LoginStatusWaiting, LoginStatusScanned}).
		Count(&metricSessionCount).Error; err != nil {
		return err
	}
	if metricSessionCount > 0 {
		return ErrAccountManualBrowsing
	}

	var desktopSessionCount int64
	if err := tx.Table("desktop_login_sessions").
		Where("target_account_id = ? AND mode IN ? AND status IN ?", accountID,
			[]string{"relogin", "open"},
			[]string{"waiting_credentials", "uploaded", "validating", "confirmation_required"}).
		Count(&desktopSessionCount).Error; err != nil {
		return err
	}
	if desktopSessionCount > 0 {
		return ErrAccountManualBrowsing
	}
	return nil
}

// UpdatePublicMetricAccount serializes cookie/name replacement with every
// tenant query and login flow. Context eviction happens while the account-row
// lock is still held, so a local worker cannot claim the account between the
// credential commit and eviction. Credential-digest context keys protect the
// equivalent boundary across server instances.
func (s *Service) UpdatePublicMetricAccount(ctx context.Context, in platformaccount.SaveInput) (*platformaccount.Account, error) {
	if in.ID <= 0 || in.TenantID != 0 || in.IsPublicPool != 1 {
		return nil, errors.New("invalid public metric account scope")
	}
	var saved *platformaccount.Account
	err := s.withLockedIdlePublicMetricAccount(ctx, in.ID, func(tx *gorm.DB, _ *platformaccount.Account) error {
		var err error
		saved, err = s.accountsSvc.SaveInTx(tx, in)
		if err != nil {
			return err
		}
		return s.discardAccountContextsAfterCredentialCommit(in.ID)
	})
	return saved, err
}

// SetPublicMetricAccountStatus changes operator state only while the account is
// idle. Cached local contexts are removed as defense in depth when an operator
// bans, expires, or resets an account.
func (s *Service) SetPublicMetricAccountStatus(ctx context.Context, accountID int64, status string) error {
	return s.withLockedIdlePublicMetricAccount(ctx, accountID, func(tx *gorm.DB, _ *platformaccount.Account) error {
		if err := s.accountsSvc.SetPublicStatusInTx(tx, accountID, status); err != nil {
			return err
		}
		return s.discardAccountContextsAfterCredentialCommit(accountID)
	})
}

// DeletePublicMetricAccount soft-deletes only an idle central public-pool row.
func (s *Service) DeletePublicMetricAccount(ctx context.Context, accountID int64) error {
	return s.withLockedIdlePublicMetricAccount(ctx, accountID, func(tx *gorm.DB, _ *platformaccount.Account) error {
		if err := s.accountsSvc.DeletePublicInTx(tx, accountID); err != nil {
			return err
		}
		return s.discardAccountContextsAfterCredentialCommit(accountID)
	})
}

func (s *Service) acquirePublicMetricAccountMaintenanceLease(ctx context.Context, actorID, accountID int64) (*LoginSession, error) {
	if actorID <= 0 {
		return nil, errors.New("actor_user_id required")
	}
	var lease *LoginSession
	err := s.withLockedIdlePublicMetricAccount(ctx, accountID, func(tx *gorm.DB, account *platformaccount.Account) error {
		now := time.Now()
		lease = &LoginSession{
			TenantID:        0,
			PlatformCode:    account.PlatformCode,
			AccountID:       accountID,
			TargetAccountID: accountID,
			Status:          LoginStatusWaiting,
			Phase:           loginPhasePublicAccountMaintenance,
			ExpiresAt:       now.Add(publicAccountMaintenanceSessionTTL),
			Note:            "平台公共账号健康检测中",
			CreatedBy:       actorID,
			CreatedAt:       now,
			UpdatedAt:       now,
		}
		return tx.Create(lease).Error
	})
	return lease, err
}

func (s *Service) finishPublicMetricAccountMaintenanceLease(sessionID int64, succeeded bool) error {
	if s == nil || s.repo == nil || sessionID <= 0 {
		return nil
	}
	status := LoginStatusFailed
	note := "平台公共账号健康检测失败"
	if succeeded {
		status = LoginStatusSuccess
		note = "平台公共账号健康检测完成"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return s.repo.DB().WithContext(ctx).Model(&LoginSession{}).
		Where("id = ? AND tenant_id = 0 AND phase = ? AND status IN ?", sessionID,
			loginPhasePublicAccountMaintenance, []string{LoginStatusWaiting, LoginStatusScanned}).
		Updates(map[string]any{"status": status, "note": note, "updated_at": time.Now()}).Error
}

// CheckPublicMetricAccountHealth owns a durable global maintenance lease for
// the entire browser check. Query claiming, query enqueue and login flows see
// this row and wait/fail with the shared account-busy contract.
func (s *Service) CheckPublicMetricAccountHealth(ctx context.Context, actorID, accountID int64) (*platform.HealthReport, error) {
	lease, err := s.acquirePublicMetricAccountMaintenanceLease(ctx, actorID, accountID)
	if err != nil {
		return nil, err
	}
	report, checkErr := s.CheckHealth(ctx, 0, accountID)
	finishErr := s.finishPublicMetricAccountMaintenanceLease(lease.ID, checkErr == nil)
	if checkErr != nil {
		return nil, checkErr
	}
	if finishErr != nil {
		return nil, finishErr
	}
	return report, nil
}
