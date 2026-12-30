package proxy

import (
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type AgentProxy struct {
	ID        int64     `gorm:"primaryKey" json:"id"`
	AgentID   int64     `gorm:"uniqueIndex:uk_agent_proxy" json:"agent_id"`
	ProxyID   int64     `gorm:"uniqueIndex:uk_agent_proxy;index:idx_agent_proxy_proxy" json:"proxy_id"`
	CreatedBy int64     `json:"created_by"`
	CreatedAt time.Time `json:"created_at"`
}

func (AgentProxy) TableName() string { return "agent_proxy_pool" }

const SelfmediaTenantProxyPlatformCode = "*selfmedia-tenant*"

var (
	ErrAgentPoolDisabled = errors.New("所属代理商未开启平台代理 IP 池，当前仅支持桌面客户端发布")
	ErrAgentPoolEmpty    = errors.New("所属代理商尚未分配可用代理 IP，当前仅支持桌面客户端发布")
)

func (s *Service) SetNodeMode(enabled bool) { s.nodeMode = enabled }

func (s *Service) ListAgentProxies(agentID int64) ([]Proxy, error) {
	var rows []Proxy
	assigned := s.db.Model(&AgentProxy{}).Select("proxy_id").Where("agent_id = ?", agentID)
	err := s.db.Where("id IN (?)", assigned).Order("id").Find(&rows).Error
	return rows, err
}

func (s *Service) ListAllProxiesForAssignment() ([]Proxy, error) {
	var rows []Proxy
	if err := s.db.Order("id").Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, s.decorateListRows(rows)
}

func (s *Service) SetAgentProxies(agentID int64, proxyIDs []int64, operatorID int64) error {
	seen := make(map[int64]bool, len(proxyIDs))
	uniqueIDs := make([]int64, 0, len(proxyIDs))
	rows := make([]AgentProxy, 0, len(proxyIDs))
	for _, id := range proxyIDs {
		if id <= 0 {
			return errors.New("代理 IP ID 必须为正整数")
		}
		if !seen[id] {
			seen[id] = true
			uniqueIDs = append(uniqueIDs, id)
			rows = append(rows, AgentProxy{AgentID: agentID, ProxyID: id, CreatedBy: operatorID})
		}
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		var agent struct{ ID int64 }
		if err := tx.Table("organizations").Select("id").Where("id = ? AND org_type = 'agent' AND deleted_at IS NULL", agentID).
			Clauses(clause.Locking{Strength: "UPDATE"}).Take(&agent).Error; err != nil {
			return err
		}
		if len(rows) > 0 {
			var found []int64
			if err := tx.Model(&Proxy{}).Clauses(clause.Locking{Strength: "UPDATE"}).Where("id IN ?", uniqueIDs).Pluck("id", &found).Error; err != nil {
				return err
			}
			if len(found) != len(rows) {
				return errors.New("代理 IP 不存在或已删除")
			}
		}
		if err := tx.Where("agent_id = ?", agentID).Delete(&AgentProxy{}).Error; err != nil || len(rows) == 0 {
			return err
		}
		return tx.CreateInBatches(rows, 500).Error
	})
}

func (s *Service) ReleaseAgentProxies(agentID int64) error {
	return s.db.Where("agent_id = ?", agentID).Delete(&AgentProxy{}).Error
}

func usableAgentProxies(db *gorm.DB) *gorm.DB {
	return db.Model(&AgentProxy{}).Joins("JOIN proxy_pool p ON p.id = agent_proxy_pool.proxy_id").
		Where("p.deleted_at IS NULL AND p.enabled = 1 AND (p.expires_at IS NULL OR p.expires_at > NOW())")
}

func (s *Service) AgentAssignedProxyCounts(agentIDs []int64) (map[int64]int64, error) {
	counts := make(map[int64]int64, len(agentIDs))
	if len(agentIDs) == 0 {
		return counts, nil
	}
	var rows []struct{ AgentID, Total int64 }
	if err := usableAgentProxies(s.db).Select("agent_id, COUNT(*) AS total").Where("agent_id IN ?", agentIDs).Group("agent_id").Scan(&rows).Error; err != nil {
		return nil, err
	}
	for _, row := range rows {
		counts[row.AgentID] = row.Total
	}
	return counts, nil
}

func (s *Service) AgentUsableProxyIDs(agentID int64) ([]int64, error) {
	ids := []int64{}
	err := usableAgentProxies(s.db).Where("agent_id = ?", agentID).Order("proxy_id").Pluck("proxy_id", &ids).Error
	return ids, err
}

func tenantPoolQuery(db *gorm.DB) *gorm.DB {
	return db.Table("organizations AS enterprise").
		Joins("LEFT JOIN organizations AS agent ON agent.id = enterprise.parent_agent_id AND agent.org_type = 'agent' AND agent.deleted_at IS NULL").
		Where("enterprise.deleted_at IS NULL")
}

func (s *Service) TenantAllowedProxyIDs(tenantID int64) ([]int64, error) {
	return s.TenantAllowedProxyIDsTx(s.db, tenantID)
}

func (s *Service) TenantAllowedProxyIDsTx(tx *gorm.DB, tenantID int64) ([]int64, error) {
	if tenantID == 0 || s.nodeMode {
		return nil, nil
	}
	var org struct {
		ParentAgentID    int64
		ProxyPoolEnabled int8
	}
	err := tenantPoolQuery(tx).Select("enterprise.parent_agent_id, agent.proxy_pool_enabled").
		Where("enterprise.id = ?", tenantID).Take(&org).Error
	if err != nil || org.ParentAgentID == 0 {
		return nil, err
	}
	if org.ProxyPoolEnabled != 1 {
		return nil, ErrAgentPoolDisabled
	}
	ids := []int64{}
	err = usableAgentProxies(tx).Where("agent_id = ?", org.ParentAgentID).Order("proxy_id").Pluck("proxy_id", &ids).Error
	if err == nil && len(ids) == 0 {
		return nil, ErrAgentPoolEmpty
	}
	return ids, err
}

// VerifyTenantProxyTx locks the tenant's agent authorization and validates that
// the locked outbound proxy is still assigned, enabled, unexpired and healthy
// inside the caller's transaction.
func (s *Service) VerifyTenantProxyTx(tx *gorm.DB, tenantID, proxyID int64, now time.Time) error {
	if tenantID == 0 || s.nodeMode {
		return nil
	}
	var ent struct {
		ParentAgentID int64 `gorm:"column:parent_agent_id"`
	}
	if err := tx.Table("organizations").Select("parent_agent_id").
		Where("id = ? AND deleted_at IS NULL", tenantID).
		Clauses(clause.Locking{Strength: "UPDATE"}).Take(&ent).Error; err != nil {
		return err
	}
	if ent.ParentAgentID == 0 {
		return nil
	}
	var ag struct {
		ProxyPoolEnabled int8 `gorm:"column:proxy_pool_enabled"`
	}
	if err := tx.Table("organizations").Select("proxy_pool_enabled").
		Where("id = ? AND org_type = 'agent' AND deleted_at IS NULL", ent.ParentAgentID).
		Clauses(clause.Locking{Strength: "UPDATE"}).Take(&ag).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrAgentPoolDisabled
		}
		return err
	}
	if ag.ProxyPoolEnabled != 1 {
		return ErrAgentPoolDisabled
	}
	if proxyID <= 0 {
		return ErrAgentPoolEmpty
	}
	var assigned int64
	if err := tx.Model(&AgentProxy{}).
		Where("agent_id = ? AND proxy_id = ?", ent.ParentAgentID, proxyID).
		Count(&assigned).Error; err != nil {
		return err
	}
	if assigned == 0 {
		return ErrAgentPoolEmpty
	}
	var p Proxy
	if err := tx.Model(&Proxy{}).
		Where("id = ?", proxyID).
		Clauses(clause.Locking{Strength: "UPDATE"}).Take(&p).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrAgentPoolEmpty
		}
		return err
	}
	if !proxyUsable(&p, now) {
		return ErrProxyUnavailable
	}
	return nil
}

// IsProxyUsable checks whether a single proxy row is currently enabled,
// unexpired and healthy.
func (s *Service) IsProxyUsable(proxyID int64, now time.Time) (bool, error) {
	if proxyID <= 0 {
		return false, nil
	}
	var p Proxy
	if err := s.db.Model(&Proxy{}).Where("id = ?", proxyID).Take(&p).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, nil
		}
		return false, err
	}
	return proxyUsable(&p, now), nil
}
