package b2bshop

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/pricing"
	"github.com/yuanxujie/geo-system/internal/domain/wallet"
	"gorm.io/gorm"
)

func (order Order) key() string {
	return fmt.Sprintf("%d:%s:%s", order.TenantID, order.BizType, order.IdemKey)
}

func (order *Order) publicKey() {
	order.IdemKey = strings.TrimPrefix(order.IdemKey, fmt.Sprintf("%d:%s:", order.TenantID, order.BizType))
}

func (order *Order) existing(db *gorm.DB) (bool, error) {
	if order.TenantID <= 0 || len(order.IdemKey) > 128 || strings.TrimSpace(order.IdemKey) == "" || strings.TrimSpace(order.IdemKey) != order.IdemKey {
		return false, ErrInvalid
	}
	result := db.Where("idem_key = ? AND tenant_id = ? AND biz_type = ?", order.key(), order.TenantID, order.BizType).Limit(1).Find(order)
	if result.Error != nil {
		return false, result.Error
	}
	if result.RowsAffected == 0 {
		return false, nil
	}
	order.publicKey()
	return true, nil
}

func (order Order) outcome() error {
	switch order.Status {
	case "succeeded":
		return nil
	case "refunded":
		return ErrRejected
	default:
		return ErrPending
	}
}

func (order Order) txn(tenantID, amount int64, biz string) wallet.TxnInput {
	return wallet.TxnInput{TenantID: tenantID, Cents: amount, BizType: biz, RefType: "b2b_order", RefID: order.ID, OperatorID: order.OperatorID, Memo: "黄页88 · " + order.BizType}
}

func (order Order) share(tx *gorm.DB, sign int64) error {
	event := pricing.EventB2BShopOpen
	if order.BizType == NewsPublish {
		event = pricing.EventB2BNewsPublish
	}
	if sign < 0 {
		event += "_refund"
	}
	return tx.Create(&pricing.RevenueShare{
		EventType: event, RefType: "b2b_order", RefID: order.ID,
		PayerTenantID: order.TenantID, AgentTenantID: order.AgentTenantID,
		GrossCents: sign * order.GrossCents, PlatformCostCents: sign * order.PlatformCostCents,
		SuperProfitCents: sign * order.SuperProfitCents, AgentProfitCents: sign * order.AgentProfitCents,
	}).Error
}

func checkFunds(tx *gorm.DB, tenantID, amount int64) error {
	var balance wallet.Balance
	result := tx.Clauses(updateLock).Where("tenant_id = ?", tenantID).Limit(1).Find(&balance)
	if result.Error != nil {
		return result.Error
	}
	if balance.BalanceCents <= 0 || balance.BalanceCents < amount {
		return wallet.ErrInsufficientBalance
	}
	return nil
}

func (svc *Service) charge(tx *gorm.DB, order *Order, prices quote) error {
	if !prices.enabled {
		return ErrDisabled
	}
	order.AgentTenantID = prices.agentID
	order.Status = "paid"
	biz := wallet.BizB2BShopOpen
	order.GrossCents, order.PlatformCostCents, order.AgentProfitCents = prices.open, prices.openCost, prices.openMargin
	if order.BizType == NewsPublish {
		biz = wallet.BizB2BNewsPublish
		order.GrossCents, order.PlatformCostCents, order.AgentProfitCents = prices.news, prices.newsCost, prices.newsMargin
	}
	order.SuperProfitCents = order.GrossCents - order.AgentProfitCents - order.PlatformCostCents
	if err := checkFunds(tx, order.TenantID, order.GrossCents); err != nil {
		return err
	}
	order.IdemKey = order.key()
	err := tx.Create(order).Error
	order.publicKey()
	if err != nil {
		return err
	}
	if order.GrossCents > 0 {
		if _, err := svc.wallet.DeductTx(tx, order.txn(order.TenantID, order.GrossCents, biz)); err != nil {
			return err
		}
	}
	return nil
}

func (svc *Service) refund(tx *gorm.DB, order *Order) error {
	if order.GrossCents > 0 {
		if _, err := svc.wallet.DepositTx(tx, order.txn(order.TenantID, order.GrossCents, wallet.BizRefund)); err != nil {
			return err
		}
	}
	return nil
}

func (svc *Service) settle(order *Order, remoteID int64, remoteErr error) error {
	err := svc.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(updateLock).First(order, order.ID).Error; err != nil {
			return err
		}
		order.publicKey()
		if order.Status != "paid" {
			return nil
		}
		shop := order.BizType == ShopOpen
		now := time.Now()
		fields := Params{}
		switch {
		case errors.Is(remoteErr, ErrRejected):
			msg := remoteErr.Error()
			if runes := []rune(msg); len(runes) > 500 {
				msg = string(runes[:500])
			}
			order.Status, order.ErrorMsg = "refunded", msg
			if err := svc.refund(tx, order); err != nil {
				return err
			}
			fields["status"] = "failed"
			if shop {
				fields["open_order_id"] = 0
			}
		case remoteErr != nil || (!shop && remoteID <= 0):
			order.Status, order.ErrorMsg = "unknown", ErrPending.Error()
			if !shop {
				fields["status"] = "unknown"
			}
		default:
			order.Status = "succeeded"
			if order.AgentProfitCents > 0 && order.AgentTenantID > 0 {
				if _, err := svc.wallet.DepositTx(tx, order.txn(order.AgentTenantID, order.AgentProfitCents, wallet.BizAgentEarning)); err != nil {
					return err
				}
			}
			if err := order.share(tx, 1); err != nil {
				return err
			}
			if shop {
				fields = Params{"status": "active", "hy_company_id": remoteID, "opened_at": now}
			} else {
				fields = Params{"status": "published", "hy_news_id": remoteID, "published_at": now}
			}
		}
		if err := tx.Model(order).Updates(Params{"status": order.Status, "error_msg": order.ErrorMsg, "agent_recovery_cents": order.AgentRecoveryCents}).Error; err != nil {
			return err
		}
		var target any = &Shop{}
		if !shop {
			target = &NewsArticle{}
			fields["error_msg"] = order.ErrorMsg
		}
		if len(fields) == 0 {
			return nil
		}
		result := tx.Model(target).Where("id = ? AND tenant_id = ?", order.RefID, order.TenantID).Updates(fields)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return gorm.ErrRecordNotFound
		}
		return nil
	})
	if err != nil {
		return err
	}
	return order.outcome()
}

func pageQuery(db *gorm.DB, page, size int) *gorm.DB {
	if size < 1 {
		size = 20
	}
	size = min(size, 100)
	page = max(page, 1)
	return db.Order("id DESC").Offset((page - 1) * size).Limit(size)
}

func (svc *Service) Orders(tenantID, agentID int64, biz, status string, page, size int) ([]Order, int64, error) {
	query := svc.db.Model(&Order{})
	if tenantID > 0 {
		query = query.Where("tenant_id = ?", tenantID)
	}
	if agentID > 0 {
		query = query.Where("agent_tenant_id = ?", agentID)
	}
	if biz != "" {
		query = query.Where("biz_type = ?", biz)
	}
	if status != "" {
		query = query.Where("status = ?", status)
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var items []Order
	err := pageQuery(query, page, size).Find(&items).Error
	for index := range items {
		items[index].publicKey()
	}
	return items, total, err
}
