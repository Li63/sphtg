package pricing

import (
	"errors"
	"fmt"
	"math/big"

	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/domain/credit"
)

var (
	ErrInvalidCreditConsumeUnits         = errors.New("pricing: credit consume units must be positive")
	ErrCreditConsumeUnitsNodeUnsupported = errors.New("pricing: multi-unit credit consume is not supported in node mode")
)

// ResolveCreditConsumeUnits 按平台配置的单次动作价格乘以计费次数。
// metric 平台托管模式用它实现“一个可执行问题计一次”；企业自有账号仍走单次方法。
func (s *Service) ResolveCreditConsumeUnits(tenantID int64, action string, units int64) (RevenueSplit, error) {
	if units <= 0 {
		return RevenueSplit{}, ErrInvalidCreditConsumeUnits
	}
	if s.nodeMode {
		return RevenueSplit{}, ErrCreditConsumeUnitsNodeUnsupported
	}
	return multiplyCreditConsumeSplit(s.ResolveCreditConsume(tenantID, action), units)
}

// CheckCreditEnoughUnits 返回本次总扣费算力与余额是否充足。
func (s *Service) CheckCreditEnoughUnits(tenantID int64, action string, units int64) (int64, bool, error) {
	split, err := s.ResolveCreditConsumeUnits(tenantID, action, units)
	if err != nil {
		return 0, false, err
	}
	bal, err := s.credit.Get(tenantID)
	if err != nil {
		return split.GrossCredits, false, err
	}
	return split.GrossCredits, bal >= split.GrossCredits, nil
}

// ChargeCreditConsumeUnitsTx 在调用方事务中一次扣除 units 个动作的总价。
// 账单仍用任务 ref 作为幂等键，退费会按实际落库的总分账整体冲销。
func (s *Service) ChargeCreditConsumeUnitsTx(tx *gorm.DB, tenantID int64, action, refType string, refID, operatorID, units int64) (RevenueSplit, error) {
	split, err := s.ResolveCreditConsumeUnits(tenantID, action, units)
	if err != nil {
		return RevenueSplit{}, err
	}
	if split.GrossCredits > 0 {
		if _, err := s.credit.DeductTx(tx, credit.TxnInput{
			TenantID: tenantID, Credits: split.GrossCredits, BizType: creditConsumeBiz(action),
			RefType: refType, RefID: refID, OperatorID: operatorID,
			Memo: fmt.Sprintf("%s 按 %d 个问题生成扣费", action, units),
		}); err != nil {
			return split, err
		}
	}
	if err := s.settleTx(tx, creditConsumeEvent(action), refType, refID, tenantID, split); err != nil {
		return split, err
	}
	return split, nil
}

func multiplyCreditConsumeSplit(base RevenueSplit, units int64) (RevenueSplit, error) {
	if units <= 0 {
		return RevenueSplit{}, ErrInvalidCreditConsumeUnits
	}
	if base.GrossCredits < 0 || base.GrossCents < 0 || base.PlatformCostCents < 0 || base.SuperProfitCents < 0 || base.AgentProfitCents < 0 {
		return RevenueSplit{}, errors.New("pricing: credit consume split contains negative values")
	}
	multiply := func(value int64) (int64, error) {
		product := new(big.Int).Mul(big.NewInt(value), big.NewInt(units))
		if !product.IsInt64() {
			return 0, errors.New("pricing: credit consume units overflow int64")
		}
		return product.Int64(), nil
	}

	grossCredits, err := multiply(base.GrossCredits)
	if err != nil {
		return RevenueSplit{}, err
	}
	grossCents, err := multiply(base.GrossCents)
	if err != nil {
		return RevenueSplit{}, err
	}
	platformCost, err := multiply(base.PlatformCostCents)
	if err != nil {
		return RevenueSplit{}, err
	}
	superProfit, err := multiply(base.SuperProfitCents)
	if err != nil {
		return RevenueSplit{}, err
	}
	agentProfit, err := multiply(base.AgentProfitCents)
	if err != nil {
		return RevenueSplit{}, err
	}
	return RevenueSplit{
		GrossCents: grossCents, GrossCredits: grossCredits,
		PlatformCostCents: platformCost, SuperProfitCents: superProfit,
		AgentProfitCents: agentProfit, AgentTenantID: base.AgentTenantID,
	}, nil
}
