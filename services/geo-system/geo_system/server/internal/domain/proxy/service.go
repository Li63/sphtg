// Package proxy 管理出站代理池 + 平台账号→代理 IP 的分配。
//
// 分配规则:
//   - 同一 platform_code + 同一 account_id 唯一绑定一个 proxy_id
//   - 同一 platform_code 不允许重复使用同一 proxy_id(避免风控批量识别)
//   - 不同 platform_code 可以使用同一 proxy_id(用户的同一台机器登录多平台是正常的)
//   - 一旦绑定,尽量沿用旧 proxy 不换(避免触发设备指纹风控)
//
// 代理格式参考: 150.223.195.216|31000|p4926|88845|2026-05-08\n内蒙古呼和浩特
package proxy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/yuanxujie/geo-system/internal/pkg/crypto"
)

const (
	StatusUnknown = "unknown"
	StatusHealthy = "healthy"
	StatusFailed  = "failed"
	StatusExpired = "expired"
)

var (
	// ErrProxyUnavailable means automatic allocation cannot find an eligible
	// outbound proxy. Callers must not silently fall back to a direct route.
	ErrProxyUnavailable = errors.New("当前没有可用代理 IP，请联系管理员检查代理池")
	// ErrProxyNotEligible means an administrator selected a proxy that cannot
	// currently accept a new fixed-route binding.
	ErrProxyNotEligible = errors.New("指定代理当前不可用于固定出口")
	// ErrProxyBindingChanged means a credential-bearing operation no longer
	// matches the tenant route it locked before opening the browser.
	ErrProxyBindingChanged = errors.New("租户代理出口已变更")
)

// Proxy 代理池条目。
type Proxy struct {
	ID                 int64          `gorm:"primaryKey" json:"id"`
	IP                 string         `gorm:"size:45;not null" json:"ip"`
	Port               uint           `gorm:"not null" json:"port"`
	Username           string         `gorm:"size:120;not null;default:''" json:"username"`
	PasswordCipher     string         `gorm:"type:text;not null" json:"-"`
	Protocol           string         `gorm:"size:20;not null;default:'http'" json:"protocol"`
	Location           string         `gorm:"size:120;not null;default:''" json:"location"`
	ExpiresAt          *time.Time     `json:"expires_at,omitempty"`
	LastCheckAt        *time.Time     `json:"last_check_at,omitempty"`
	LastCheckLatencyMs int            `gorm:"not null;default:0" json:"last_check_latency_ms"`
	LastCheckNote      string         `gorm:"size:500;not null;default:''" json:"last_check_note"`
	Status             string         `gorm:"size:20;not null;default:'unknown'" json:"status"`
	Enabled            int8           `gorm:"not null;default:1" json:"enabled"`
	CreatedAt          time.Time      `json:"created_at"`
	UpdatedAt          time.Time      `json:"updated_at"`
	DeletedAt          gorm.DeletedAt `gorm:"index" json:"-"`

	// List-only operational fields. They are populated by List and ignored by GORM.
	Quota              *QuotaDisplay `gorm:"-" json:"quota,omitempty"`
	BindingCount       int64         `gorm:"-" json:"binding_count"`
	AssignedAgentCount int64         `gorm:"-" json:"assigned_agent_count,omitempty"`
	LastAssignedAt     *time.Time    `gorm:"-" json:"last_assigned_at,omitempty"`
}

func (Proxy) TableName() string { return "proxy_pool" }

// Assignment 平台账号到代理 IP 的绑定记录。
type Assignment struct {
	ID           int64     `gorm:"primaryKey" json:"id"`
	PlatformCode string    `gorm:"size:40;not null" json:"platform_code"`
	AccountID    int64     `gorm:"not null" json:"account_id"`
	ProxyID      int64     `gorm:"not null" json:"proxy_id"`
	AssignedAt   time.Time `json:"assigned_at"`
	Note         string    `gorm:"size:200;not null;default:''" json:"note"`
}

func (Assignment) TableName() string { return "proxy_assignments" }

// UsageSnapshot records the provider's manually copied usage for one billing cycle.
// Values intentionally remain in the provider's displayed decimal GB unit in v1.
type UsageSnapshot struct {
	ID          int64      `gorm:"primaryKey" json:"id"`
	ProxyID     int64      `gorm:"not null" json:"proxy_id"`
	PeriodStart time.Time  `gorm:"type:date;not null" json:"period_start"`
	PeriodEnd   *time.Time `gorm:"type:date" json:"period_end,omitempty"`
	QuotaGB     float64    `gorm:"column:quota_gb;not null" json:"quota_gb"`
	UsedGB      float64    `gorm:"column:used_gb;not null" json:"used_gb"`
	CapturedAt  time.Time  `gorm:"not null" json:"captured_at"`
	Note        string     `gorm:"size:500;not null;default:''" json:"note"`
	UpdatedBy   int64      `gorm:"not null;default:0" json:"updated_by"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

func (UsageSnapshot) TableName() string { return "proxy_usage_snapshots" }

const (
	QuotaStateNormal       = "normal"
	QuotaStateWarning      = "warning"
	QuotaStateDeprioritize = "deprioritized"
	QuotaStateBlocked      = "blocked"
	QuotaStateUnknown      = "unknown"
	QuotaStateStale        = "stale"
)

// QuotaDisplay is the sanitized, list-facing view of a provider usage snapshot.
type QuotaDisplay struct {
	PeriodStart string  `json:"period_start"`
	PeriodEnd   string  `json:"period_end,omitempty"`
	QuotaGB     float64 `json:"quota_gb"`
	UsedGB      float64 `json:"used_gb"`
	UsageRatio  float64 `json:"usage_ratio"`
	State       string  `json:"state"`
	CapturedAt  string  `json:"captured_at"`
}

// Service 代理池域服务。
type Service struct {
	nodeMode bool
	db       *gorm.DB
	cipher   *crypto.Cipher
}

func NewService(db *gorm.DB, c *crypto.Cipher) *Service {
	return &Service{db: db, cipher: c}
}

// ImportLine 解析一行代理串 "ip|port|user|pass|expire" 或附带 "\n地区",批量入库。
//
// 例:
//
//	150.223.195.216|31000|p4926|88845|2026-05-08
//	内蒙古呼和浩特
//
// 返回成功数、跳过数、错误明细。
func (s *Service) ImportLines(text string) (created, skipped int, errs []string) {
	lines := strings.Split(text, "\n")
	var buffered string
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if !strings.Contains(line, "|") {
			// 视为前一行的"地区"补注
			buffered = line
			continue
		}
		p, err := parseLine(line, buffered)
		buffered = ""
		if err != nil {
			errs = append(errs, line+": "+err.Error())
			continue
		}
		// 加密密码
		cipher, err := s.cipher.Encrypt([]byte(p.PasswordCipher))
		if err != nil {
			errs = append(errs, line+": 加密失败")
			continue
		}
		p.PasswordCipher = cipher

		// upsert(同 ip+port+user 唯一)。
		// 注意:proxy_pool 用 GORM 软删,而 uk_ip_port_user 唯一索引不含 deleted_at,
		// 默认 First() 带 deleted_at IS NULL 会漏掉软删记录 → Create 时撞唯一键报 1062。
		// 这里用 Unscoped() 把软删记录也找出来:
		//   - 已存在的活记录 → skip(口径不变)
		//   - 已存在的软删记录 → 恢复(deleted_at=NULL)并更新密码/到期/位置,算作 created
		//   - 不存在 → Create
		var existing Proxy
		err = s.db.Unscoped().
			Where("ip = ? AND port = ? AND username = ?", p.IP, p.Port, p.Username).
			First(&existing).Error
		if err == nil {
			if existing.DeletedAt.Valid {
				updates := map[string]any{
					// gorm.Expr("NULL") 比 gorm.DeletedAt{} 更显式 — 直接告诉 GORM 写 NULL,
					// 不依赖 sql.NullTime{Valid:false} 的序列化行为,避免不同 GORM 版本歧义。
					"deleted_at":      gorm.Expr("NULL"),
					"password_cipher": p.PasswordCipher,
					"protocol":        p.Protocol,
					"location":        p.Location,
					"expires_at":      p.ExpiresAt,
					"status":          StatusUnknown,
					"enabled":         1,
					"updated_at":      time.Now(),
				}
				if err := s.db.Unscoped().Model(&Proxy{}).
					Where("id = ?", existing.ID).Updates(updates).Error; err != nil {
					errs = append(errs, line+": "+err.Error())
					continue
				}
				created++
				continue
			}
			skipped++
			continue
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			errs = append(errs, line+": "+err.Error())
			continue
		}
		if err := s.db.Create(p).Error; err != nil {
			errs = append(errs, line+": "+err.Error())
			continue
		}
		created++
	}
	return
}

// parseLine 解析 "ip|port|user|pass|expire" 与可选地区。
func parseLine(line, location string) (*Proxy, error) {
	parts := strings.Split(line, "|")
	if len(parts) < 4 {
		return nil, errors.New("字段不足,期望 ip|port|user|pass|expire")
	}
	ip := strings.TrimSpace(parts[0])
	if net.ParseIP(ip) == nil {
		return nil, errors.New("IP 格式不正确")
	}
	var port uint
	_, err := fmt.Sscanf(strings.TrimSpace(parts[1]), "%d", &port)
	if err != nil || port == 0 {
		return nil, errors.New("端口不正确")
	}
	p := &Proxy{
		IP:             ip,
		Port:           port,
		Username:       strings.TrimSpace(parts[2]),
		PasswordCipher: strings.TrimSpace(parts[3]),
		Protocol:       "http",
		Location:       location,
		Status:         StatusUnknown,
		Enabled:        1,
	}
	if len(parts) >= 5 {
		expRaw := strings.TrimSpace(parts[4])
		// 支持 2026-05-08 或 2026-05-08 23:59:59
		for _, layout := range []string{"2006-01-02", "2006-01-02 15:04:05", time.RFC3339} {
			if t, err := time.Parse(layout, expRaw); err == nil {
				exp := t
				p.ExpiresAt = &exp
				break
			}
		}
	}
	return p, nil
}

// List 列表。
func (s *Service) List(keyword, status string, page, pageSize int) ([]Proxy, int64, error) {
	q := s.db.Model(&Proxy{})
	if keyword != "" {
		k := "%" + keyword + "%"
		q = q.Where("ip LIKE ? OR location LIKE ?", k, k)
	}
	if status != "" {
		q = q.Where("status = ?", status)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = 30
	}
	var rows []Proxy
	if err := q.Order("id DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	if err := s.decorateListRows(rows); err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

// QuotaSummary summarizes current, fresh provider snapshots for the admin header.
// Proxies without a current snapshot are intentionally excluded from GB totals.
type QuotaSummary struct {
	TotalQuotaGB     float64 `json:"total_quota_gb"`
	TotalUsedGB      float64 `json:"total_used_gb"`
	HighestUsageGB   float64 `json:"highest_usage_gb"`
	HighestUsageRate float64 `json:"highest_usage_ratio"`
	HighestProxyIP   string  `json:"highest_proxy_ip"`
	BlockedCount     int64   `json:"blocked_count"`
	UnknownCount     int64   `json:"unknown_count"`
}

func (s *Service) QuotaSummary() (QuotaSummary, error) {
	var rows []Proxy
	if err := s.db.Find(&rows).Error; err != nil {
		return QuotaSummary{}, err
	}
	if err := s.decorateListRows(rows); err != nil {
		return QuotaSummary{}, err
	}
	var out QuotaSummary
	for _, row := range rows {
		if row.Quota == nil || row.Quota.State == QuotaStateUnknown || row.Quota.State == QuotaStateStale {
			out.UnknownCount++
			continue
		}
		out.TotalQuotaGB += row.Quota.QuotaGB
		out.TotalUsedGB += row.Quota.UsedGB
		if row.Quota.UsageRatio > out.HighestUsageRate {
			out.HighestUsageRate = row.Quota.UsageRatio
			out.HighestUsageGB = row.Quota.UsedGB
			out.HighestProxyIP = row.IP
		}
		if row.Quota.State == QuotaStateBlocked {
			out.BlockedCount++
		}
	}
	return out, nil
}

const (
	quotaWarningRatio      = 0.80
	quotaDeprioritizeRatio = 0.90
	quotaBlockRatio        = 0.95
	usageSnapshotMaxAge    = 24 * time.Hour
)

// SetUsageSnapshot upserts the provider's manually copied usage for one billing cycle.
// The provider's displayed decimal GB is deliberately kept as-is; no GiB conversion is
// performed because the provider is the billing authority.
func (s *Service) SetUsageSnapshot(proxyID int64, periodStart time.Time, periodEnd *time.Time,
	quotaGB, usedGB float64, note string, updatedBy int64) (*UsageSnapshot, error) {
	if proxyID <= 0 {
		return nil, errors.New("proxy_id required")
	}
	if periodStart.IsZero() {
		return nil, errors.New("period_start required")
	}
	if periodEnd != nil && periodEnd.Before(periodStart) {
		return nil, errors.New("period_end must not be before period_start")
	}
	if math.IsNaN(quotaGB) || math.IsInf(quotaGB, 0) || quotaGB <= 0 {
		return nil, errors.New("quota_gb must be greater than 0")
	}
	if math.IsNaN(usedGB) || math.IsInf(usedGB, 0) || usedGB < 0 {
		return nil, errors.New("used_gb must not be negative")
	}
	if noteRunes := []rune(note); len(noteRunes) > 500 {
		note = string(noteRunes[:500])
	}

	var out UsageSnapshot
	periodStartKey := periodStart.Format("2006-01-02")
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var p Proxy
		if err := tx.First(&p, proxyID).Error; err != nil {
			return err
		}
		now := time.Now()
		row := UsageSnapshot{
			ProxyID: proxyID, PeriodStart: periodStart, PeriodEnd: periodEnd,
			QuotaGB: quotaGB, UsedGB: usedGB, CapturedAt: now,
			Note: note, UpdatedBy: updatedBy, CreatedAt: now, UpdatedAt: now,
		}
		if err := tx.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "proxy_id"}, {Name: "period_start"}},
			DoUpdates: clause.AssignmentColumns([]string{
				"period_end", "quota_gb", "used_gb", "captured_at", "note", "updated_by", "updated_at",
			}),
		}).Create(&row).Error; err != nil {
			return err
		}
		return tx.Where("proxy_id = ? AND period_start = ?", proxyID, periodStartKey).First(&out).Error
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// decorateListRows attaches quota and assignment summaries to admin list rows.
func (s *Service) decorateListRows(rows []Proxy) error {
	if len(rows) == 0 {
		return nil
	}
	ids := make([]int64, 0, len(rows))
	for _, p := range rows {
		ids = append(ids, p.ID)
	}

	var snapshots []UsageSnapshot
	if err := s.db.Where("proxy_id IN ?", ids).
		Order("period_start DESC, captured_at DESC").Find(&snapshots).Error; err != nil {
		return err
	}
	latest := make(map[int64]UsageSnapshot, len(snapshots))
	for _, row := range snapshots {
		if _, exists := latest[row.ProxyID]; !exists {
			latest[row.ProxyID] = row
		}
	}

	type bindingStat struct {
		ProxyID        int64      `gorm:"column:proxy_id"`
		BindingCount   int64      `gorm:"column:binding_count"`
		LastAssignedAt *time.Time `gorm:"column:last_assigned_at"`
	}
	var stats []bindingStat
	if err := s.db.Model(&Assignment{}).
		Select("proxy_id, COUNT(*) AS binding_count, MAX(assigned_at) AS last_assigned_at").
		Where("proxy_id IN ?", ids).Group("proxy_id").Scan(&stats).Error; err != nil {
		return err
	}
	statByProxy := make(map[int64]bindingStat, len(stats))
	for _, st := range stats {
		statByProxy[st.ProxyID] = st
	}
	var assignments []struct{ ProxyID, Total int64 }
	if err := s.db.Model(&AgentProxy{}).Select("proxy_id, COUNT(*) AS total").Where("proxy_id IN ?", ids).Group("proxy_id").Scan(&assignments).Error; err != nil {
		return err
	}
	agents := make(map[int64]int64, len(assignments))
	for _, row := range assignments {
		agents[row.ProxyID] = row.Total
	}
	now := time.Now()
	for i := range rows {
		p := &rows[i]
		p.AssignedAgentCount = agents[p.ID]
		if st, ok := statByProxy[p.ID]; ok {
			p.BindingCount = st.BindingCount
			p.LastAssignedAt = st.LastAssignedAt
		}
		if row, ok := latest[p.ID]; ok {
			p.Quota = quotaDisplay(&row, now)
		} else {
			p.Quota = &QuotaDisplay{State: QuotaStateUnknown}
		}
	}
	return nil
}

func quotaDisplay(row *UsageSnapshot, now time.Time) *QuotaDisplay {
	if row == nil {
		return &QuotaDisplay{State: QuotaStateUnknown}
	}
	ratio := 0.0
	if row.QuotaGB > 0 {
		ratio = row.UsedGB / row.QuotaGB
	}
	state := quotaState(ratio)
	today := now.Format("2006-01-02")
	current := row.PeriodStart.Format("2006-01-02") <= today &&
		(row.PeriodEnd == nil || row.PeriodEnd.Format("2006-01-02") >= today)
	if !current || now.Sub(row.CapturedAt) > usageSnapshotMaxAge {
		state = QuotaStateStale
	}
	out := &QuotaDisplay{
		PeriodStart: row.PeriodStart.Format("2006-01-02"),
		QuotaGB:     row.QuotaGB, UsedGB: row.UsedGB, UsageRatio: ratio,
		State: state, CapturedAt: row.CapturedAt.Format(time.RFC3339),
	}
	if row.PeriodEnd != nil {
		out.PeriodEnd = row.PeriodEnd.Format("2006-01-02")
	}
	return out
}

// QuotaDisplayForSnapshot converts a just-saved snapshot to the public admin view.
func QuotaDisplayForSnapshot(row *UsageSnapshot) *QuotaDisplay {
	return quotaDisplay(row, time.Now())
}

func quotaState(ratio float64) string {
	switch {
	case ratio >= quotaBlockRatio:
		return QuotaStateBlocked
	case ratio >= quotaDeprioritizeRatio:
		return QuotaStateDeprioritize
	case ratio >= quotaWarningRatio:
		return QuotaStateWarning
	default:
		return QuotaStateNormal
	}
}

// proxyUsable is the single health gate for sticky bindings. Dedicated mode does
// not get an exception: an existing binding remains sticky only while the proxy is
// healthy, enabled, and unexpired. Once any of those checks fails, callers must
// release it and select another candidate.
func proxyUsable(p *Proxy, now time.Time) bool {
	return p != nil && p.Status == StatusHealthy && p.Enabled == 1 &&
		(p.ExpiresAt == nil || now.Before(*p.ExpiresAt))
}

type proxyCandidate struct {
	proxy            Proxy
	knownUsage       bool
	usageRatio       float64
	fixedTenantCount int64
	lastAssignedAt   *time.Time
}

// selectProxyCandidate applies the traffic-aware ordering to an already filtered
// candidate set. The caller must pass a transaction when the result will be bound.
// Existing bindings are handled by callers before this method and are intentionally
// not blocked by quota thresholds; only new bindings are protected.
func (s *Service) selectProxyCandidate(tx *gorm.DB, excluded []int64, now time.Time) (*Proxy, error) {
	return s.selectProxyCandidateOrdered(tx, excluded, now, false, nil)
}

func (s *Service) selectFixedProxyCandidate(tx *gorm.DB, excluded []int64, now time.Time) (*Proxy, error) {
	return s.selectProxyCandidateOrdered(tx, excluded, now, true, nil)
}

func (s *Service) selectProxyCandidateOrdered(tx *gorm.DB, excluded []int64, now time.Time, preferFixedBalance bool, allowedIDs []int64) (*Proxy, error) {
	if allowedIDs != nil && len(allowedIDs) == 0 {
		return nil, nil
	}
	q := tx.Model(&Proxy{}).
		Where("status = ? AND enabled = 1", StatusHealthy).
		Where("expires_at IS NULL OR expires_at > ?", now)
	if allowedIDs != nil {
		q = q.Where("id IN ?", allowedIDs)
	}
	if len(excluded) > 0 {
		q = q.Where("id NOT IN ?", excluded)
	}
	var rows []Proxy
	if err := q.Clauses(clause.Locking{Strength: "UPDATE"}).Find(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	ids := make([]int64, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	usageByProxy, err := s.currentUsageMap(tx, ids, now)
	if err != nil {
		return nil, err
	}
	statsByProxy, err := s.assignmentStats(tx, ids)
	if err != nil {
		return nil, err
	}
	fixedCounts := make(map[int64]int64)
	if preferFixedBalance {
		fixedCounts, err = s.fixedTenantCounts(tx, ids)
		if err != nil {
			return nil, err
		}
	}

	candidates := make([]proxyCandidate, 0, len(rows))
	knownEligible := false
	unknownCount := 0
	for _, row := range rows {
		candidate := proxyCandidate{proxy: row}
		if usage, ok := usageByProxy[row.ID]; ok {
			candidate.knownUsage = true
			if usage.QuotaGB > 0 {
				candidate.usageRatio = usage.UsedGB / usage.QuotaGB
			}
			if candidate.usageRatio < quotaBlockRatio {
				knownEligible = true
			}
		} else {
			unknownCount++
		}
		if st, ok := statsByProxy[row.ID]; ok {
			candidate.lastAssignedAt = st.LastAssignedAt
		}
		candidate.fixedTenantCount = fixedCounts[row.ID]
		candidates = append(candidates, candidate)
	}

	// If at least one current, fresh snapshot is usable, do not make an unreported
	// proxy the default hot spot. If all known snapshots are blocked, unknown proxies
	// are the only safe candidates left. If nothing is reported, use fair rotation.
	filtered := make([]proxyCandidate, 0, len(candidates))
	if knownEligible {
		for _, candidate := range candidates {
			if candidate.knownUsage && candidate.usageRatio < quotaBlockRatio {
				filtered = append(filtered, candidate)
			}
		}
	} else if unknownCount > 0 {
		for _, candidate := range candidates {
			if !candidate.knownUsage {
				filtered = append(filtered, candidate)
			}
		}
	} else {
		// All reported candidates are over the protection threshold.
		// No new binding may consume a potentially exhausted monthly package.
		return nil, nil
	}

	if preferFixedBalance {
		rankFixedProxyCandidates(filtered)
	} else {
		rankProxyCandidates(filtered)
	}
	if len(filtered) == 0 {
		return nil, nil
	}
	return &filtered[0].proxy, nil
}

func rankProxyCandidates(candidates []proxyCandidate) {
	sort.SliceStable(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if a.knownUsage != b.knownUsage {
			return a.knownUsage // known usage before unreported usage
		}
		if a.knownUsage && a.usageRatio != b.usageRatio {
			return a.usageRatio < b.usageRatio
		}
		if (a.lastAssignedAt == nil) != (b.lastAssignedAt == nil) {
			return a.lastAssignedAt == nil // never assigned first
		}
		if a.lastAssignedAt != nil && !a.lastAssignedAt.Equal(*b.lastAssignedAt) {
			return a.lastAssignedAt.Before(*b.lastAssignedAt)
		}
		return a.proxy.ID < b.proxy.ID
	})
}

func rankFixedProxyCandidates(candidates []proxyCandidate) {
	sort.SliceStable(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if a.fixedTenantCount != b.fixedTenantCount {
			return a.fixedTenantCount < b.fixedTenantCount
		}
		if a.knownUsage != b.knownUsage {
			return a.knownUsage
		}
		if a.knownUsage && a.usageRatio != b.usageRatio {
			return a.usageRatio < b.usageRatio
		}
		if (a.lastAssignedAt == nil) != (b.lastAssignedAt == nil) {
			return a.lastAssignedAt == nil
		}
		if a.lastAssignedAt != nil && !a.lastAssignedAt.Equal(*b.lastAssignedAt) {
			return a.lastAssignedAt.Before(*b.lastAssignedAt)
		}
		return a.proxy.ID < b.proxy.ID
	})
}

func (s *Service) fixedTenantCounts(tx *gorm.DB, ids []int64) (map[int64]int64, error) {
	out := make(map[int64]int64)
	if len(ids) == 0 {
		return out, nil
	}
	type row struct {
		ProxyID int64 `gorm:"column:proxy_id"`
		Count   int64 `gorm:"column:binding_count"`
	}
	var rows []row
	if err := tx.Model(&Assignment{}).
		Select("proxy_id, COUNT(DISTINCT account_id) AS binding_count").
		Where("platform_code = ? AND proxy_id IN ?", TenantProxyPlatformCode, ids).
		Group("proxy_id").Scan(&rows).Error; err != nil {
		return nil, err
	}
	for _, item := range rows {
		out[item.ProxyID] = item.Count
	}
	return out, nil
}

func (s *Service) currentUsageMap(tx *gorm.DB, ids []int64, now time.Time) (map[int64]UsageSnapshot, error) {
	out := make(map[int64]UsageSnapshot)
	if len(ids) == 0 {
		return out, nil
	}
	today := now.Format("2006-01-02")
	var rows []UsageSnapshot
	if err := tx.Where("proxy_id IN ?", ids).
		Where("period_start <= ? AND (period_end IS NULL OR period_end >= ?)", today, today).
		Where("captured_at >= ?", now.Add(-usageSnapshotMaxAge)).
		Order("period_start DESC, captured_at DESC").Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, row := range rows {
		if _, exists := out[row.ProxyID]; !exists {
			out[row.ProxyID] = row
		}
	}
	return out, nil
}

type proxyBindingStat struct {
	ProxyID        int64      `gorm:"column:proxy_id"`
	BindingCount   int64      `gorm:"column:binding_count"`
	LastAssignedAt *time.Time `gorm:"column:last_assigned_at"`
}

func (s *Service) assignmentStats(tx *gorm.DB, ids []int64) (map[int64]proxyBindingStat, error) {
	out := make(map[int64]proxyBindingStat)
	if len(ids) == 0 {
		return out, nil
	}
	var rows []proxyBindingStat
	if err := tx.Model(&Assignment{}).
		Select("proxy_id, COUNT(*) AS binding_count, MAX(assigned_at) AS last_assigned_at").
		Where("proxy_id IN ?", ids).Group("proxy_id").Scan(&rows).Error; err != nil {
		return nil, err
	}
	for _, row := range rows {
		out[row.ProxyID] = row
	}
	return out, nil
}

// lockProxyPool serializes allocation decisions across all assignment modes. The
// exclusion/capacity queries that follow are aggregate reads; locking the pool rows
// first prevents two concurrent transactions from both observing the same capacity.
func lockProxyPool(tx *gorm.DB) error {
	var rows []struct {
		ID int64 `gorm:"column:id"`
	}
	return tx.Model(&Proxy{}).Select("id").
		Clauses(clause.Locking{Strength: "UPDATE"}).Find(&rows).Error
}

// Delete 软删。
func (s *Service) Delete(id int64) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Delete(&Proxy{}, id).Error; err != nil {
			return err
		}
		return tx.Where("proxy_id = ?", id).Delete(&AgentProxy{}).Error
	})
}

// HealthSweep 扫所有 enabled=1 的 proxy 跑一次 CheckHealth。
//
// 用于 scheduler 定时调起。最大并行 5(避免一次性把 ipinfo.io 打满)。
// 单条失败不影响其他。返回 (健康数, 不健康数, 错误列表)。
//
// 自动停用策略:
//
//	last_check_note 形如 "fail:N",N 是连续失败次数。
//	N>=3 时自动 enabled=0;成功一次清零。
func (s *Service) HealthSweep(ctx context.Context) (int, int, []string) {
	var rows []Proxy
	if err := s.db.Where("enabled = 1").Find(&rows).Error; err != nil {
		return 0, 0, []string{"query: " + err.Error()}
	}
	if len(rows) == 0 {
		return 0, 0, nil
	}

	sem := make(chan struct{}, 5)
	var (
		mu    sync.Mutex
		okN   int
		failN int
		errs  []string
		wg    sync.WaitGroup
	)
	for i := range rows {
		p := rows[i]
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			res, err := s.CheckHealth(ctx, p.ID)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				failN++
				errs = append(errs, fmt.Sprintf("proxy#%d: %v", p.ID, err))
				return
			}
			if res != nil && res.Status == StatusHealthy {
				okN++
				s.resetFailCount(p.ID, res.LastCheckNote)
				return
			}
			failN++
			s.bumpFailCount(p.ID, res)
		}()
	}
	wg.Wait()
	return okN, failN, errs
}

// bumpFailCount last_check_note = "fail:N",N+=1;>=3 时自动 disable。
func (s *Service) bumpFailCount(id int64, res *Proxy) {
	var n int
	if res != nil {
		_, _ = fmt.Sscanf(res.LastCheckNote, "fail:%d", &n)
	}
	n++
	note := fmt.Sprintf("fail:%d", n)
	updates := map[string]any{"last_check_note": note, "updated_at": time.Now()}
	if n >= 3 {
		updates["enabled"] = 0
	}
	s.db.Model(&Proxy{}).Where("id = ?", id).Updates(updates)
}

// resetFailCount 健康检查通过 → 清零失败计数。
//
// note 是 CheckHealth 返回的"IP/OK"等业务文本,这里换成它,不再保留 "fail:N"。
func (s *Service) resetFailCount(id int64, note string) {
	// 只在原 note 形如 fail:N 时才覆盖,否则不动避免抹掉业务信息
	if note == "" {
		note = "OK"
	}
	s.db.Model(&Proxy{}).Where("id = ? AND last_check_note LIKE 'fail:%'", id).
		Update("last_check_note", note)
}

// SetEnabled 启停。
func (s *Service) SetEnabled(id int64, enabled int8) error {
	return s.db.Model(&Proxy{}).Where("id = ?", id).Updates(map[string]any{
		"enabled":    enabled,
		"updated_at": time.Now(),
	}).Error
}

// UpdateExpiry 更新单个代理的到期时间(nil 表示永久有效)。
// 不改动 enabled 与已有 proxy_assignments 绑定;若原状态为 expired 且新有效期
// 改为未来或永久,则重置状态为 unknown(等待测可用或巡检恢复 healthy);若新有效期
// 已早于当前时间,则同步标记为 expired。
func (s *Service) UpdateExpiry(id int64, expiresAt *time.Time) (*Proxy, error) {
	if id <= 0 {
		return nil, errors.New("proxy_id required")
	}
	var p Proxy
	if err := s.db.First(&p, id).Error; err != nil {
		return nil, err
	}
	now := time.Now()
	updates := map[string]any{
		"expires_at": expiresAt,
		"updated_at": now,
	}
	if expiresAt != nil && !expiresAt.After(now) {
		updates["status"] = StatusExpired
		updates["last_check_note"] = "代理已过期"
		p.Status = StatusExpired
		p.LastCheckNote = "代理已过期"
	} else if p.Status == StatusExpired {
		updates["status"] = StatusUnknown
		if p.LastCheckNote == "代理已过期" {
			updates["last_check_note"] = ""
			p.LastCheckNote = ""
		}
		p.Status = StatusUnknown
	}
	if err := s.db.Model(&Proxy{}).Where("id = ?", id).Updates(updates).Error; err != nil {
		return nil, err
	}
	p.ExpiresAt = expiresAt
	p.UpdatedAt = now
	return &p, nil
}

// CheckHealth 对单个代理做一次可用性检查(请求 ipinfo.io)。
func (s *Service) CheckHealth(ctx context.Context, id int64) (*Proxy, error) {
	var p Proxy
	if err := s.db.First(&p, id).Error; err != nil {
		return nil, err
	}
	if p.ExpiresAt != nil && time.Now().After(*p.ExpiresAt) {
		s.markStatus(id, StatusExpired, 0, "代理已过期")
		p.Status = StatusExpired
		return &p, nil
	}
	pwd := ""
	if p.PasswordCipher != "" {
		if v, err := s.cipher.Decrypt(p.PasswordCipher); err == nil {
			pwd = string(v)
		}
	}
	proxyURL := buildProxyURL(p.Protocol, p.IP, p.Port, p.Username, pwd)
	parsed, err := url.Parse(proxyURL)
	if err != nil {
		s.markStatus(id, StatusFailed, 0, "代理 URL 解析失败: "+err.Error())
		p.Status = StatusFailed
		return &p, nil
	}
	tr := &http.Transport{
		Proxy:                 http.ProxyURL(parsed),
		ResponseHeaderTimeout: 10 * time.Second,
	}
	client := &http.Client{Transport: tr, Timeout: 12 * time.Second}
	start := time.Now()
	req, _ := http.NewRequestWithContext(ctx, "GET", "https://ipinfo.io/ip", nil)
	resp, err := client.Do(req)
	if err != nil {
		s.markStatus(id, StatusFailed, 0, err.Error())
		p.Status = StatusFailed
		return &p, nil
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
	latency := int(time.Since(start).Milliseconds())
	if resp.StatusCode >= 400 {
		s.markStatus(id, StatusFailed, latency, fmt.Sprintf("HTTP %d", resp.StatusCode))
		p.Status = StatusFailed
		return &p, nil
	}
	note := strings.TrimSpace(string(body))
	if note == "" {
		note = "OK"
	}
	s.markStatus(id, StatusHealthy, latency, note)
	p.Status = StatusHealthy
	p.LastCheckLatencyMs = latency
	return &p, nil
}

func (s *Service) markStatus(id int64, status string, latencyMs int, note string) {
	now := time.Now()
	if len(note) > 500 {
		note = note[:500]
	}
	s.db.Model(&Proxy{}).Where("id = ?", id).Updates(map[string]any{
		"status":                status,
		"last_check_at":         now,
		"last_check_latency_ms": latencyMs,
		"last_check_note":       note,
		"updated_at":            now,
	})
}

// Assign 为指定 (platform_code, account_id) 分配一个代理:
//
//  1. 若已绑定且代理仍 healthy/enabled/未过期 → 直接复用(固定出口也没有故障例外)
//  2. 否则按流量快照与最近分配时间公平挑一个新的:
//     - status=healthy && enabled=1 && (expires_at IS NULL OR expires_at > now)
//     - 同 platform_code 还未占用的(必须)
//     - 当前周期使用率最低;无快照时按最近分配时间轮询
//  3. UPSERT proxy_assignments
//
// 返回 *Proxy(可能为 nil,代表暂无可用代理)。
func (s *Service) Assign(platformCode string, accountID int64) (*Proxy, error) {
	platformCode = strings.TrimSpace(platformCode)
	if platformCode == "" || accountID <= 0 {
		return nil, errors.New("platform_code and account_id required")
	}
	var selected *Proxy
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := lockProxyPool(tx); err != nil {
			return err
		}
		var existing Assignment
		err := tx.Where("platform_code = ? AND account_id = ?", platformCode, accountID).
			Clauses(clause.Locking{Strength: "UPDATE"}).First(&existing).Error
		if err == nil {
			var p Proxy
			if e := tx.First(&p, existing.ProxyID).Error; e == nil && proxyUsable(&p, time.Now()) {
				selected = &p
				return nil
			}
			if err := tx.Delete(&Assignment{}, existing.ID).Error; err != nil {
				return err
			}
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}

		var taken []int64
		if err := tx.Model(&Assignment{}).
			Where("platform_code = ?", platformCode).
			Pluck("proxy_id", &taken).Error; err != nil {
			return err
		}
		p, err := s.selectProxyCandidate(tx, taken, time.Now())
		if err != nil || p == nil {
			selected = p
			return err
		}
		if err := tx.Create(&Assignment{
			PlatformCode: platformCode, AccountID: accountID,
			ProxyID: p.ID, AssignedAt: time.Now(),
		}).Error; err != nil {
			return err
		}
		selected = p
		return nil
	})
	return selected, err
}

// Release 解除 (platform, account) 的绑定。
func (s *Service) Release(platformCode string, accountID int64) error {
	return s.db.Where("platform_code = ? AND account_id = ?", platformCode, accountID).
		Delete(&Assignment{}).Error
}

// ── 共享·按平台隔离分配(自媒体发文用) ──
//
// 与「租户固定出口 AssignForTenant」相对:普通模式仍受同平台容量限制,但同一个
// platform_code 下最多挂 capN 个不同账号(平台风控只在意"同平台同 IP 几个账号",
// 不同平台共用同一 IP 是正常人类行为)。
//
// 不变量:
//   - accountID 必须是真实 platform_accounts.id —— SweepStaleAssignments 第 3 条按
//     account_id ∈ platform_accounts.id 清理非租户级绑定,用别的键(如 tenantID)会被误删。
//   - 固定出口不代表排他占用；*tenant* 代理仍可进入普通共享候选池。
//   - capN<1 视为 1(同平台一代理一账号,与旧 Assign 行为一致)。

// pickSharedProxy 按共享规则挑一条可用代理(只读,不写绑定)。
// 候选在保留平台容量的前提下按流量快照和最近分配时间公平排序。
// 返回 nil 表示暂无可用代理(由调用方按 require_proxy 决定降级或失败)。
func (s *Service) pickSharedProxy(platformCode string, capN int, excludedIDs, allowedIDs []int64) (*Proxy, error) {
	if capN < 1 {
		capN = 1
	}
	var selected *Proxy
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := lockProxyPool(tx); err != nil {
			return err
		}
		// 同 platform_code 下已达 capN 个账号的代理不能再用于普通共享绑定。
		var full []int64
		if err := tx.Model(&Assignment{}).
			Where("platform_code = ?", platformCode).
			Group("proxy_id").
			Having("COUNT(*) >= ?", capN).
			Pluck("proxy_id", &full).Error; err != nil {
			return err
		}
		excluded := make([]int64, 0, len(full)+len(excludedIDs))
		seen := make(map[int64]struct{}, len(full)+len(excludedIDs))
		for _, id := range append(full, excludedIDs...) {
			if id <= 0 {
				continue
			}
			if _, ok := seen[id]; ok {
				continue
			}
			seen[id] = struct{}{}
			excluded = append(excluded, id)
		}
		candidate, err := s.selectProxyCandidateOrdered(tx, excluded, time.Now(), false, allowedIDs)
		selected = candidate
		return err
	})
	if err == nil && selected == nil && allowedIDs != nil {
		return nil, ErrProxyUnavailable
	}
	return selected, err
}

func (s *Service) PickSharedProxyInPool(platformCode string, capN int, excludedIDs, allowedIDs []int64) (*Proxy, error) {
	if len(allowedIDs) == 0 {
		return nil, ErrProxyUnavailable
	}
	platformCode = strings.TrimSpace(platformCode)
	if platformCode == "" {
		return nil, errors.New("platform_code required")
	}
	return s.pickSharedProxy(platformCode, capN, excludedIDs, allowedIDs)
}

// PickSharedProxy 只读挑一条共享代理(不写绑定),用于「账号尚未落库的首次登录」:
// 此刻 platform_accounts.id 还不存在,无法写 (platform, account) 绑定,只能临时拿一条
// 代理用于登录画面;登录成功落库后,调用方必须用 SeedSharedBinding 把挑中的这条种子绑定
// 到真实账号 id —— QQ/企鹅号等平台的会话强绑登录 IP,若发文期 AssignShared 另挑一条,
// 换 IP 访问即被踢回登录页、账号被误标失效("刚登录一会就失效"的根因之一)。
func (s *Service) PickSharedProxy(platformCode string, capN int) (*Proxy, error) {
	platformCode = strings.TrimSpace(platformCode)
	if platformCode == "" {
		return nil, errors.New("platform_code required")
	}
	return s.pickSharedProxy(platformCode, capN, nil, nil)
}

// PickSharedProxyExcluding is the retry form used only while a new account has
// no sticky binding yet. It never changes an existing account's egress. The
// caller records each rejected candidate and atomically binds the first route
// whose read-only platform validation succeeds.
func (s *Service) PickSharedProxyExcluding(platformCode string, capN int, excludedIDs []int64) (*Proxy, error) {
	platformCode = strings.TrimSpace(platformCode)
	if platformCode == "" {
		return nil, errors.New("platform_code required")
	}
	return s.pickSharedProxy(platformCode, capN, excludedIDs, nil)
}

// SeedSharedBinding 把 (platformCode, accountID) 的共享绑定显式落到指定代理 —— 「新增账号登录」
// 收尾用:登录期账号未落库只能 PickSharedProxy 临时挑一条,账号落库后把挑中的这条绑定成该账号
// 的稳定出口,保证「登录 IP = 发文/检测 IP」。幂等 UPSERT:已指向 proxyID → no-op;指向别的
// 代理 → 改指 proxyID(登录态活在登录 IP 上,以登录侧为准)。事务提交前会再次校验代理可用性;
// 带 capN 的事务调用还会复核平台容量,避免长登录和并发选择提交失效或超额绑定。
func (s *Service) SeedSharedBinding(platformCode string, accountID, proxyID int64) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		return s.SeedSharedBindingInTx(tx, platformCode, accountID, proxyID, 0)
	})
}

// SeedSharedBindingInTx is the transactional form used when a newly validated
// account and its stable egress must become visible atomically. The caller owns
// the transaction; failures roll back both the account credentials and binding.
func (s *Service) SeedSharedBindingInTx(tx *gorm.DB, platformCode string, accountID, proxyID int64, capN int) error {
	platformCode = strings.TrimSpace(platformCode)
	if tx == nil || platformCode == "" || accountID <= 0 || proxyID <= 0 {
		return errors.New("platform_code, account_id and proxy_id required")
	}
	// Seeding is the final step of a temporary login selection. Keep it in the
	// same serialized allocation lane so concurrent callbacks cannot race the
	// unique (platform, account) binding.
	if err := lockProxyPool(tx); err != nil {
		return err
	}
	p, err := s.fixedProxyByID(tx, proxyID, time.Now())
	if err != nil {
		return err
	}
	var existing Assignment
	err = tx.Where("platform_code = ? AND account_id = ?", platformCode, accountID).
		Clauses(clause.Locking{Strength: "UPDATE"}).First(&existing).Error
	if err == nil && existing.ProxyID == proxyID {
		return nil
	}
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	if capN > 0 {
		var bindings int64
		if countErr := tx.Model(&Assignment{}).
			Where("platform_code = ? AND proxy_id = ? AND account_id <> ?", platformCode, proxyID, accountID).
			Count(&bindings).Error; countErr != nil {
			return countErr
		}
		if bindings >= int64(capN) {
			return ErrProxyUnavailable
		}
	}
	switch {
	case err == nil:
		return tx.Model(&Assignment{}).Where("id = ?", existing.ID).
			Updates(map[string]any{"proxy_id": p.ID, "assigned_at": time.Now()}).Error
	case errors.Is(err, gorm.ErrRecordNotFound):
		return tx.Create(&Assignment{
			PlatformCode: platformCode,
			AccountID:    accountID,
			ProxyID:      p.ID,
			AssignedAt:   time.Now(),
		}).Error
	default:
		return err
	}
}

// ClearSharedBindingInTx publishes a direct desktop route by removing a stale
// per-account proxy marker in the same serialized lane used for assignment.
func (s *Service) ClearSharedBindingInTx(tx *gorm.DB, platformCode string, accountID int64) error {
	platformCode = strings.TrimSpace(platformCode)
	if tx == nil || platformCode == "" || accountID <= 0 {
		return errors.New("platform_code and account_id required")
	}
	if err := lockProxyPool(tx); err != nil {
		return err
	}
	return tx.Where("platform_code = ? AND account_id = ?", platformCode, accountID).Delete(&Assignment{}).Error
}

// AssignShared 为 (platformCode, accountID) 绑定一条共享代理:已绑定且仍可用直接复用;
// 否则按共享规则挑一条并 UPSERT 绑定。用于发布、健康检测、以及账号已存在的重新登录,
// 保证同一账号每次发文走同一个出口 IP(稳定 = 不触发设备指纹漂移风控)。
func (s *Service) AssignShared(platformCode string, accountID int64, capN int) (*Proxy, error) {
	return s.assignShared(platformCode, accountID, capN, nil)
}

func (s *Service) AssignSharedInPool(platformCode string, accountID int64, capN int, allowedIDs []int64) (*Proxy, error) {
	if len(allowedIDs) == 0 {
		return nil, ErrProxyUnavailable
	}
	return s.assignShared(platformCode, accountID, capN, allowedIDs)
}

func (s *Service) assignShared(platformCode string, accountID int64, capN int, allowedIDs []int64) (*Proxy, error) {
	platformCode = strings.TrimSpace(platformCode)
	if platformCode == "" || accountID <= 0 {
		return nil, errors.New("platform_code and account_id required")
	}
	if capN < 1 {
		capN = 1
	}
	var selected *Proxy
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := lockProxyPool(tx); err != nil {
			return err
		}
		// 已绑定且代理仍可用 → 复用。配额阈值只限制新绑定，保护粘性 IP。
		var existing Assignment
		err := tx.Where("platform_code = ? AND account_id = ?", platformCode, accountID).
			Clauses(clause.Locking{Strength: "UPDATE"}).First(&existing).Error
		if err == nil {
			var p Proxy
			if (allowedIDs == nil || slices.Contains(allowedIDs, existing.ProxyID)) && tx.First(&p, existing.ProxyID).Error == nil && proxyUsable(&p, time.Now()) {
				selected = &p
				return nil
			}
			if err := tx.Delete(&Assignment{}, existing.ID).Error; err != nil {
				return err
			}
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}

		// 固定出口代理可以共享；普通账号只受本平台容量上限约束。
		var full []int64
		if err := tx.Model(&Assignment{}).
			Where("platform_code = ?", platformCode).
			Group("proxy_id").Having("COUNT(*) >= ?", capN).
			Pluck("proxy_id", &full).Error; err != nil {
			return err
		}
		p, err := s.selectProxyCandidateOrdered(tx, full, time.Now(), false, allowedIDs)
		if err != nil || p == nil {
			selected = p
			return err
		}
		if err := tx.Create(&Assignment{
			PlatformCode: platformCode, AccountID: accountID,
			ProxyID: p.ID, AssignedAt: time.Now(),
		}).Error; err != nil {
			return err
		}
		selected = p
		return nil
	})
	if err == nil && selected == nil && allowedIDs != nil {
		return nil, ErrProxyUnavailable
	}
	return selected, err
}

// TenantProxyPlatformCode "企业固定出口代理"占位 platform_code。
//
// 含义:同一租户在所有平台共用同一个代理 IP。这是 metric domain 的需求——
// 用户期望"每个企业长期使用一个固定出口 IP"。同一代理允许被多个企业共享。
// proxy_assignments 表里:
//
//	platform_code = "*tenant*"   account_id = tenant_id  → 租户级
//	platform_code = "doubao"    account_id = account_id  → 老的"账号级"
const TenantProxyPlatformCode = "*tenant*"

// FixedRouteProxy 是管理端可见的固定出口信息。它刻意不包含端口和鉴权信息。
type FixedRouteProxy struct {
	ID                 int64  `json:"id"`
	IP                 string `json:"ip"`
	Location           string `json:"location,omitempty"`
	Status             string `json:"status"`
	BindingTenantCount int64  `json:"binding_tenant_count"`
}

// FixedRoute 描述企业的固定出口配置与可手动选择的健康代理。
type FixedRoute struct {
	Enabled    bool              `json:"enabled"`
	State      string            `json:"state"`
	Proxy      *FixedRouteProxy  `json:"proxy"`
	Candidates []FixedRouteProxy `json:"candidates"`
}

// FixedRouteReconcileReport 是启动历史对账的汇总。
type FixedRouteReconcileReport struct {
	Assigned int      `json:"assigned"`
	Pending  int      `json:"pending"`
	Released int64    `json:"released"`
	Warnings []string `json:"warnings,omitempty"`
}

func (s *Service) fixedProxyByID(tx *gorm.DB, proxyID int64, now time.Time) (*Proxy, error) {
	var p Proxy
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&p, proxyID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("%w: proxy_id=%d", ErrProxyNotEligible, proxyID)
		}
		return nil, err
	}
	if !proxyUsable(&p, now) {
		return nil, fmt.Errorf("%w: proxy_id=%d", ErrProxyNotEligible, proxyID)
	}
	usage, err := s.currentUsageMap(tx, []int64{proxyID}, now)
	if err != nil {
		return nil, err
	}
	if row, ok := usage[proxyID]; ok && row.QuotaGB > 0 && row.UsedGB/row.QuotaGB >= quotaBlockRatio {
		return nil, fmt.Errorf("%w: proxy_id=%d traffic blocked", ErrProxyNotEligible, proxyID)
	}
	return &p, nil
}

func findAssignment(tx *gorm.DB, platformCode string, tenantID int64) (*Assignment, error) {
	var row Assignment
	err := tx.Where("platform_code = ? AND account_id = ?", platformCode, tenantID).
		Clauses(clause.Locking{Strength: "UPDATE"}).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func bindFixedAssignment(tx *gorm.DB, tenantID int64, existing *Assignment, p *Proxy) error {
	now := time.Now()
	if existing == nil {
		if err := tx.Create(&Assignment{
			PlatformCode: TenantProxyPlatformCode,
			AccountID:    tenantID,
			ProxyID:      p.ID,
			AssignedAt:   now,
			Note:         "enterprise fixed outbound IP",
		}).Error; err != nil {
			return err
		}
	} else if existing.ProxyID != p.ID {
		if err := tx.Model(&Assignment{}).Where("id = ?", existing.ID).
			Updates(map[string]any{"proxy_id": p.ID, "assigned_at": now, "note": "enterprise fixed outbound IP"}).Error; err != nil {
			return err
		}
	}
	return tx.Where("platform_code = ? AND account_id = ?", TenantSharedPlatformCode, tenantID).
		Delete(&Assignment{}).Error
}

// assignFixedForTenantTx normalizes historical fixed/shared markers and assigns a
// fixed route. unavailable=true is returned after stale markers have been removed;
// the caller decides whether those changes should commit or roll back.
func (s *Service) assignFixedForTenantTx(tx *gorm.DB, tenantID int64, requestedProxyID int64, reassign bool, allowedIDs []int64) (*Proxy, bool, error) {
	if requestedProxyID > 0 && allowedIDs != nil && !slices.Contains(allowedIDs, requestedProxyID) {
		return nil, false, fmt.Errorf("%w：不在所属代理商可用 IP 池内", ErrProxyNotEligible)
	}
	now := time.Now()
	fixed, err := findAssignment(tx, TenantProxyPlatformCode, tenantID)
	if err != nil {
		return nil, false, err
	}
	shared, err := findAssignment(tx, TenantSharedPlatformCode, tenantID)
	if err != nil {
		return nil, false, err
	}

	if requestedProxyID > 0 {
		p, err := s.fixedProxyByID(tx, requestedProxyID, now)
		if err != nil {
			return nil, false, err
		}
		if err := bindFixedAssignment(tx, tenantID, fixed, p); err != nil {
			return nil, false, err
		}
		return p, false, nil
	}

	if !reassign && fixed != nil && (allowedIDs == nil || slices.Contains(allowedIDs, fixed.ProxyID)) {
		var p Proxy
		if err := tx.First(&p, fixed.ProxyID).Error; err == nil && proxyUsable(&p, now) {
			if err := tx.Where("platform_code = ? AND account_id = ?", TenantSharedPlatformCode, tenantID).
				Delete(&Assignment{}).Error; err != nil {
				return nil, false, err
			}
			return &p, false, nil
		}
	}
	if !reassign && shared != nil && (allowedIDs == nil || slices.Contains(allowedIDs, shared.ProxyID)) {
		var p Proxy
		if err := tx.First(&p, shared.ProxyID).Error; err == nil && proxyUsable(&p, now) {
			if err := bindFixedAssignment(tx, tenantID, fixed, &p); err != nil {
				return nil, false, err
			}
			return &p, false, nil
		}
	}

	var excluded []int64
	if reassign && fixed != nil {
		excluded = append(excluded, fixed.ProxyID)
	}
	if fixed != nil {
		if err := tx.Delete(&Assignment{}, fixed.ID).Error; err != nil {
			return nil, false, err
		}
		fixed = nil
	}
	if shared != nil {
		if err := tx.Delete(&Assignment{}, shared.ID).Error; err != nil {
			return nil, false, err
		}
	}
	p, err := s.selectProxyCandidateOrdered(tx, excluded, now, true, allowedIDs)
	if err != nil {
		return nil, false, err
	}
	if p == nil {
		return nil, true, nil
	}
	if err := bindFixedAssignment(tx, tenantID, nil, p); err != nil {
		return nil, false, err
	}
	return p, false, nil
}

// AssignForTenant 为整个租户分配固定出口代理。健康绑定长期复用；失效时仅新会话
// 会重新分配，已启动会话继续使用自身锁定的 proxy_id，不在会话内切换。
func (s *Service) AssignForTenant(tenantID int64) (*Proxy, error) {
	return s.assignForTenant(tenantID, nil)
}

func (s *Service) AssignForTenantInPool(tenantID int64, allowedIDs []int64) (*Proxy, error) {
	if tenantID <= 0 {
		return nil, errors.New("tenant_id required")
	}
	if len(allowedIDs) == 0 {
		return nil, ErrProxyUnavailable
	}
	var selected *Proxy
	unavailable := false
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := lockProxyPool(tx); err != nil {
			return err
		}
		now := time.Now()
		existing, err := findAssignment(tx, SelfmediaTenantProxyPlatformCode, tenantID)
		if err != nil {
			return err
		}
		if existing != nil && slices.Contains(allowedIDs, existing.ProxyID) {
			var p Proxy
			if err := tx.First(&p, existing.ProxyID).Error; err == nil && proxyUsable(&p, now) {
				selected = &p
				return nil
			}
		}
		if existing != nil {
			if err := tx.Delete(&Assignment{}, existing.ID).Error; err != nil {
				return err
			}
		}
		p, err := s.selectProxyCandidateOrdered(tx, nil, now, true, allowedIDs)
		if err != nil {
			return err
		}
		if p == nil {
			unavailable = true
			return nil
		}
		if err := tx.Create(&Assignment{
			PlatformCode: SelfmediaTenantProxyPlatformCode,
			AccountID:    tenantID,
			ProxyID:      p.ID,
			AssignedAt:   now,
			Note:         "selfmedia agent-pool fixed outbound IP",
		}).Error; err != nil {
			return err
		}
		selected = p
		return nil
	})
	if err != nil {
		return nil, err
	}
	if unavailable {
		return nil, ErrProxyUnavailable
	}
	return selected, nil
}

func (s *Service) assignForTenant(tenantID int64, allowedIDs []int64) (*Proxy, error) {
	if tenantID <= 0 {
		return nil, errors.New("tenant_id required")
	}
	var selected *Proxy
	unavailable := false
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := lockProxyPool(tx); err != nil {
			return err
		}
		var err error
		selected, unavailable, err = s.assignFixedForTenantTx(tx, tenantID, 0, false, allowedIDs)
		return err
	})
	if err != nil {
		return nil, err
	}
	if unavailable {
		return nil, ErrProxyUnavailable
	}
	return selected, nil
}

// ConfigureFixedRoute atomically updates the enterprise switch and its fixed
// proxy binding. When automatic allocation fails the entire change rolls back.
func (s *Service) ConfigureFixedRoute(tenantID int64, enabled bool, requestedProxyID int64, reassign bool) (*FixedRoute, error) {
	if tenantID <= 0 {
		return nil, errors.New("tenant_id required")
	}
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var org struct {
			ID      int64  `gorm:"column:id"`
			OrgType string `gorm:"column:org_type"`
		}
		if err := tx.Table("organizations").Select("id", "org_type").
			Where("id = ? AND deleted_at IS NULL", tenantID).
			Clauses(clause.Locking{Strength: "UPDATE"}).Take(&org).Error; err != nil {
			return err
		}
		if org.OrgType != "enterprise" {
			return errors.New("仅企业组织可配置固定出口 IP")
		}
		if !enabled {
			if err := tx.Where("platform_code = ? AND account_id = ?", TenantProxyPlatformCode, tenantID).
				Delete(&Assignment{}).Error; err != nil {
				return err
			}
			return tx.Table("organizations").Where("id = ?", tenantID).
				Updates(map[string]any{"proxy_dedicated": 0, "updated_at": time.Now()}).Error
		}
		if err := lockProxyPool(tx); err != nil {
			return err
		}
		_, unavailable, err := s.assignFixedForTenantTx(tx, tenantID, requestedProxyID, reassign, nil)
		if err != nil {
			return err
		}
		if unavailable {
			return ErrProxyUnavailable
		}
		return tx.Table("organizations").Where("id = ?", tenantID).
			Updates(map[string]any{"proxy_dedicated": 1, "updated_at": time.Now()}).Error
	})
	if err != nil {
		return nil, err
	}
	return s.GetFixedRoute(tenantID)
}

// ListFixedRouteCandidates returns only proxies that may accept a new fixed
// binding. Credentials, ports and complete proxy URLs never leave this service.
func (s *Service) ListFixedRouteCandidates(_ int64) ([]FixedRouteProxy, error) {
	return s.fixedRouteCandidates(nil)
}

func (s *Service) fixedRouteCandidates(allowedIDs []int64) ([]FixedRouteProxy, error) {
	now := time.Now()
	var rows []Proxy
	query := s.db
	if allowedIDs != nil {
		query = query.Where("id IN ?", allowedIDs)
	}
	if err := query.Where("status = ? AND enabled = 1", StatusHealthy).
		Where("expires_at IS NULL OR expires_at > ?", now).Find(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return []FixedRouteProxy{}, nil
	}
	ids := make([]int64, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	usage, err := s.currentUsageMap(s.db, ids, now)
	if err != nil {
		return nil, err
	}
	counts, err := s.fixedTenantCounts(s.db, ids)
	if err != nil {
		return nil, err
	}
	out := make([]FixedRouteProxy, 0, len(rows))
	for _, row := range rows {
		if snapshot, ok := usage[row.ID]; ok && snapshot.QuotaGB > 0 && snapshot.UsedGB/snapshot.QuotaGB >= quotaBlockRatio {
			continue
		}
		out = append(out, FixedRouteProxy{
			ID: row.ID, IP: row.IP, Location: row.Location, Status: row.Status,
			BindingTenantCount: counts[row.ID],
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].BindingTenantCount != out[j].BindingTenantCount {
			return out[i].BindingTenantCount < out[j].BindingTenantCount
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// GetFixedRoute is read-only: opening the settings drawer never allocates or
// changes an IP. Invalid historical bindings are surfaced as unavailable until
// startup reconciliation or the next new session repairs them.
func (s *Service) GetFixedRoute(tenantID int64) (*FixedRoute, error) {
	if tenantID <= 0 {
		return nil, errors.New("tenant_id required")
	}
	var org struct {
		ProxyDedicated int8 `gorm:"column:proxy_dedicated"`
	}
	if err := s.db.Table("organizations").Select("proxy_dedicated").
		Where("id = ? AND deleted_at IS NULL", tenantID).Take(&org).Error; err != nil {
		return nil, err
	}
	candidates, err := s.fixedRouteCandidates(nil)
	if err != nil {
		return nil, err
	}
	out := &FixedRoute{Enabled: org.ProxyDedicated == 1, State: "disabled", Candidates: candidates}
	if !out.Enabled {
		return out, nil
	}
	out.State = "unassigned"
	var assignment Assignment
	if err := s.db.Where("platform_code = ? AND account_id = ?", TenantProxyPlatformCode, tenantID).
		First(&assignment).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return out, nil
		}
		return nil, err
	}
	var p Proxy
	if err := s.db.First(&p, assignment.ProxyID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return out, nil
		}
		return nil, err
	}
	counts, err := s.fixedTenantCounts(s.db, []int64{p.ID})
	if err != nil {
		return nil, err
	}
	out.Proxy = &FixedRouteProxy{
		ID: p.ID, IP: p.IP, Location: p.Location, Status: p.Status,
		BindingTenantCount: counts[p.ID],
	}
	if proxyUsable(&p, time.Now()) {
		out.State = "assigned"
	} else {
		out.State = "unavailable"
	}
	return out, nil
}

// ReconcileFixedRoutes repairs historical tenant markers at startup. Healthy
// *tenant* routes are untouched, healthy *tenant-shared* routes are converted in
// place, and enabled enterprises without capacity remain explicitly unassigned.
func (s *Service) ReconcileFixedRoutes(ctx context.Context) (FixedRouteReconcileReport, error) {
	var report FixedRouteReconcileReport
	var enabledIDs []int64
	if err := s.db.WithContext(ctx).Table("organizations").
		Where("deleted_at IS NULL AND org_type = ? AND proxy_dedicated = 1", "enterprise").
		Pluck("id", &enabledIDs).Error; err != nil {
		return report, err
	}
	for _, tenantID := range enabledIDs {
		_, err := s.assignForTenant(tenantID, nil)
		if err != nil {
			if errors.Is(err, ErrProxyUnavailable) {
				report.Pending++
				report.Warnings = append(report.Warnings, fmt.Sprintf("tenant %d fixed route pending: %v", tenantID, err))
				continue
			}
			return report, fmt.Errorf("reconcile tenant %d: %w", tenantID, err)
		}
		report.Assigned++
	}

	disabledTenantIDs := s.db.WithContext(ctx).Table("organizations").
		Select("id").Where("deleted_at IS NULL AND org_type = ? AND proxy_dedicated = 0", "enterprise")
	res := s.db.WithContext(ctx).Where("platform_code = ?", TenantProxyPlatformCode).
		Where("account_id IN (?)", disabledTenantIDs).Delete(&Assignment{})
	if res.Error != nil {
		return report, res.Error
	}
	report.Released = res.RowsAffected
	return report, nil
}

// TenantSharedPlatformCode "租户级共享代理"占位 platform_code。
//
// 与 TenantProxyPlatformCode(企业长期固定同一出口)相对:同一条代理可被
// 最多 N 个租户共用(每个租户仍跨所有平台 + 登录/query 用这同一个 IP,保住 metric
// 「一企业一致出口 IP」不变量)。两个标记并存于 proxy_assignments,account_id 都存
// tenant_id;用不同 platform_code 区分,挑选/清理/sweep 各按模式走自己的规则。
const TenantSharedPlatformCode = "*tenant-shared*"

// AssignTenantShared 租户级【共享】代理:一条代理最多被 capN 个不同租户共用。
//
// 与 AssignForTenant(固定出口)的差异:
//   - 不排平台账号级(自媒体)绑定 —— metric(LLM 平台)与自媒体(自媒体平台)平台集
//     互不相交,同一 IP 各自不超过自己的 cap,可共栖一条代理,最大化利用率;
//   - 同一代理上 *tenant-shared* 的不同租户数 < capN 才可加入;候选按流量负载公平排序。
//
// capN<1 视为 1(退化为一代理一租户,但仍可被 sweep 回收复用)。返回 nil=暂无可用代理(降级)。
func (s *Service) AssignTenantShared(tenantID int64, capN int) (*Proxy, error) {
	if tenantID <= 0 {
		return nil, errors.New("tenant_id required")
	}
	if capN < 1 {
		capN = 1
	}
	var selected *Proxy
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := lockProxyPool(tx); err != nil {
			return err
		}
		// 模式切换清理:该租户若残留固定出口绑定,先删掉。
		if err := tx.Where("platform_code = ? AND account_id = ?", TenantProxyPlatformCode, tenantID).
			Delete(&Assignment{}).Error; err != nil {
			return err
		}

		// 已有共享绑定且代理仍可用 → sticky 复用同一 IP。
		var existing Assignment
		err := tx.Where("platform_code = ? AND account_id = ?", TenantSharedPlatformCode, tenantID).
			Clauses(clause.Locking{Strength: "UPDATE"}).First(&existing).Error
		if err == nil {
			var p Proxy
			if e := tx.First(&p, existing.ProxyID).Error; e == nil && proxyUsable(&p, time.Now()) {
				selected = &p
				return nil
			}
			if err := tx.Delete(&Assignment{}, existing.ID).Error; err != nil {
				return err
			}
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}

		// 固定出口代理可共享；普通租户只受共享租户数上限约束。
		var full []int64
		if err := tx.Model(&Assignment{}).
			Where("platform_code = ?", TenantSharedPlatformCode).
			Group("proxy_id").
			Having("COUNT(DISTINCT account_id) >= ?", capN).
			Pluck("proxy_id", &full).Error; err != nil {
			return err
		}
		p, err := s.selectProxyCandidate(tx, full, time.Now())
		if err != nil || p == nil {
			selected = p
			return err
		}
		if err := tx.Create(&Assignment{
			PlatformCode: TenantSharedPlatformCode, AccountID: tenantID,
			ProxyID: p.ID, AssignedAt: time.Now(),
		}).Error; err != nil {
			return err
		}
		selected = p
		return nil
	})
	return selected, err
}

// PickTenantRoute selects the route a metric login may use without changing
// proxy_assignments. This is deliberately a lease-like preview: the selected
// proxy is revalidated by SeedTenantBindingInTx after the browser login and
// cloud validation succeed. A failed or abandoned login therefore cannot
// rotate the tenant's sticky egress.
func (s *Service) PickTenantRoute(tenantID int64, capN int) (*Proxy, error) {
	if tenantID <= 0 {
		return nil, errors.New("tenant_id required")
	}
	if capN < 1 {
		capN = 1
	}
	var org struct {
		ProxyDedicated int8 `gorm:"column:proxy_dedicated"`
	}
	if err := s.db.Table("organizations").Select("proxy_dedicated").
		Where("id = ? AND deleted_at IS NULL", tenantID).Take(&org).Error; err != nil {
		return nil, err
	}

	var selected *Proxy
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := lockProxyPool(tx); err != nil {
			return err
		}
		now := time.Now()
		fixed, err := findAssignment(tx, TenantProxyPlatformCode, tenantID)
		if err != nil {
			return err
		}
		shared, err := findAssignment(tx, TenantSharedPlatformCode, tenantID)
		if err != nil {
			return err
		}
		preferred := shared
		fallback := fixed
		if org.ProxyDedicated == 1 {
			preferred, fallback = fixed, shared
		}
		for _, binding := range []*Assignment{preferred, fallback} {
			if binding == nil {
				continue
			}
			var p Proxy
			if err := tx.First(&p, binding.ProxyID).Error; err == nil && proxyUsable(&p, now) {
				selected = &p
				return nil
			}
		}

		excluded := make([]int64, 0, 2)
		if fixed != nil {
			excluded = append(excluded, fixed.ProxyID)
		}
		if shared != nil {
			excluded = append(excluded, shared.ProxyID)
		}
		if org.ProxyDedicated == 1 {
			candidate, err := s.selectFixedProxyCandidate(tx, excluded, now)
			selected = candidate
			return err
		}

		var full []int64
		if err := tx.Model(&Assignment{}).
			Where("platform_code = ? AND account_id <> ?", TenantSharedPlatformCode, tenantID).
			Group("proxy_id").Having("COUNT(DISTINCT account_id) >= ?", capN).
			Pluck("proxy_id", &full).Error; err != nil {
			return err
		}
		excluded = append(excluded, full...)
		candidate, err := s.selectProxyCandidate(tx, excluded, now)
		selected = candidate
		return err
	})
	return selected, err
}

// SeedTenantBindingInTx publishes a previously selected metric route in the
// same transaction as the credential CAS. It rechecks proxy health, quota and
// shared-tenant capacity; if any check fails the caller's credential update is
// rolled back as well. proxyID=0 records a direct route by removing stale
// tenant proxy markers only after the new direct credential is valid.
func (s *Service) SeedTenantBindingInTx(tx *gorm.DB, tenantID, proxyID int64, capN int) error {
	if tx == nil || tenantID <= 0 {
		return errors.New("transaction and tenant_id required")
	}
	if capN < 1 {
		capN = 1
	}
	if err := lockProxyPool(tx); err != nil {
		return err
	}
	var org struct {
		ProxyDedicated int8 `gorm:"column:proxy_dedicated"`
	}
	if err := tx.Table("organizations").Select("proxy_dedicated").
		Where("id = ? AND deleted_at IS NULL", tenantID).Take(&org).Error; err != nil {
		return err
	}
	if proxyID <= 0 {
		if org.ProxyDedicated == 1 {
			return ErrProxyUnavailable
		}
		return tx.Where("platform_code IN ? AND account_id = ?",
			[]string{TenantProxyPlatformCode, TenantSharedPlatformCode}, tenantID).
			Delete(&Assignment{}).Error
	}
	p, err := s.fixedProxyByID(tx, proxyID, time.Now())
	if err != nil {
		return err
	}
	if org.ProxyDedicated == 1 {
		fixed, err := findAssignment(tx, TenantProxyPlatformCode, tenantID)
		if err != nil {
			return err
		}
		return bindFixedAssignment(tx, tenantID, fixed, p)
	}

	var otherTenants int64
	if err := tx.Model(&Assignment{}).
		Where("platform_code = ? AND proxy_id = ? AND account_id <> ?", TenantSharedPlatformCode, proxyID, tenantID).
		Distinct("account_id").Count(&otherTenants).Error; err != nil {
		return err
	}
	if otherTenants >= int64(capN) {
		return ErrProxyUnavailable
	}
	shared, err := findAssignment(tx, TenantSharedPlatformCode, tenantID)
	if err != nil {
		return err
	}
	now := time.Now()
	if shared == nil {
		if err := tx.Create(&Assignment{
			PlatformCode: TenantSharedPlatformCode,
			AccountID:    tenantID, ProxyID: p.ID, AssignedAt: now,
			Note: "metric tenant shared outbound IP",
		}).Error; err != nil {
			return err
		}
	} else if shared.ProxyID != p.ID {
		if err := tx.Model(&Assignment{}).Where("id = ?", shared.ID).
			Updates(map[string]any{"proxy_id": p.ID, "assigned_at": now, "note": "metric tenant shared outbound IP"}).Error; err != nil {
			return err
		}
	}
	return tx.Where("platform_code = ? AND account_id = ?", TenantProxyPlatformCode, tenantID).
		Delete(&Assignment{}).Error
}

// ClearTenantBindingInTx publishes a direct desktop route even when historical
// tenant proxy metadata exists. Desktop credential sync is authoritative for
// the route that produced the new credential.
func (s *Service) ClearTenantBindingInTx(tx *gorm.DB, tenantID int64) error {
	if tx == nil || tenantID <= 0 {
		return errors.New("transaction and tenant_id required")
	}
	if err := lockProxyPool(tx); err != nil {
		return err
	}
	return tx.Where("platform_code IN ? AND account_id = ?",
		[]string{TenantProxyPlatformCode, TenantSharedPlatformCode}, tenantID).
		Delete(&Assignment{}).Error
}

// AssertTenantBindingInTx verifies that an existing credential session still
// owns the same tenant route. Unlike SeedTenantBindingInTx it never creates,
// deletes or rotates a binding; callers use it before committing a cloud
// relogin/manual-browser credential that had no explicit migration consent.
func (s *Service) AssertTenantBindingInTx(tx *gorm.DB, tenantID, proxyID int64) error {
	if tx == nil || tenantID <= 0 {
		return errors.New("transaction and tenant_id required")
	}
	if err := lockProxyPool(tx); err != nil {
		return err
	}
	var org struct {
		ProxyDedicated int8 `gorm:"column:proxy_dedicated"`
	}
	if err := tx.Table("organizations").Select("proxy_dedicated").
		Where("id = ? AND deleted_at IS NULL", tenantID).Take(&org).Error; err != nil {
		return err
	}
	code := TenantSharedPlatformCode
	if org.ProxyDedicated == 1 {
		code = TenantProxyPlatformCode
	}
	binding, err := findAssignment(tx, code, tenantID)
	if err != nil {
		return err
	}
	if proxyID <= 0 {
		if org.ProxyDedicated == 0 && binding == nil {
			return nil
		}
		return ErrProxyBindingChanged
	}
	if binding == nil || binding.ProxyID != proxyID {
		return ErrProxyBindingChanged
	}
	var p Proxy
	if err := tx.First(&p, proxyID).Error; err != nil || !proxyUsable(&p, time.Now()) {
		return ErrProxyBindingChanged
	}
	return nil
}

// ReleaseForTenant 解除租户级绑定(固定 + 共享两种标记都清)。租户企业被注销时调用。
func (s *Service) ReleaseForTenant(tenantID int64) error {
	return s.db.
		Where("platform_code IN ? AND account_id = ?",
			[]string{TenantProxyPlatformCode, TenantSharedPlatformCode, SelfmediaTenantProxyPlatformCode}, tenantID).
		Delete(&Assignment{}).Error
}

// ReleaseTenantAssignments 释放某企业占用的全部代理绑定。
//
// 包含两类:
//  1. 租户级绑定 (platform_code = TenantProxyPlatformCode, account_id = tenantID)
//  2. 该企业名下平台账号的所有绑定 (account_id IN 该企业的 platform_accounts.id)
//
// 用于:企业被超管删除 / 暂停 / 服务到期时主动释放,避免 IP 长期挂在已失效企业上。
func (s *Service) ReleaseTenantAssignments(tenantID int64) (int64, error) {
	if tenantID <= 0 {
		return 0, errors.New("tenant_id required")
	}
	tenantMarkers := []string{TenantProxyPlatformCode, TenantSharedPlatformCode, SelfmediaTenantProxyPlatformCode}
	// 1. 租户级(固定 + 共享两种标记)
	res1 := s.db.Where("platform_code IN ? AND account_id = ?", tenantMarkers, tenantID).
		Delete(&Assignment{})
	if res1.Error != nil {
		return 0, res1.Error
	}
	// 2. 平台账号级:account_id IN 该企业的 platform_accounts.id
	// 用子查询;platform_accounts 软删的也算(已删账号占的绑定一样要释放)。
	res2 := s.db.
		Where("platform_code NOT IN ?", tenantMarkers).
		Where("account_id IN (?)",
			s.db.Table("platform_accounts").Select("id").Where("tenant_id = ?", tenantID)).
		Delete(&Assignment{})
	if res2.Error != nil {
		return res1.RowsAffected, res2.Error
	}
	return res1.RowsAffected + res2.RowsAffected, nil
}

// SweepStaleAssignments 定期清理"代理↔企业"两侧已失效的绑定。
//
// 删除条件(任一满足即删):
//   - 代理侧:已软删 / enabled=0 / status='expired' / expires_at < now
//   - 企业侧(仅租户级绑定):organizations 已软删 / status=0(suspended) / service_expires_at < now
//   - 平台账号侧(仅平台级绑定):platform_accounts 已软删
//
// 用 4 条独立 DELETE,而非 OR 大子查询,便于排查与统计;每条返回受影响行数累加。
// 由 scheduler 每 30 分钟触发一次。
func (s *Service) SweepStaleAssignments(ctx context.Context) (int64, error) {
	var total int64
	now := time.Now()

	// 1. 代理已不可用(含软删):proxy_pool 里要么找不到,要么不可用
	// 用左连接子查询;ID 不在"可用代理"集合 → 删
	availableProxyIDs := s.db.WithContext(ctx).Table("proxy_pool").
		Select("id").
		Where("deleted_at IS NULL").
		Where("enabled = 1").
		Where("status <> ?", StatusExpired).
		Where("expires_at IS NULL OR expires_at > ?", now)
	res := s.db.WithContext(ctx).
		Where("proxy_id NOT IN (?)", availableProxyIDs).
		Delete(&Assignment{})
	if res.Error != nil {
		return total, fmt.Errorf("sweep stale proxy assignments: %w", res.Error)
	}
	total += res.RowsAffected

	// 2. 租户级绑定(固定 + 共享两种标记):企业已软删 / 暂停 / 过期 → 删
	activeTenantIDs := s.db.WithContext(ctx).Table("organizations").
		Select("id").
		Where("deleted_at IS NULL").
		Where("status = 1").
		Where("service_expires_at IS NULL OR service_expires_at > ?", now)
	res = s.db.WithContext(ctx).
		Where("platform_code IN ?", []string{TenantProxyPlatformCode, TenantSharedPlatformCode, SelfmediaTenantProxyPlatformCode}).
		Where("account_id NOT IN (?)", activeTenantIDs).
		Delete(&Assignment{})
	if res.Error != nil {
		return total, fmt.Errorf("sweep stale tenant assignments: %w", res.Error)
	}
	total += res.RowsAffected

	// 3. 平台账号级绑定:对应 platform_accounts 已软删 / 其租户已失效 → 删
	//
	// 关键:公共池账号 (tenant_id=0, is_public_pool=1) 没有对应的 organizations 记录,
	// 必须用 LEFT JOIN 才不会被误杀;再用 (tenant_id = 0 OR organizations 仍 active) 的
	// 联合判断保住公共池账号的 assignment。
	activeAccountIDs := s.db.WithContext(ctx).Table("platform_accounts").
		Select("platform_accounts.id").
		Joins("LEFT JOIN organizations ON organizations.id = platform_accounts.tenant_id").
		Where("platform_accounts.deleted_at IS NULL").
		Where(`platform_accounts.tenant_id = 0
			OR (organizations.deleted_at IS NULL
				AND organizations.status = 1
				AND (organizations.service_expires_at IS NULL OR organizations.service_expires_at > ?))`, now)
	res = s.db.WithContext(ctx).
		Where("platform_code NOT IN ?", []string{TenantProxyPlatformCode, TenantSharedPlatformCode, SelfmediaTenantProxyPlatformCode}).
		Where("account_id NOT IN (?)", activeAccountIDs).
		Delete(&Assignment{})
	if res.Error != nil {
		return total, fmt.Errorf("sweep stale account assignments: %w", res.Error)
	}
	total += res.RowsAffected

	return total, nil
}

// ── 只读展示查询(portal 给企业用户看"我分配到的出口 IP")──
//
// 与 Assign* 系列的本质区别:Assign* 是「查询即分配」(sticky,没绑定就新建),
// 展示场景绝不能用 —— 企业一打开账号列表页就把共享池占爆。Peek 只读现有绑定,
// 不新建、不删除、不校验可用性(不健康也原样返回,前端要显示状态)。

// Display 给企业端展示的脱敏代理信息:只含 IP/地区/健康度,绝不含 user/password
// (与 metric.ProxyDisplay 同语义;完整代理 URL 只在后端 launch chromium 时使用)。
type Display struct {
	ID       int64  `json:"id"`
	IP       string `json:"ip"`
	Location string `json:"location,omitempty"`
	Status   string `json:"status"`
}

// NetworkRoute 是登录/远程浏览会话返回给前端的脱敏网络路径。
// Proxy 只包含可公开的 IP/地区/健康状态，绝不包含端口或鉴权凭证。
type NetworkRoute struct {
	Mode  string   `json:"mode"`
	Proxy *Display `json:"proxy"`
}

// DisplayByID 只读返回指定代理的脱敏信息，不触发重新分配或健康切换。
func (s *Service) DisplayByID(id int64) *Display {
	if s == nil || id <= 0 {
		return nil
	}
	var p Proxy
	if err := s.db.Select("id", "ip", "location", "status").First(&p, id).Error; err != nil {
		return nil
	}
	return &Display{ID: p.ID, IP: p.IP, Location: p.Location, Status: p.Status}
}

// PeekKey 只读查询绑定的键,与 proxy_assignments 的绑定键同构
// (平台级=真实平台码+platform_accounts.id;租户级=*tenant*/*tenant-shared*+tenant_id)。
type PeekKey struct {
	PlatformCode string
	AccountID    int64
}

// PeekBindings 批量只读查询现有绑定。未绑定的键不出现在返回 map 里。
func (s *Service) PeekBindings(keys []PeekKey) (map[PeekKey]*Display, error) {
	if len(keys) == 0 {
		return map[PeekKey]*Display{}, nil
	}
	codes := make([]string, 0, len(keys))
	ids := make([]int64, 0, len(keys))
	want := make(map[PeekKey]bool, len(keys))
	for _, k := range keys {
		codes = append(codes, k.PlatformCode)
		ids = append(ids, k.AccountID)
		want[k] = true
	}
	// 两个 IN 是键集的超集(笛卡尔积可能带回多余行),内存里按精确 (code,id) 对过滤。
	var asgs []Assignment
	if err := s.db.Where("platform_code IN ? AND account_id IN ?", codes, ids).
		Find(&asgs).Error; err != nil {
		return nil, err
	}
	proxyIDs := make([]int64, 0, len(asgs))
	byKey := make(map[PeekKey]int64, len(asgs))
	for _, a := range asgs {
		k := PeekKey{PlatformCode: a.PlatformCode, AccountID: a.AccountID}
		if want[k] {
			byKey[k] = a.ProxyID
			proxyIDs = append(proxyIDs, a.ProxyID)
		}
	}
	if len(proxyIDs) == 0 {
		return map[PeekKey]*Display{}, nil
	}
	var ps []Proxy
	if err := s.db.Where("id IN ?", proxyIDs).Find(&ps).Error; err != nil {
		return nil, err
	}
	byID := make(map[int64]*Display, len(ps))
	for i := range ps {
		p := &ps[i]
		byID[p.ID] = &Display{ID: p.ID, IP: p.IP, Location: p.Location, Status: p.Status}
	}
	out := make(map[PeekKey]*Display, len(byKey))
	for k, pid := range byKey {
		if d := byID[pid]; d != nil {
			out[k] = d
		}
	}
	return out, nil
}

// ResolveURL 把仍可用的代理 id 解析成完整 URL("http://user:pass@ip:port"),供 browser launcher 用。
//
// 暴露这个方法是为了让 metric scheduler 不直接持有 cipher / 不复制 buildProxyURL,
// 同时让"代理密码解密"集中在 proxy 包里。这里再做一次运行时健康门禁,
// 防止任务/登录会话里持久化的旧 proxy_id 绕过 Assign* 后继续使用故障 IP。
func (s *Service) ResolveURL(id int64) (string, error) {
	var p Proxy
	if err := s.db.First(&p, id).Error; err != nil {
		return "", err
	}
	if !proxyUsable(&p, time.Now()) {
		return "", fmt.Errorf("proxy %d unavailable: status=%s enabled=%d", p.ID, p.Status, p.Enabled)
	}
	pwd := ""
	if p.PasswordCipher != "" {
		if v, err := s.cipher.Decrypt(p.PasswordCipher); err == nil {
			pwd = string(v)
		}
	}
	return buildProxyURL(p.Protocol, p.IP, p.Port, p.Username, pwd), nil
}

// AccountRoute returns an explicitly pinned account proxy. A missing binding
// is different from an unhealthy one: callers may fall back only when no
// binding exists, never when a pinned egress has failed.
func (s *Service) AccountRoute(platformCode string, accountID int64) (int64, bool, error) {
	if s == nil || s.db == nil || platformCode == "" || accountID <= 0 {
		return 0, false, errors.New("invalid account proxy route")
	}
	var row Assignment
	err := s.db.Where("platform_code = ? AND account_id = ?", platformCode, accountID).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	return row.ProxyID, true, nil
}

func buildProxyURL(protocol, ip string, port uint, user, pass string) string {
	if protocol == "" {
		protocol = "http"
	}
	if user != "" {
		return fmt.Sprintf("%s://%s:%s@%s:%d", protocol, url.QueryEscape(user), url.QueryEscape(pass), ip, port)
	}
	return fmt.Sprintf("%s://%s:%d", protocol, ip, port)
}
