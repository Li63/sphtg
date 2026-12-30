package stationgroup

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	AssignSyncing = "syncing"
	AssignActive  = "active"
	AssignError   = "error"
)

// TenantAssign 企业站群分配（哪个账号 + 子站配额）。
type TenantAssign struct {
	ID           uint64    `gorm:"primaryKey" json:"id"`
	TenantID     int64     `gorm:"column:tenant_id" json:"tenant_id"`
	AccountID    int64     `gorm:"column:account_id" json:"account_id"`
	SubsiteQuota int       `gorm:"column:subsite_quota" json:"subsite_quota"`
	AssignedBy   int64     `gorm:"column:assigned_by" json:"assigned_by"`
	Status       int8      `gorm:"column:status" json:"status"`
	SyncStatus   string    `gorm:"column:sync_status" json:"sync_status"`
	SyncError    string    `gorm:"column:sync_error" json:"sync_error"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// TableName 指定表名。
func (TenantAssign) TableName() string { return "tenant_station_group" }

// TenantSubsite 企业已开通子站的本地镜像（权威在 web_group）。
type TenantSubsite struct {
	ID              uint64    `gorm:"primaryKey" json:"id"`
	TenantID        int64     `gorm:"column:tenant_id" json:"tenant_id"`
	AccountID       int64     `gorm:"column:account_id" json:"account_id"`
	RemoteSubsiteID uint64    `gorm:"column:remote_subsite_id" json:"remote_subsite_id"`
	SubsiteURL      string    `gorm:"column:subsite_url" json:"subsite_url"`
	RegionName      string    `gorm:"column:region_name" json:"region_name"`
	MasterDomain    string    `gorm:"column:master_domain" json:"master_domain"`
	Status          int8      `gorm:"column:status" json:"status"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

// TableName 指定表名。
func (TenantSubsite) TableName() string { return "tenant_station_subsites" }

// ClientRef 企业在 web_group 侧的客户标识（前缀 t 防与其它 ref 混淆）。
func ClientRef(tenantID int64) string { return "t" + strconv.FormatInt(tenantID, 10) }

// AssignTenant 给企业分配站群账号 + 配额，并同步到 web_group 建/改客户。
func (s *Service) AssignTenant(ctx context.Context, tenantID, accountID int64, quota int, assignedBy int64, tenantName string) error {
	row := TenantAssign{
		TenantID: tenantID, AccountID: accountID, SubsiteQuota: quota,
		AssignedBy: assignedBy, Status: 1, SyncStatus: AssignSyncing,
	}
	if err := s.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "tenant_id"}, {Name: "account_id"}},
		DoUpdates: clause.Assignments(map[string]any{
			"subsite_quota": quota, "assigned_by": assignedBy, "status": 1,
			"sync_status": AssignSyncing, "sync_error": "", "updated_at": time.Now(),
		}),
	}).Create(&row).Error; err != nil {
		return err
	}
	acc, err := s.Get(accountID)
	if err == nil && acc == nil {
		err = errors.New("站群账号不存在或已停用")
	}
	var cli *Client
	if err == nil {
		cli, err = s.ClientFor(acc)
	}
	if err == nil {
		err = cli.UpsertClient(ctx, ClientRef(tenantID), tenantName, quota)
	}
	if err != nil {
		syncErr := truncate(err.Error(), 1000)
		if dbErr := s.db.Model(&TenantAssign{}).
			Where("tenant_id = ? AND account_id = ?", tenantID, accountID).
			Updates(map[string]any{"sync_status": AssignError, "sync_error": syncErr}).Error; dbErr != nil {
			return errors.Join(fmt.Errorf("同步站群客户失败: %w", err), fmt.Errorf("保存同步错误失败: %w", dbErr))
		}
		return fmt.Errorf("同步站群客户失败: %w", err)
	}
	if err := s.db.Model(&TenantAssign{}).
		Where("tenant_id = ? AND account_id = ?", tenantID, accountID).
		Updates(map[string]any{"sync_status": AssignActive, "sync_error": ""}).Error; err != nil {
		return fmt.Errorf("站群客户已同步，但激活本地分配失败: %w", err)
	}
	return nil
}

// ListAssignsAnyByTenant 列企业全部分配，供管理端查看同步错误和重试。
func (s *Service) ListAssignsAnyByTenant(tenantID int64) ([]TenantAssign, error) {
	var rows []TenantAssign
	err := s.db.Where("tenant_id = ?", tenantID).Order("id desc").Find(&rows).Error
	return rows, err
}

// ListActiveAssignsByTenant 列企业当前可用于发布的分配。
func (s *Service) ListActiveAssignsByTenant(tenantID int64) ([]TenantAssign, error) {
	var rows []TenantAssign
	err := s.db.Model(&TenantAssign{}).
		Joins("JOIN station_group_accounts AS sga ON sga.id = tenant_station_group.account_id AND sga.status = 1 AND sga.deleted_at IS NULL").
		Where("tenant_station_group.tenant_id = ? AND tenant_station_group.status = 1 AND tenant_station_group.sync_status = ?", tenantID, AssignActive).
		Order("tenant_station_group.id desc").Find(&rows).Error
	return rows, err
}

// HasTenantAssign 企业是否有可用的站群分配（供 portal me 判定「站群发布」菜单显隐；未分配即隐藏，迁移0167）。
// 查询失败从严返回 false（宁可少显示，不误导用户以为开通）。
func (s *Service) HasTenantAssign(tenantID int64) bool {
	if tenantID <= 0 {
		return false
	}
	var n int64
	if err := s.db.Model(&TenantAssign{}).
		Joins("JOIN station_group_accounts AS sga ON sga.id = tenant_station_group.account_id AND sga.status = 1 AND sga.deleted_at IS NULL").
		Where("tenant_station_group.tenant_id = ? AND tenant_station_group.status = 1 AND tenant_station_group.sync_status = ?", tenantID, AssignActive).
		Count(&n).Error; err != nil {
		return false
	}
	return n > 0
}

// ProvisionTenantSubsites 为企业开通子站（经账号调 web_group），并把返回全集镜像回本地。
func (s *Service) ProvisionTenantSubsites(ctx context.Context, tenantID, accountID int64, req ProvisionReq) (*ProvisionResp, error) {
	acc, err := s.Get(accountID)
	if err != nil {
		return nil, err
	}
	if acc == nil {
		return nil, errors.New("站群账号不存在或已停用")
	}
	var assign TenantAssign
	if err := s.db.WithContext(ctx).Where("tenant_id = ? AND account_id = ? AND status = 1 AND sync_status = ?", tenantID, accountID, AssignActive).
		First(&assign).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errors.New("该企业未获得可用的站群账号分配")
		}
		return nil, err
	}

	cli, err := s.ClientFor(acc)
	if err != nil {
		return nil, err
	}
	resp, err := cli.Provision(ctx, ClientRef(tenantID), req)
	if err != nil {
		return nil, err
	}
	if resp == nil {
		return nil, errors.New("站群实例未返回开通结果")
	}

	// 先用 provision 返回的全集写镜像；若写失败，再主动拉取全集对账一次。
	if mirrorErr := s.reconcileTenantSubsites(ctx, tenantID, accountID, req.MasterDomain, resp.Subsites); mirrorErr != nil {
		subs, fetchErr := cli.Subsites(ctx, ClientRef(tenantID))
		if fetchErr != nil {
			return nil, errors.Join(
				fmt.Errorf("开通已完成，但写入本地子站镜像失败: %w", mirrorErr),
				fmt.Errorf("拉取站群子站全集对账失败: %w", fetchErr),
			)
		}
		if reconcileErr := s.reconcileTenantSubsites(ctx, tenantID, accountID, req.MasterDomain, subs); reconcileErr != nil {
			return nil, errors.Join(
				fmt.Errorf("开通已完成，但写入本地子站镜像失败: %w", mirrorErr),
				fmt.Errorf("使用站群子站全集对账失败: %w", reconcileErr),
			)
		}
	}
	return resp, nil
}

// reconcileTenantSubsites 在一个事务内写入远端全集，并停用远端全集中已不存在的本地镜像。
func (s *Service) reconcileTenantSubsites(ctx context.Context, tenantID, accountID int64, masterDomain string, subs []SubsiteInfo) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		remoteIDs := make([]uint64, 0, len(subs))
		for _, sub := range subs {
			if sub.ID == 0 {
				return errors.New("站群实例返回了无效子站 id")
			}
			if sub.Status < 0 || sub.Status > 1 {
				return fmt.Errorf("站群实例返回了无效子站状态: id=%d status=%d", sub.ID, sub.Status)
			}
			m := TenantSubsite{
				TenantID:        tenantID,
				AccountID:       accountID,
				RemoteSubsiteID: sub.ID,
				SubsiteURL:      sub.Domain,
				RegionName:      sub.RegionName,
				MasterDomain:    masterDomain,
				Status:          int8(sub.Status),
			}
			if err := tx.Clauses(clause.OnConflict{
				Columns: []clause.Column{{Name: "account_id"}, {Name: "remote_subsite_id"}},
				DoUpdates: clause.Assignments(map[string]any{
					"tenant_id": tenantID, "subsite_url": sub.Domain,
					"region_name": sub.RegionName, "master_domain": masterDomain,
					"status": int8(sub.Status), "updated_at": time.Now(),
				}),
			}).Create(&m).Error; err != nil {
				return fmt.Errorf("写入子站镜像 %d 失败: %w", sub.ID, err)
			}
			remoteIDs = append(remoteIDs, sub.ID)
		}
		stale := tx.Model(&TenantSubsite{}).Where("tenant_id = ? AND account_id = ? AND status <> 0", tenantID, accountID)
		if len(remoteIDs) > 0 {
			stale = stale.Where("remote_subsite_id NOT IN ?", remoteIDs)
		}
		if err := stale.Update("status", 0).Error; err != nil {
			return fmt.Errorf("停用远端已移除的子站镜像失败: %w", err)
		}
		return nil
	})
}

// ListTenantSubsites 列企业已开通且账号、分配均可用的子站（供 GEO 展示 / 发布选择）。
func (s *Service) ListTenantSubsites(tenantID int64) ([]TenantSubsite, error) {
	var rows []TenantSubsite
	err := s.usableSubsitesQuery(tenantID).Order("tenant_station_subsites.id asc").Find(&rows).Error
	return rows, err
}

func (s *Service) usableSubsitesQuery(tenantID int64) *gorm.DB {
	return s.db.Model(&TenantSubsite{}).
		Joins("JOIN tenant_station_group AS tsg ON tsg.tenant_id = tenant_station_subsites.tenant_id AND tsg.account_id = tenant_station_subsites.account_id AND tsg.status = 1 AND tsg.sync_status = ?", AssignActive).
		Joins("JOIN station_group_accounts AS sga ON sga.id = tenant_station_subsites.account_id AND sga.status = 1 AND sga.deleted_at IS NULL").
		Where("tenant_station_subsites.tenant_id = ? AND tenant_station_subsites.status = 1", tenantID)
}

// TenantSubsitesByIDs 按本地镜像 id 精确取全部可用子站（发布时校验归属用）。
func (s *Service) TenantSubsitesByIDs(tenantID int64, ids []uint64) ([]TenantSubsite, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	unique := make(map[uint64]struct{}, len(ids))
	for _, id := range ids {
		if id == 0 {
			return nil, errors.New("子站ID无效")
		}
		unique[id] = struct{}{}
	}
	if len(unique) != len(ids) {
		return nil, errors.New("子站ID不可重复")
	}
	var rows []TenantSubsite
	err := s.usableSubsitesQuery(tenantID).
		Where("tenant_station_subsites.id IN ?", ids).
		Order("tenant_station_subsites.id asc").Find(&rows).Error
	if err != nil {
		return nil, err
	}
	if len(rows) != len(ids) {
		return nil, errors.New("子站ID包含停用、跨企业或不可用项")
	}
	return rows, nil
}

// AccountForTenant 取企业在某账号下的可用账号对象（发布/开通时用）。
func (s *Service) AccountForTenant(tenantID, accountID int64) (*Account, error) {
	var assign TenantAssign
	if err := s.db.Where("tenant_id = ? AND account_id = ? AND status = 1 AND sync_status = ?", tenantID, accountID, AssignActive).
		First(&assign).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return s.Get(accountID)
}
