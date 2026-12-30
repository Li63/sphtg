package proxy

import (
	"errors"
	"fmt"
	"slices"
	"sort"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	MigrationModeDrain     = "drain"
	MigrationModeRebalance = "rebalance"
)

var ErrInvalidMigrationMode = errors.New("mode must be drain or rebalance")

// BindingProxy is the deliberately sanitized proxy representation returned by
// the binding and migration endpoints. Credential-bearing Proxy fields must
// never be embedded in either response.
type BindingProxy struct {
	ID       int64  `json:"id"`
	IP       string `json:"ip"`
	Location string `json:"location"`
	Status   string `json:"status"`
	Enabled  int8   `json:"enabled"`
}

type BindingItem struct {
	AssignmentID   int64     `json:"assignment_id"`
	BindingType    string    `json:"binding_type"`
	TenantID       int64     `json:"tenant_id"`
	TenantName     string    `json:"tenant_name"`
	PlatformCode   string    `json:"platform_code"`
	AccountID      int64     `json:"account_id"`
	AccountName    string    `json:"account_name"`
	AccountStatus  string    `json:"account_status"`
	IsPublicPool   bool      `json:"is_public_pool"`
	PublishRunning bool      `json:"publish_running"`
	AssignedAt     time.Time `json:"assigned_at"`
	Note           string    `json:"note"`
}

type BindingList struct {
	Proxy             BindingProxy  `json:"proxy"`
	Total             int           `json:"total"`
	TenantFixedCount  int           `json:"tenant_fixed_count"`
	TenantSharedCount int           `json:"tenant_shared_count"`
	AccountCount      int           `json:"account_count"`
	Items             []BindingItem `json:"items"`
}

type MigrationRequest struct {
	Mode           string  `json:"mode"`
	Limit          int     `json:"limit"`
	TargetProxyIDs []int64 `json:"target_proxy_ids"`
	DisableSource  bool    `json:"disable_source"`
}

func (r MigrationRequest) Valid() bool {
	return r.Mode == MigrationModeDrain || r.Mode == MigrationModeRebalance
}

type MigrationSource struct {
	BindingProxy
	BeforeCount int `json:"before_count"`
	AfterCount  int `json:"after_count"`
}

type MigrationTarget struct {
	ID          int64  `json:"id"`
	IP          string `json:"ip"`
	Location    string `json:"location"`
	Status      string `json:"status"`
	BeforeCount int    `json:"before_count"`
	AddedCount  int    `json:"added_count"`
	AfterCount  int    `json:"after_count"`
}

type MigrationItem struct {
	AssignmentID         int64  `json:"assignment_id"`
	GroupKind            string `json:"group_kind"`
	TenantID             int64  `json:"tenant_id"`
	PlatformCode         string `json:"platform_code"`
	AccountID            int64  `json:"account_id"`
	AccountName          string `json:"account_name"`
	TargetProxyID        int64  `json:"target_proxy_id"`
	TargetProxyIP        string `json:"target_proxy_ip"`
	SamePlatformConflict bool   `json:"same_platform_conflict"`
}

type MigrationSkippedItem struct {
	AssignmentID int64  `json:"assignment_id"`
	GroupKind    string `json:"group_kind"`
	TenantID     int64  `json:"tenant_id"`
	PlatformCode string `json:"platform_code"`
	AccountID    int64  `json:"account_id"`
	AccountName  string `json:"account_name"`
	Reason       string `json:"reason"`
}

type MigrationResult struct {
	Source         MigrationSource        `json:"source"`
	Mode           string                 `json:"mode"`
	DryRun         bool                   `json:"dry_run"`
	TotalBindings  int                    `json:"total_bindings"`
	PlannedCount   int                    `json:"planned_count"`
	MigratedCount  int                    `json:"migrated_count"`
	SkippedCount   int                    `json:"skipped_count"`
	RemainingCount int                    `json:"remaining_count"`
	SourceDisabled bool                   `json:"source_disabled"`
	Targets        []MigrationTarget      `json:"targets"`
	Items          []MigrationItem        `json:"items"`
	Skipped        []MigrationSkippedItem `json:"skipped"`
}

type accountBindingInfo struct {
	ID           int64
	TenantID     int64
	PlatformCode string
	AccountName  string
	Status       string
	IsPublicPool int8
	DeletedAt    *time.Time
}

type runningBinding struct {
	TenantID     int64
	AccountID    int64
	PlatformCode string
}

type migrationPlanInput struct {
	AllowedByTenant   map[int64][]int64
	Now               time.Time
	Source            Proxy
	SourceAssignments []Assignment
	Accounts          map[int64]accountBindingInfo
	TenantNames       map[int64]string
	Running           []runningBinding
	Candidates        []Proxy
	Usage             map[int64]UsageSnapshot
	TargetAssignments []Assignment
}

type migrationGroup struct {
	AllowedIDs  []int64
	Kind        string
	TenantID    int64
	Items       []Assignment
	AccountInfo map[int64]accountBindingInfo
	MinID       int64
}

type targetPlanState struct {
	Proxy          Proxy
	KnownUsage     bool
	UsageRatio     float64
	ProjectedCount int
	BeforeCount    int
	PlatformCount  map[string]int
}

func sanitizedProxy(p Proxy) BindingProxy {
	return BindingProxy{ID: p.ID, IP: p.IP, Location: p.Location, Status: p.Status, Enabled: p.Enabled}
}

func tenantDisplayName(names map[int64]string, tenantID int64) string {
	if name := names[tenantID]; name != "" {
		return name
	}
	return fmt.Sprintf("企业#%d", tenantID)
}

func isTenantPlatform(code string) bool {
	return code == TenantProxyPlatformCode || code == TenantSharedPlatformCode || code == SelfmediaTenantProxyPlatformCode
}

// ListBindings returns a credential-free expansion of every assignment on one
// proxy. Table projections below intentionally name only display-safe columns.
func (s *Service) ListBindings(proxyID int64) (*BindingList, error) {
	var source Proxy
	if err := s.db.First(&source, proxyID).Error; err != nil {
		return nil, err
	}

	var assignments []Assignment
	if err := s.db.Where("proxy_id = ?", proxyID).Order("id ASC").Find(&assignments).Error; err != nil {
		return nil, err
	}
	accounts, err := loadBindingAccounts(s.db, assignments)
	if err != nil {
		return nil, err
	}
	tenantIDs := tenantIDsForAssignments(assignments, accounts)
	tenantNames, err := loadTenantNames(s.db, tenantIDs)
	if err != nil {
		return nil, err
	}
	running, err := loadRunningBindings(s.db)
	if err != nil {
		return nil, err
	}

	tenantRunning, accountRunning := runningSets(running)

	out := &BindingList{
		Proxy: sanitizedProxy(source),
		Total: len(assignments),
		Items: make([]BindingItem, 0, len(assignments)),
	}
	for _, assignment := range assignments {
		item := BindingItem{
			AssignmentID: assignment.ID,
			PlatformCode: assignment.PlatformCode,
			AccountID:    assignment.AccountID,
			AssignedAt:   assignment.AssignedAt,
			Note:         assignment.Note,
		}
		switch assignment.PlatformCode {
		case TenantProxyPlatformCode, SelfmediaTenantProxyPlatformCode:
			item.BindingType = "tenant_fixed"
			item.TenantID = assignment.AccountID
			item.TenantName = tenantDisplayName(tenantNames, item.TenantID)
			item.PublishRunning = tenantRunning[item.TenantID]
			out.TenantFixedCount++
		case TenantSharedPlatformCode:
			item.BindingType = "tenant_shared"
			item.TenantID = assignment.AccountID
			item.TenantName = tenantDisplayName(tenantNames, item.TenantID)
			item.PublishRunning = tenantRunning[item.TenantID]
			out.TenantSharedCount++
		default:
			item.BindingType = "account"
			info := accounts[assignment.AccountID]
			item.TenantID = info.TenantID
			item.AccountName = info.AccountName
			item.AccountStatus = info.Status
			item.IsPublicPool = info.TenantID == 0 || info.IsPublicPool == 1
			if item.IsPublicPool {
				item.TenantName = "公共池"
			} else {
				item.TenantName = tenantDisplayName(tenantNames, item.TenantID)
			}
			item.PublishRunning = accountRunning[item.AccountID] ||
				(item.TenantID > 0 && tenantRunning[item.TenantID])
			out.AccountCount++
		}
		out.Items = append(out.Items, item)
	}
	return out, nil
}

func loadBindingAccounts(db *gorm.DB, assignments []Assignment) (map[int64]accountBindingInfo, error) {
	ids := make([]int64, 0, len(assignments))
	seen := make(map[int64]struct{})
	for _, assignment := range assignments {
		if isTenantPlatform(assignment.PlatformCode) {
			continue
		}
		if _, ok := seen[assignment.AccountID]; ok {
			continue
		}
		seen[assignment.AccountID] = struct{}{}
		ids = append(ids, assignment.AccountID)
	}
	out := make(map[int64]accountBindingInfo, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	var rows []accountBindingInfo
	if err := db.Table("platform_accounts").
		Select("id, tenant_id, platform_code, account_name, status, is_public_pool, deleted_at").
		Where("id IN ?", ids).
		Order("CASE WHEN deleted_at IS NULL THEN 0 ELSE 1 END, id ASC").
		Scan(&rows).Error; err != nil {
		return nil, err
	}
	for _, row := range rows {
		if _, exists := out[row.ID]; !exists {
			out[row.ID] = row
		}
	}
	return out, nil
}

func tenantIDsForAssignments(assignments []Assignment, accounts map[int64]accountBindingInfo) []int64 {
	seen := make(map[int64]struct{})
	for _, assignment := range assignments {
		tenantID := int64(0)
		if isTenantPlatform(assignment.PlatformCode) {
			tenantID = assignment.AccountID
		} else {
			tenantID = accounts[assignment.AccountID].TenantID
		}
		if tenantID > 0 {
			seen[tenantID] = struct{}{}
		}
	}
	ids := make([]int64, 0, len(seen))
	for id := range seen {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

func loadTenantNames(db *gorm.DB, tenantIDs []int64) (map[int64]string, error) {
	out := make(map[int64]string, len(tenantIDs))
	if len(tenantIDs) == 0 {
		return out, nil
	}
	var rows []struct {
		ID   int64
		Name string
	}
	if err := db.Table("organizations").Select("id, name").Where("id IN ?", tenantIDs).Scan(&rows).Error; err != nil {
		return nil, err
	}
	for _, row := range rows {
		out[row.ID] = row.Name
	}
	return out, nil
}

func loadRunningBindings(db *gorm.DB) ([]runningBinding, error) {
	rows := make([]runningBinding, 0)
	err := db.Table("publish_records").Select("tenant_id, account_id, platform_code").
		Where("status = ? AND platform_code <> ?", "running", "meiti").Scan(&rows).Error
	return rows, err
}

func runningSets(rows []runningBinding) (map[int64]bool, map[int64]bool) {
	tenantRunning := make(map[int64]bool)
	accountRunning := make(map[int64]bool)
	for _, row := range rows {
		if row.PlatformCode == "meiti" {
			continue
		}
		if row.TenantID > 0 {
			tenantRunning[row.TenantID] = true
		}
		if row.AccountID > 0 {
			accountRunning[row.AccountID] = true
		}
	}
	return tenantRunning, accountRunning
}

func (s *Service) PreviewMigrate(sourceID int64, req MigrationRequest) (*MigrationResult, error) {
	if !req.Valid() {
		return nil, ErrInvalidMigrationMode
	}
	input, err := s.loadMigrationPlanInput(s.db, sourceID, time.Now())
	if err != nil {
		return nil, err
	}
	result := planProxyMigration(input, req)
	result.DryRun = true
	return &result, nil
}

func (s *Service) ExecuteMigrate(sourceID int64, req MigrationRequest) (*MigrationResult, error) {
	if !req.Valid() {
		return nil, ErrInvalidMigrationMode
	}
	var result MigrationResult
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := lockProxyPool(tx); err != nil {
			return err
		}
		input, err := s.loadMigrationPlanInput(tx, sourceID, time.Now())
		if err != nil {
			return err
		}
		result = planProxyMigration(input, req)
		result.DryRun = false
		assignedAt := time.Now()
		idsByTarget := make(map[int64][]int64)
		for _, item := range result.Items {
			idsByTarget[item.TargetProxyID] = append(idsByTarget[item.TargetProxyID], item.AssignmentID)
		}
		targetIDs := make([]int64, 0, len(idsByTarget))
		for targetID := range idsByTarget {
			targetIDs = append(targetIDs, targetID)
		}
		sort.Slice(targetIDs, func(i, j int) bool { return targetIDs[i] < targetIDs[j] })
		for _, targetID := range targetIDs {
			ids := idsByTarget[targetID]
			update := tx.Model(&Assignment{}).
				Where("id IN ? AND proxy_id = ?", ids, sourceID).
				Updates(map[string]any{"proxy_id": targetID, "assigned_at": assignedAt})
			if update.Error != nil {
				return update.Error
			}
			if update.RowsAffected != int64(len(ids)) {
				return fmt.Errorf("proxy assignments changed concurrently")
			}
		}
		result.MigratedCount = result.PlannedCount
		if req.DisableSource {
			var remainingRows []struct {
				ID int64 `gorm:"column:id"`
			}
			if err := tx.Model(&Assignment{}).Select("id").
				Where("proxy_id = ?", sourceID).
				Clauses(clause.Locking{Strength: "UPDATE"}).
				Find(&remainingRows).Error; err != nil {
				return err
			}
			result.RemainingCount = len(remainingRows)
			result.Source.AfterCount = len(remainingRows)
			if len(remainingRows) == 0 {
				update := tx.Model(&Proxy{}).Where("id = ?", sourceID).
					Updates(map[string]any{"enabled": int8(0), "updated_at": time.Now()})
				if update.Error != nil {
					return update.Error
				}
				if update.RowsAffected != 1 {
					return fmt.Errorf("source proxy changed concurrently")
				}
				result.SourceDisabled = true
				result.Source.Enabled = 0
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &result, nil
}

func (s *Service) migrationPoolScopes(db *gorm.DB, tenantIDs []int64) (map[int64][]int64, error) {
	if len(tenantIDs) == 0 || s.nodeMode {
		return nil, nil
	}
	var rows []struct{ TenantID, ParentAgentID, ProxyID int64 }
	pool := usableAgentProxies(db).Select("agent_id, proxy_id")
	err := tenantPoolQuery(db).Select("enterprise.id AS tenant_id, enterprise.parent_agent_id, pool.proxy_id").
		Joins("LEFT JOIN (?) AS pool ON agent.proxy_pool_enabled = 1 AND pool.agent_id = agent.id", pool).
		Where("enterprise.id IN ?", tenantIDs).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	scopes := make(map[int64][]int64, len(tenantIDs))
	for _, id := range tenantIDs {
		scopes[id] = []int64{}
	}
	for _, row := range rows {
		if row.ParentAgentID == 0 {
			delete(scopes, row.TenantID)
		} else if row.ProxyID > 0 {
			scopes[row.TenantID] = append(scopes[row.TenantID], row.ProxyID)
		}
	}
	return scopes, nil
}

func (s *Service) loadMigrationPlanInput(db *gorm.DB, sourceID int64, now time.Time) (migrationPlanInput, error) {
	input := migrationPlanInput{Now: now}
	if err := db.First(&input.Source, sourceID).Error; err != nil {
		return input, err
	}
	if err := db.Where("proxy_id = ?", sourceID).Order("id ASC").Find(&input.SourceAssignments).Error; err != nil {
		return input, err
	}
	accounts, err := loadBindingAccounts(db, input.SourceAssignments)
	if err != nil {
		return input, err
	}
	input.Accounts = accounts
	tenantIDs := tenantIDsForAssignments(input.SourceAssignments, accounts)
	input.TenantNames, err = loadTenantNames(db, tenantIDs)
	if err != nil {
		return input, err
	}
	input.AllowedByTenant, err = s.migrationPoolScopes(db, tenantIDs)
	if err != nil {
		return input, err
	}
	input.Running, err = loadRunningBindings(db)
	if err != nil {
		return input, err
	}
	if err := db.Where("id <> ?", sourceID).Order("id ASC").Find(&input.Candidates).Error; err != nil {
		return input, err
	}
	candidateIDs := make([]int64, 0, len(input.Candidates))
	for _, candidate := range input.Candidates {
		candidateIDs = append(candidateIDs, candidate.ID)
	}
	input.Usage, err = s.currentUsageMap(db, candidateIDs, now)
	if err != nil {
		return input, err
	}
	if len(candidateIDs) > 0 {
		if err := db.Where("proxy_id IN ?", candidateIDs).Order("id ASC").Find(&input.TargetAssignments).Error; err != nil {
			return input, err
		}
	}
	return input, nil
}

// planProxyMigration is deliberately database-free. It owns grouping, safety
// filtering, quota/limit handling, and deterministic target ranking so all of
// those invariants can be exhaustively unit tested without a MySQL fixture.
func planProxyMigration(input migrationPlanInput, req MigrationRequest) MigrationResult {
	result := MigrationResult{
		Source: MigrationSource{
			BindingProxy: sanitizedProxy(input.Source),
			BeforeCount:  len(input.SourceAssignments),
			AfterCount:   len(input.SourceAssignments),
		},
		Mode:           req.Mode,
		TotalBindings:  len(input.SourceAssignments),
		RemainingCount: len(input.SourceAssignments),
		Targets:        make([]MigrationTarget, 0),
		Items:          make([]MigrationItem, 0),
		Skipped:        make([]MigrationSkippedItem, 0),
	}
	groups := buildMigrationGroups(input.SourceAssignments, input.Accounts)
	tenantRunning, accountRunning := runningSets(input.Running)
	movable := make([]migrationGroup, 0, len(groups))
	for _, group := range groups {
		if len(group.Items) != 1 || (group.Items[0].PlatformCode != TenantSharedPlatformCode && group.Items[0].PlatformCode != TenantProxyPlatformCode) {
			group.AllowedIDs = input.AllowedByTenant[group.TenantID]
		}
		if groupPublishRunning(group, tenantRunning, accountRunning) {
			appendSkippedGroup(&result, group, input, "publish_running")
			continue
		}
		movable = append(movable, group)
	}

	targets := eligibleMigrationTargets(input, req.TargetProxyIDs)
	if len(targets) == 0 {
		for _, group := range movable {
			appendSkippedGroup(&result, group, input, "no_eligible_target")
		}
		finishMigrationResult(&result, targets)
		return result
	}

	sourcePlatformCount := make(map[string]int)
	for _, assignment := range input.SourceAssignments {
		if !isTenantPlatform(assignment.PlatformCode) {
			sourcePlatformCount[assignment.PlatformCode]++
		}
	}
	balanceNeed := 0
	if req.Mode == MigrationModeRebalance && req.Limit <= 0 {
		totalAll := len(input.SourceAssignments)
		for _, target := range targets {
			totalAll += target.BeforeCount
		}
		targetAvg := (totalAll + len(targets)) / (1 + len(targets))
		if len(input.SourceAssignments) > targetAvg {
			balanceNeed = len(input.SourceAssignments) - targetAvg
		}
	}

	for len(movable) > 0 {
		next := nextMigrationGroupIndex(movable, sourcePlatformCount, req.Mode)
		group := movable[next]
		movable = append(movable[:next], movable[next+1:]...)
		groupSize := len(group.Items)
		allow := req.Mode == MigrationModeDrain
		if req.Mode == MigrationModeRebalance {
			if req.Limit > 0 {
				allow = result.PlannedCount+groupSize <= req.Limit
			} else {
				allow = result.PlannedCount+groupSize <= balanceNeed
			}
		}
		if !allow {
			continue
		}
		target := bestTargetForGroup(targets, group, false)
		if target == nil {
			appendSkippedGroup(&result, group, input, "no_eligible_target")
			continue
		}
		appendPlannedGroup(&result, group, input, target)
		target.ProjectedCount += groupSize
		for _, assignment := range group.Items {
			if !isTenantPlatform(assignment.PlatformCode) {
				target.PlatformCount[assignment.PlatformCode]++
				if sourcePlatformCount[assignment.PlatformCode] > 0 {
					sourcePlatformCount[assignment.PlatformCode]--
				}
			}
		}
	}
	finishMigrationResult(&result, targets)
	return result
}

func nextMigrationGroupIndex(groups []migrationGroup, sourcePlatformCount map[string]int, mode string) int {
	best := -1
	if mode == MigrationModeRebalance {
		for i := range groups {
			if groupIsDuplicateAccount(groups[i], sourcePlatformCount) &&
				(best < 0 || groups[i].MinID < groups[best].MinID) {
				best = i
			}
		}
	}
	if best >= 0 {
		return best
	}
	best = 0
	for i := 1; i < len(groups); i++ {
		if groups[i].MinID < groups[best].MinID {
			best = i
		}
	}
	return best
}

func buildMigrationGroups(assignments []Assignment, accounts map[int64]accountBindingInfo) []migrationGroup {
	tenantGroups := make(map[int64]*migrationGroup)
	standalone := make([]*migrationGroup, 0)
	for _, assignment := range assignments {
		var tenantID int64
		var info accountBindingInfo
		var hasInfo bool
		if isTenantPlatform(assignment.PlatformCode) {
			tenantID = assignment.AccountID
		} else if acc, ok := accounts[assignment.AccountID]; ok {
			info = acc
			hasInfo = true
			tenantID = acc.TenantID
		}

		var group *migrationGroup
		if tenantID > 0 {
			group = tenantGroups[tenantID]
			if group == nil {
				group = &migrationGroup{
					Kind:        "tenant",
					TenantID:    tenantID,
					AccountInfo: make(map[int64]accountBindingInfo),
					MinID:       assignment.ID,
				}
				tenantGroups[tenantID] = group
			}
			if hasInfo {
				group.AccountInfo[assignment.AccountID] = info
			}
		} else {
			group = &migrationGroup{
				Kind:        "account",
				TenantID:    0,
				AccountInfo: make(map[int64]accountBindingInfo),
				MinID:       assignment.ID,
			}
			if hasInfo {
				group.AccountInfo[assignment.AccountID] = info
			}
			standalone = append(standalone, group)
		}
		group.Items = append(group.Items, assignment)
		if group.MinID == 0 || assignment.ID < group.MinID {
			group.MinID = assignment.ID
		}
	}
	groups := make([]migrationGroup, 0, len(tenantGroups)+len(standalone))
	for _, group := range tenantGroups {
		sort.Slice(group.Items, func(i, j int) bool { return group.Items[i].ID < group.Items[j].ID })
		groups = append(groups, *group)
	}
	for _, group := range standalone {
		groups = append(groups, *group)
	}
	sort.Slice(groups, func(i, j int) bool { return groups[i].MinID < groups[j].MinID })
	return groups
}

func groupPublishRunning(group migrationGroup, tenantRunning, accountRunning map[int64]bool) bool {
	if group.Kind == "tenant" && tenantRunning[group.TenantID] {
		return true
	}
	for _, item := range group.Items {
		if !isTenantPlatform(item.PlatformCode) && accountRunning[item.AccountID] {
			return true
		}
	}
	return false
}

func eligibleMigrationTargets(input migrationPlanInput, requested []int64) []*targetPlanState {
	requestedSet := make(map[int64]bool)
	if len(requested) > 0 {
		for _, id := range requested {
			if id > 0 && id != input.Source.ID {
				requestedSet[id] = true
			}
		}
	}
	states := make(map[int64]*targetPlanState)
	for _, candidate := range input.Candidates {
		if candidate.ID == input.Source.ID || candidate.DeletedAt.Valid || !proxyUsable(&candidate, input.Now) {
			continue
		}
		if len(requested) > 0 && !requestedSet[candidate.ID] {
			continue
		}
		state := &targetPlanState{Proxy: candidate, PlatformCount: make(map[string]int)}
		if usage, ok := input.Usage[candidate.ID]; ok {
			state.KnownUsage = true
			if usage.QuotaGB > 0 {
				state.UsageRatio = usage.UsedGB / usage.QuotaGB
			}
			if state.UsageRatio >= quotaBlockRatio {
				continue
			}
		}
		states[candidate.ID] = state
	}
	for _, assignment := range input.TargetAssignments {
		state := states[assignment.ProxyID]
		if state == nil {
			continue
		}
		state.BeforeCount++
		state.ProjectedCount++
		if !isTenantPlatform(assignment.PlatformCode) {
			state.PlatformCount[assignment.PlatformCode]++
		}
	}
	out := make([]*targetPlanState, 0, len(states))
	for _, state := range states {
		out = append(out, state)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Proxy.ID < out[j].Proxy.ID })
	return out
}

func groupIsDuplicateAccount(group migrationGroup, sourcePlatformCount map[string]int) bool {
	if group.Kind != "account" || len(group.Items) != 1 {
		return false
	}
	item := group.Items[0]
	return !isTenantPlatform(item.PlatformCode) && sourcePlatformCount[item.PlatformCode] > 1
}

func groupConflict(target *targetPlanState, group migrationGroup) int {
	platforms := make(map[string]struct{})
	for _, item := range group.Items {
		if !isTenantPlatform(item.PlatformCode) {
			platforms[item.PlatformCode] = struct{}{}
		}
	}
	conflict := 0
	for platform := range platforms {
		conflict += target.PlatformCount[platform]
	}
	return conflict
}

func bestTargetForGroup(targets []*targetPlanState, group migrationGroup, requireZeroConflict bool) *targetPlanState {
	var best *targetPlanState
	for _, target := range targets {
		if group.AllowedIDs != nil && !slices.Contains(group.AllowedIDs, target.Proxy.ID) {
			continue
		}
		conflict := groupConflict(target, group)
		if requireZeroConflict && conflict != 0 {
			continue
		}
		if best == nil || targetRanksBefore(target, best, conflict, groupConflict(best, group)) {
			best = target
		}
	}
	return best
}

func targetRanksBefore(a, b *targetPlanState, aConflict, bConflict int) bool {
	aHasConflict := aConflict > 0
	bHasConflict := bConflict > 0
	if aHasConflict != bHasConflict {
		return !aHasConflict
	}
	if a.ProjectedCount != b.ProjectedCount {
		return a.ProjectedCount < b.ProjectedCount
	}
	if a.KnownUsage != b.KnownUsage {
		return a.KnownUsage
	}
	if a.KnownUsage && a.UsageRatio != b.UsageRatio {
		return a.UsageRatio < b.UsageRatio
	}
	return a.Proxy.ID < b.Proxy.ID
}

func migrationAccountName(group migrationGroup, assignment Assignment, input migrationPlanInput) string {
	if isTenantPlatform(assignment.PlatformCode) {
		return tenantDisplayName(input.TenantNames, group.TenantID)
	}
	return group.AccountInfo[assignment.AccountID].AccountName
}

func appendSkippedGroup(result *MigrationResult, group migrationGroup, input migrationPlanInput, reason string) {
	for _, assignment := range group.Items {
		result.Skipped = append(result.Skipped, MigrationSkippedItem{
			AssignmentID: assignment.ID,
			GroupKind:    group.Kind,
			TenantID:     group.TenantID,
			PlatformCode: assignment.PlatformCode,
			AccountID:    assignment.AccountID,
			AccountName:  migrationAccountName(group, assignment, input),
			Reason:       reason,
		})
	}
}

func appendPlannedGroup(result *MigrationResult, group migrationGroup, input migrationPlanInput, target *targetPlanState) {
	for _, assignment := range group.Items {
		conflict := false
		if !isTenantPlatform(assignment.PlatformCode) {
			conflict = target.PlatformCount[assignment.PlatformCode] > 0
		}
		result.Items = append(result.Items, MigrationItem{
			AssignmentID:         assignment.ID,
			GroupKind:            group.Kind,
			TenantID:             group.TenantID,
			PlatformCode:         assignment.PlatformCode,
			AccountID:            assignment.AccountID,
			AccountName:          migrationAccountName(group, assignment, input),
			TargetProxyID:        target.Proxy.ID,
			TargetProxyIP:        target.Proxy.IP,
			SamePlatformConflict: conflict,
		})
	}
	result.PlannedCount += len(group.Items)
}

func finishMigrationResult(result *MigrationResult, targets []*targetPlanState) {
	sort.Slice(result.Skipped, func(i, j int) bool { return result.Skipped[i].AssignmentID < result.Skipped[j].AssignmentID })
	result.SkippedCount = len(result.Skipped)
	result.RemainingCount = result.TotalBindings - result.PlannedCount
	result.Source.AfterCount = result.RemainingCount
	result.Targets = make([]MigrationTarget, 0, len(targets))
	for _, target := range targets {
		result.Targets = append(result.Targets, MigrationTarget{
			ID:          target.Proxy.ID,
			IP:          target.Proxy.IP,
			Location:    target.Proxy.Location,
			Status:      target.Proxy.Status,
			BeforeCount: target.BeforeCount,
			AddedCount:  target.ProjectedCount - target.BeforeCount,
			AfterCount:  target.ProjectedCount,
		})
	}
}
