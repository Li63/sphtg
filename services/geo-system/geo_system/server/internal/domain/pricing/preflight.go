package pricing

import (
	"errors"
	"fmt"
	"math"

	"gorm.io/gorm"
)

var ErrCreditPreflight = errors.New("pricing: credit preflight unavailable")

// CreditShortfall describes a rejected billable action without starting work.
type CreditShortfall struct {
	Required  int64
	Available int64
}

func (e *CreditShortfall) Error() string {
	return fmt.Sprintf("算力值不足：本次预计需要 %d，当前剩余 %d", e.Required, e.Available)
}

func (e *CreditShortfall) Is(target error) bool { return target == ErrInsufficientCredits }

// EnsureCreditEnough is the shared preflight for billable enterprise actions.
// The final conditional deduction remains authoritative if the balance changes.
func (s *Service) EnsureCreditEnough(tenantID int64, action string, units int64) error {
	required, available, err := s.CreditEstimate(tenantID, action, units)
	if err != nil {
		return err
	}
	if available < required {
		return &CreditShortfall{Required: required, Available: available}
	}
	return nil
}

// CreditEstimate returns the current expected charge and balance without reserving it.
func (s *Service) CreditEstimate(tenantID int64, action string, units int64) (int64, int64, error) {
	if units <= 0 {
		return 0, 0, fmt.Errorf("%w: %w", ErrCreditPreflight, ErrInvalidCreditConsumeUnits)
	}
	if s == nil || s.credit == nil || s.db == nil {
		return 0, 0, fmt.Errorf("%w: 算力预检服务不可用", ErrCreditPreflight)
	}
	price, err := s.creditPriceForPreflight(tenantID, action)
	if err != nil {
		return 0, 0, fmt.Errorf("%w: 读取算力价格失败: %v", ErrCreditPreflight, err)
	}
	if price < 0 || price > math.MaxInt64/units {
		return 0, 0, fmt.Errorf("%w: 算力价格无效或预计消耗超出范围", ErrCreditPreflight)
	}
	if s.nodeMode && price == 0 {
		return 0, 0, fmt.Errorf("%w: 客户算力价格不可用", ErrCreditPreflight)
	}
	required := price * units
	available, err := s.credit.Get(tenantID)
	if err != nil {
		return 0, 0, fmt.Errorf("%w: 读取算力余额失败: %v", ErrCreditPreflight, err)
	}
	return required, available, nil
}

// CreditShortfallAfterCharge describes a conditional debit that lost a balance race.
func (s *Service) CreditShortfallAfterCharge(tenantID int64, action string, units int64) error {
	required, available, err := s.CreditEstimate(tenantID, action, units)
	if err != nil {
		return err
	}
	return &CreditShortfall{Required: required, Available: available}
}

// creditPriceForPreflight uses the same direct/agent fallback as ResolveCreditConsume,
// while preserving database errors that the legacy display resolver treats as zero.
func (s *Service) creditPriceForPreflight(tenantID int64, action string) (int64, error) {
	var org struct{ ParentAgentID int64 }
	if err := s.db.Table("organizations").Select("parent_agent_id").Where("id = ?", tenantID).Scan(&org).Error; err != nil {
		return 0, err
	}
	amount := func(level string, scopeID int64) (int64, error) {
		var row CreditPricing
		err := s.db.Where("action = ? AND level = ? AND scope_id = ?", action, level, scopeID).First(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return 0, nil
		}
		return row.Amount, err
	}
	if org.ParentAgentID == 0 {
		return amount(LevelDirect, 0)
	}
	agentPrice, err := amount(LevelAgent, org.ParentAgentID)
	if err != nil {
		return 0, err
	}
	if agentPrice <= 0 {
		agentPrice, err = amount(LevelAgent, 0)
		if err != nil {
			return 0, err
		}
	}
	customerPrice, err := amount(LevelAgentCustomer, org.ParentAgentID)
	if err != nil {
		return 0, err
	}
	if customerPrice == 0 {
		return agentPrice, nil
	}
	return customerPrice, nil
}
