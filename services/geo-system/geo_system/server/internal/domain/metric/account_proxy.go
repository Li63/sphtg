package metric

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/yuanxujie/geo-system/internal/domain/proxy"
)

var ErrAccountProxyMode = errors.New("metric: central operator shared proxy required")

type AccountProxy struct {
	ID           int64  `json:"id"`
	IP           string `json:"ip"`
	Location     string `json:"location"`
	Status       string `json:"status"`
	Enabled      int8   `json:"enabled"`
	AccountCount int    `json:"account_count"`
}

type AccountProxyRoute struct {
	ProxyID       int64  `json:"proxy_id"`
	ProxyIP       string `json:"proxy_ip"`
	ProxyLocation string `json:"proxy_location"`
	ProxyStatus   string `json:"proxy_status"`
	Pinned        bool   `json:"pinned"`
}

type AccountProxyRoutes struct {
	DefaultProxyID int64                       `json:"default_proxy_id"`
	Proxies        []AccountProxy              `json:"proxies"`
	Routes         map[int64]AccountProxyRoute `json:"routes"`
}

type AccountProxyChange struct {
	OK                    bool  `json:"ok"`
	AccountID             int64 `json:"account_id"`
	SourceProxyID         int64 `json:"source_proxy_id"`
	TargetProxyID         int64 `json:"target_proxy_id"`
	Pinned                bool  `json:"pinned"`
	PendingQueriesUpdated int64 `json:"pending_queries_updated"`
}

type proxyRouteAccount struct {
	ID                int64
	PlatformCode      string
	AccountName       string
	Status            string
	Busy              bool
	AccountProxyRoute `gorm:"embedded"`
}

const routeBusySQL = `(EXISTS (SELECT 1 FROM metric_queries q WHERE q.account_id = a.id
	AND (q.status = 'running' OR q.dispatch_owner <> ''))
	OR EXISTS (SELECT 1 FROM metric_login_sessions l WHERE l.target_account_id = a.id
	AND l.status IN ('waiting','scanned'))
	OR EXISTS (SELECT 1 FROM desktop_login_sessions d WHERE d.target_account_id = a.id
	AND d.mode IN ('relogin','open') AND d.status IN ('waiting_credentials','uploaded','validating','confirmation_required')))`

func routeAccounts(db *gorm.DB, tenantID int64) *gorm.DB {
	return db.Table("platform_accounts AS a").
		Where("a.tenant_id = ? AND a.is_public_pool = 0 AND a.deleted_at IS NULL", tenantID)
}

const routePlatformSQL = `a.platform_code IN (SELECT platform_code FROM metric_rules WHERE deleted_at IS NULL AND platform_code <> '')`

func healthyRouteProxies(db *gorm.DB) *gorm.DB {
	return db.Table("proxy_pool").Where(`deleted_at IS NULL AND enabled = 1 AND status = 'healthy'
		AND (expires_at IS NULL OR expires_at > NOW())`)
}

func checkSharedOperator(db *gorm.DB, tenantID int64) error {
	var org struct {
		ID             int64
		ProxyDedicated int8
	}
	err := db.Table("organizations").Select("id, proxy_dedicated").
		Where("org_type = 'internal' AND deleted_at IS NULL").Order("id ASC").Take(&org).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	if org.ID <= 0 || org.ID != tenantID || org.ProxyDedicated != 0 {
		return ErrAccountProxyMode
	}
	return nil
}

func routeAssignment(db *gorm.DB, platformCode string, accountID int64) (int64, bool, error) {
	var binding struct{ ProxyID int64 }
	result := db.Table("proxy_assignments").Select("proxy_id").
		Where("platform_code = ? AND account_id = ?", platformCode, accountID).Find(&binding)
	return binding.ProxyID, result.RowsAffected > 0, result.Error
}

func (r *Repository) accountProxySnapshot(ctx context.Context, tenantID int64, rebalance bool) (AccountProxyRoutes, []proxyRouteAccount, error) {
	var routes AccountProxyRoutes
	var accounts []proxyRouteAccount
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if rebalance {
			if err := checkSharedOperator(tx, tenantID); err != nil {
				return err
			}
		}
		defaultID, _, err := routeAssignment(tx, proxy.TenantSharedPlatformCode, tenantID)
		if err != nil {
			return err
		}
		routes.DefaultProxyID = defaultID
		if err := healthyRouteProxies(tx).Select("id, ip, location, status, enabled").
			Order("id ASC").Find(&routes.Proxies).Error; err != nil {
			return err
		}
		query := routeAccounts(tx, tenantID).Where(routePlatformSQL).
			Joins("LEFT JOIN proxy_assignments pin ON pin.platform_code = a.platform_code AND pin.account_id = a.id")
		columns := "a.id, COALESCE(pin.proxy_id, ?) AS proxy_id, pin.proxy_id IS NOT NULL AS pinned"
		if rebalance {
			if len(routes.Proxies) == 0 {
				return ErrProxyUnavailable
			}
			columns += ", a.platform_code, a.account_name, a.status, " + routeBusySQL + " AS busy"
		} else {
			query = query.Joins("LEFT JOIN proxy_pool p ON p.id = COALESCE(pin.proxy_id, ?) AND p.deleted_at IS NULL", defaultID)
			columns += ", p.ip AS proxy_ip, p.location AS proxy_location, p.status AS proxy_status"
		}
		return query.Select(columns, defaultID).Find(&accounts).Error
	})
	return routes, accounts, err
}

func (s *Service) ListAccountProxyRoutes(ctx context.Context, tenantID int64) (*AccountProxyRoutes, error) {
	routes, accounts, err := s.repo.accountProxySnapshot(ctx, tenantID, false)
	if err != nil {
		return nil, err
	}
	routes.Routes = make(map[int64]AccountProxyRoute, len(accounts))
	counts := make(map[int64]int)
	for _, account := range accounts {
		routes.Routes[account.ID] = account.AccountProxyRoute
		counts[account.ProxyID]++
	}
	for index, candidate := range routes.Proxies {
		routes.Proxies[index].AccountCount = counts[candidate.ID]
	}
	return &routes, nil
}

type lockedProxyAccount struct {
	PlatformCode      string
	CredentialVersion uint64
	Busy              bool
	PendingQueries    int64
}

func lockProxyAccount(tx *gorm.DB, tenantID, accountID, proxyID int64) (*lockedProxyAccount, error) {
	lock := clause.Locking{Strength: "UPDATE"}
	var gate, row struct{ ID int64 }
	if err := tx.Table("metric_query_dispatch_gate").Clauses(lock).Where("id = 1").Take(&gate).Error; err != nil {
		return nil, err
	}
	err := routeAccounts(tx, tenantID).Select("a.id").Clauses(lock).Where("a.id = ?", accountID).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if err := checkSharedOperator(tx.Clauses(lock), tenantID); err != nil {
		return nil, err
	}
	if proxyID > 0 {
		var target struct{ ID int64 }
		err := healthyRouteProxies(tx).Select("id").Clauses(lock).Where("id = ?", proxyID).Take(&target).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrProxyUnavailable
		}
		if err != nil {
			return nil, err
		}
	}
	var account lockedProxyAccount
	err = tx.Table("platform_accounts AS a").Where("a.id = ?", accountID).Where(routePlatformSQL).
		Select(`a.platform_code, a.credential_version, ` + routeBusySQL + ` AS busy,
			(SELECT COUNT(*) FROM metric_queries q WHERE q.account_id = a.id AND q.status = 'pending' AND q.dispatch_owner = '') AS pending_queries`).
		Take(&account).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if account.Busy {
		return nil, ErrAccountBusy
	}
	return &account, nil
}

func (s *Service) SetAccountProxy(ctx context.Context, tenantID, accountID, proxyID, operatorID int64) (*AccountProxyChange, error) {
	if proxyID < 0 {
		return nil, ErrProxyUnavailable
	}
	change := AccountProxyChange{AccountID: accountID, TargetProxyID: proxyID, Pinned: proxyID > 0}
	err := s.repo.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		account, err := lockProxyAccount(tx, tenantID, accountID, proxyID)
		if err != nil {
			return err
		}
		lock := clause.Locking{Strength: "UPDATE"}
		sourceID, pinned, err := routeAssignment(tx.Clauses(lock), account.PlatformCode, accountID)
		if err != nil {
			return err
		}
		if !pinned || !change.Pinned {
			defaultID, _, err := routeAssignment(tx.Clauses(lock), proxy.TenantSharedPlatformCode, tenantID)
			if err != nil {
				return err
			}
			if !pinned {
				sourceID = defaultID
			}
			if !change.Pinned {
				if defaultID == 0 {
					return ErrProxyUnavailable
				}
				var target struct{ ID int64 }
				err := healthyRouteProxies(tx).Select("id").Clauses(lock).Where("id = ?", defaultID).Take(&target).Error
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrProxyUnavailable
				}
				if err != nil {
					return err
				}
				change.TargetProxyID = defaultID
			}
		}
		change.SourceProxyID = sourceID
		if change.Pinned {
			err = tx.Exec(`INSERT INTO proxy_assignments (platform_code, account_id, proxy_id, assigned_at, note)
				VALUES (?, ?, ?, NOW(), 'metric admin ui route')
				ON DUPLICATE KEY UPDATE proxy_id = VALUES(proxy_id), assigned_at = VALUES(assigned_at), note = VALUES(note)`,
				account.PlatformCode, accountID, proxyID).Error
		} else {
			err = tx.Exec("DELETE FROM proxy_assignments WHERE platform_code = ? AND account_id = ?", account.PlatformCode, accountID).Error
		}
		if err != nil {
			return err
		}
		updated := tx.Exec(`UPDATE metric_queries SET proxy_id = ?
			WHERE account_id = ? AND status = 'pending' AND dispatch_owner = ''`, change.TargetProxyID, accountID)
		if updated.Error != nil {
			return updated.Error
		}
		change.PendingQueriesUpdated = updated.RowsAffected
		if err := tx.Exec(`UPDATE metric_query_waiters w JOIN metric_queries q ON q.id = w.query_id
			SET w.proxy_id = ?, w.next_eligible_at = NULL
			WHERE q.account_id = ? AND q.status = 'pending' AND q.dispatch_owner = ''`, change.TargetProxyID, accountID).Error; err != nil {
			return err
		}
		if change.TargetProxyID == 0 || sourceID == change.TargetProxyID && pinned == change.Pinned {
			return nil
		}
		digest := sha256.Sum256([]byte(fmt.Sprintf("%d:%d:%d:%d:%s", tenantID, accountID, sourceID, change.TargetProxyID, rand.Text())))
		return tx.Table("metric_account_route_audits").Create(map[string]any{
			"manifest_hash": fmt.Sprintf("%x", digest), "backup_sha256": strings.Repeat("0", 64),
			"operator_name": strconv.FormatInt(operatorID, 10), "validated_at": gorm.Expr("NOW()"),
			"tenant_id": tenantID, "account_id": accountID, "platform_code": account.PlatformCode,
			"credential_version": account.CredentialVersion, "pending_queries": account.PendingQueries,
			"source_proxy_id": sourceID, "target_proxy_id": change.TargetProxyID,
		}).Error
	})
	if err != nil {
		return nil, err
	}
	change.OK = true
	return &change, nil
}

// verifyLockedAccountRouteUnchanged must be called while holding the account row
// lock. For shared-route central operator accounts, it rejects session creation
// when a concurrent proxy switch already moved the account to another proxy.
func verifyLockedAccountRouteUnchanged(tx *gorm.DB, tenantID, accountID int64, platformCode string, expectedProxyID int64) error {
	if tenantID <= 0 || accountID <= 0 || platformCode == "" {
		return nil
	}
	if err := checkSharedOperator(tx, tenantID); err != nil {
		if errors.Is(err, ErrAccountProxyMode) {
			return nil
		}
		return err
	}
	currentID, pinned, err := routeAssignment(tx, platformCode, accountID)
	if err != nil {
		return err
	}
	if !pinned {
		currentID, _, err = routeAssignment(tx, proxy.TenantSharedPlatformCode, tenantID)
		if err != nil {
			return err
		}
	}
	if currentID > 0 && currentID != expectedProxyID {
		return ErrAccountBusy
	}
	return nil
}
