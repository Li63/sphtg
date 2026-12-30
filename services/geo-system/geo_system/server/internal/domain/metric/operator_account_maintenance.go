package metric

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
)

const loginPhaseOperatorAccountMaintenance = "operator_maintenance"

// isCentralOperatorTenant distinguishes the platform's GEO checkup workspace
// from agent-owned presales workspaces. Only the former is shared with managed
// enterprise tasks; private enterprise and agent account behavior stays intact.
func (s *Service) isCentralOperatorTenant(tenantID int64) (bool, error) {
	if s == nil || s.tenants == nil || tenantID <= 0 {
		return false, nil
	}
	operatorOrgID, err := s.tenants.FindOperatorOrgID()
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return operatorOrgID == tenantID, nil
}

// acquireOperatorMetricAccountMaintenanceLease locks the account row used by
// query enqueue/claim, rejects any pending or running query globally, then
// leaves a durable login-session lease for the entire browser health check.
func (s *Service) acquireOperatorMetricAccountMaintenanceLease(ctx context.Context, tenantID, accountID int64) (*LoginSession, error) {
	return s.acquireOperatorMetricAccountMaintenanceLeaseWithTTL(ctx, tenantID, accountID, publicAccountMaintenanceSessionTTL, "平台 GEO 账号健康检测中")
}

func (s *Service) acquireOperatorMetricAccountMaintenanceLeaseWithTTL(ctx context.Context, tenantID, accountID int64, ttl time.Duration, note string) (*LoginSession, error) {
	if s == nil || s.repo == nil || s.accountsSvc == nil || tenantID <= 0 || accountID <= 0 {
		return nil, errors.New("operator account maintenance unavailable")
	}
	var lease *LoginSession
	err := s.repo.DB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockMetricAccountRows(tx, tenantID, []int64{accountID}); err != nil {
			return err
		}
		if err := ensurePublicMetricAccountIdle(tx, accountID); err != nil {
			return err
		}
		var account platformaccount.Account
		if err := tx.Where("id = ? AND tenant_id = ? AND is_public_pool = 0", accountID, tenantID).
			First(&account).Error; err != nil {
			return err
		}
		now := time.Now()
		lease = &LoginSession{
			TenantID: tenantID, PlatformCode: account.PlatformCode,
			AccountID: accountID, TargetAccountID: accountID,
			Status: LoginStatusWaiting, Phase: loginPhaseOperatorAccountMaintenance,
			ExpiresAt: now.Add(ttl),
			Note:      note, CreatedAt: now, UpdatedAt: now,
		}
		return tx.Create(lease).Error
	})
	return lease, err
}

func (s *Service) finishOperatorMetricAccountMaintenanceLease(tenantID, sessionID int64, succeeded bool) error {
	if s == nil || s.repo == nil || sessionID <= 0 {
		return nil
	}
	status := LoginStatusFailed
	note := "平台 GEO 账号健康检测失败"
	if succeeded {
		status = LoginStatusSuccess
		note = "平台 GEO 账号健康检测完成"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return s.repo.DB().WithContext(ctx).Model(&LoginSession{}).
		Where("id = ? AND tenant_id = ? AND phase = ? AND status IN ?", sessionID,
			tenantID, loginPhaseOperatorAccountMaintenance, []string{LoginStatusWaiting, LoginStatusScanned}).
		Updates(map[string]any{"status": status, "note": note, "updated_at": time.Now()}).Error
}

func (s *Service) checkOperatorMetricAccountHealth(ctx context.Context, tenantID, accountID int64) (report *platform.HealthReport, err error) {
	lease, err := s.acquireOperatorMetricAccountMaintenanceLease(ctx, tenantID, accountID)
	if err != nil {
		return nil, err
	}
	succeeded := false
	defer func() {
		if finishErr := s.finishOperatorMetricAccountMaintenanceLease(tenantID, lease.ID, succeeded); err == nil && finishErr != nil {
			err = finishErr
		}
	}()
	report, err = s.checkHealthWithoutOperatorLease(ctx, tenantID, accountID)
	succeeded = err == nil
	return report, err
}
