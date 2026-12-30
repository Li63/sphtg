package selfmedia

import (
	"context"
	"errors"
	"time"

	"go.uber.org/zap"

	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
)

var errNightlyHealthInconclusive = errors.New("账号登录态本次未能确认")

const (
	nightlyHealthBatchSize   = 50
	nightlyHealthConcurrency = 2
	nightlyHealthTimeout     = 75 * time.Second
)

// NightlyHealthSweep checks every currently healthy self-media account using
// the same read-only Python path as a manual account check. It never publishes.
func (s *Service) NightlyHealthSweep(ctx context.Context) error {
	codes := make([]string, 0, len(specs))
	for _, spec := range specs {
		if spec.CanLogin() {
			codes = append(codes, spec.Code)
		}
	}
	attempted, failed, err := runNightlyHealthSweep(ctx,
		func(afterID int64) ([]platformaccount.Account, error) {
			return s.accounts.ListHealthyForNightlyCheck(afterID, nightlyHealthBatchSize, codes)
		},
		func(checkCtx context.Context, tenantID, accountID int64) error {
			report, checkErr := s.CheckHealth(checkCtx, tenantID, accountID)
			if checkErr == nil && report.Status == platformaccount.StatusUnknown {
				return errNightlyHealthInconclusive
			}
			return checkErr
		}, s.log)
	s.log.Info("nightly selfmedia account check finished",
		zap.Int("attempted", attempted), zap.Int("incomplete", failed))
	return err
}

func runNightlyHealthSweep(
	ctx context.Context,
	list func(afterID int64) ([]platformaccount.Account, error),
	check func(context.Context, int64, int64) error,
	log *zap.Logger,
) (int, int, error) {
	sem := make(chan struct{}, nightlyHealthConcurrency)
	results := make(chan error, nightlyHealthBatchSize)
	var lastID int64
	var attempted, failed int
	for {
		rows, err := list(lastID)
		if err != nil {
			return attempted, failed, err
		}
		if len(rows) == 0 {
			break
		}
		lastID = rows[len(rows)-1].ID
		for _, account := range rows {
			select {
			case <-ctx.Done():
				return attempted, failed, ctx.Err()
			case sem <- struct{}{}:
			}
			go func(tenantID, accountID int64) {
				defer func() { <-sem }()
				checkCtx, cancel := context.WithTimeout(ctx, nightlyHealthTimeout)
				defer cancel()
				checkErr := check(checkCtx, tenantID, accountID)
				results <- checkErr
				if checkErr != nil {
					log.Warn("nightly selfmedia account check incomplete",
						zap.Int64("tenant_id", tenantID), zap.Int64("account_id", accountID), zap.Error(checkErr))
				}
			}(account.TenantID, account.ID)
		}
		for range rows {
			attempted++
			if <-results != nil {
				failed++
			}
		}
		if len(rows) < nightlyHealthBatchSize {
			break
		}
	}
	return attempted, failed, nil
}
