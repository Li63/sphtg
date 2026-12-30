// Package maintenance contains guarded, one-off metric queue repair operations.
// It is deliberately not used by the public task deletion API.
package maintenance

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const manifestVersion = 1
const staleRunningAfter = 95 * time.Minute

var ErrManifestDrift = errors.New("metric repair: live data differs from approved manifest")

type QuerySnapshot struct {
	ID        int64      `json:"id"`
	Status    string     `json:"status"`
	AccountID int64      `json:"account_id"`
	ProxyID   int64      `json:"proxy_id"`
	StartedAt *time.Time `json:"started_at,omitempty"`
}

type TaskSnapshot struct {
	ID                     int64           `json:"id"`
	TenantID               int64           `json:"tenant_id"`
	Status                 string          `json:"status"`
	CreatedAt              time.Time       `json:"created_at"`
	NextPendingQueryID     int64           `json:"next_pending_query_id"`
	Queries                []QuerySnapshot `json:"queries"`
	DoneCount              int             `json:"done_count"`
	FailedCount            int             `json:"failed_count"`
	RunningCount           int             `json:"running_count"`
	PendingCount           int             `json:"pending_count"`
	CreditTransactionCount int             `json:"credit_transaction_count"`
	RevenueShareCount      int             `json:"revenue_share_count"`
	GeoCheckupCount        int             `json:"geo_checkup_count"`
}

type Manifest struct {
	Version        int            `json:"version"`
	GeneratedAt    time.Time      `json:"generated_at"`
	AccountID      int64          `json:"account_id"`
	BlockerQueryID int64          `json:"blocker_query_id"`
	Delete         []TaskSnapshot `json:"delete"`
	Resume         []TaskSnapshot `json:"resume"`
	SHA256         string         `json:"sha256"`
}

type ApplyResult struct {
	BatchSHA256          string  `json:"batch_sha256"`
	AlreadyApplied       bool    `json:"already_applied"`
	DeletedTaskIDs       []int64 `json:"deleted_task_ids"`
	ResumedTaskIDs       []int64 `json:"resumed_task_ids"`
	ScreenshotCleanupErr []int64 `json:"screenshot_cleanup_error_task_ids,omitempty"`
}

// BuildManifest is read-only. IDs must cover exactly the queued/waiting-account
// tasks whose next pending query uses accountID, and Resume must contain the
// newest such task per tenant. It intentionally includes no question/answer text.
func BuildManifest(ctx context.Context, db *gorm.DB, accountID, blockerQueryID int64, deleteIDs, resumeIDs []int64) (*Manifest, error) {
	if db == nil || accountID <= 0 || blockerQueryID <= 0 {
		return nil, errors.New("database, account and blocker query are required")
	}
	deletes, err := normalizeIDs(deleteIDs)
	if err != nil {
		return nil, fmt.Errorf("delete ids: %w", err)
	}
	resumes, err := normalizeIDs(resumeIDs)
	if err != nil {
		return nil, fmt.Errorf("resume ids: %w", err)
	}
	if len(deletes) == 0 || len(resumes) == 0 {
		return nil, errors.New("delete and resume lists must both be nonempty")
	}
	all := append(append([]int64{}, deletes...), resumes...)
	if _, err := normalizeIDs(all); err != nil {
		return nil, fmt.Errorf("delete/resume overlap: %w", err)
	}
	m := &Manifest{Version: manifestVersion, GeneratedAt: time.Now().UTC(), AccountID: accountID, BlockerQueryID: blockerQueryID}
	if err := fillManifest(ctx, db, m, deletes, resumes); err != nil {
		return nil, err
	}
	m.SHA256, err = m.Digest()
	return m, err
}

func normalizeIDs(ids []int64) ([]int64, error) {
	out := append([]int64(nil), ids...)
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	for i, id := range out {
		if id <= 0 || (i > 0 && id == out[i-1]) {
			return nil, fmt.Errorf("invalid or duplicate task id %d", id)
		}
	}
	return out, nil
}

func (m *Manifest) Digest() (string, error) {
	copy := *m
	copy.SHA256 = ""
	b, err := json.Marshal(copy)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

func (m *Manifest) VerifyDigest() error {
	if m == nil || m.Version != manifestVersion || len(m.SHA256) != 64 {
		return errors.New("unsupported or incomplete repair manifest")
	}
	got, err := m.Digest()
	if err != nil {
		return err
	}
	if got != m.SHA256 {
		return errors.New("repair manifest checksum mismatch")
	}
	return nil
}

func fillManifest(ctx context.Context, db *gorm.DB, m *Manifest, deleteIDs, resumeIDs []int64) error {
	all := append(append([]int64{}, deleteIDs...), resumeIDs...)
	candidateIDs, err := accountCandidateIDs(ctx, db, m.AccountID)
	if err != nil {
		return err
	}
	sort.Slice(all, func(i, j int) bool { return all[i] < all[j] })
	if !reflect.DeepEqual(candidateIDs, all) {
		return fmt.Errorf("%w: account %d candidate tasks %v, supplied tasks %v", ErrManifestDrift, m.AccountID, candidateIDs, all)
	}
	for _, id := range deleteIDs {
		s, err := snapshotTask(ctx, db, id, m.AccountID)
		if err != nil {
			return err
		}
		m.Delete = append(m.Delete, s)
	}
	for _, id := range resumeIDs {
		s, err := snapshotTask(ctx, db, id, m.AccountID)
		if err != nil {
			return err
		}
		m.Resume = append(m.Resume, s)
	}
	if err := validateDisposition(m); err != nil {
		return err
	}
	return nil
}

func accountCandidateIDs(ctx context.Context, db *gorm.DB, accountID int64) ([]int64, error) {
	var ids []int64
	err := db.WithContext(ctx).Table("metric_tasks AS t").
		Select("t.id").
		Joins("JOIN metric_queries AS q ON q.id = (SELECT MIN(q2.id) FROM metric_queries AS q2 WHERE q2.task_id = t.id AND q2.status = 'pending')").
		Where("t.deleted_at IS NULL AND t.status IN ? AND q.account_id = ?", []string{"queued", "waiting_account"}, accountID).
		Order("t.id ASC").Pluck("t.id", &ids).Error
	return ids, err
}

func snapshotTask(ctx context.Context, db *gorm.DB, taskID, accountID int64) (TaskSnapshot, error) {
	var task struct {
		ID        int64
		TenantID  int64
		Status    string
		CreatedAt time.Time
	}
	err := db.WithContext(ctx).Table("metric_tasks").Select("id, tenant_id, status, created_at").
		Where("id = ? AND deleted_at IS NULL", taskID).Take(&task).Error
	if err != nil {
		return TaskSnapshot{}, fmt.Errorf("task %d: %w", taskID, err)
	}
	s := TaskSnapshot{ID: task.ID, TenantID: task.TenantID, Status: task.Status, CreatedAt: task.CreatedAt.UTC(), Queries: []QuerySnapshot{}}
	if s.Status != "queued" && s.Status != "waiting_account" {
		return s, fmt.Errorf("task %d has unexpected status %q", s.ID, s.Status)
	}
	if err := db.WithContext(ctx).Table("metric_queries").
		Select("id, status, account_id, proxy_id, started_at").Where("task_id = ? AND tenant_id = ?", s.ID, s.TenantID).
		Order("id ASC").Scan(&s.Queries).Error; err != nil {
		return s, err
	}
	if len(s.Queries) == 0 {
		return s, fmt.Errorf("task %d has no queries", s.ID)
	}
	for i := range s.Queries {
		q := &s.Queries[i]
		if q.StartedAt != nil {
			t := q.StartedAt.UTC()
			q.StartedAt = &t
		}
		switch q.Status {
		case "pending":
			s.PendingCount++
			if s.NextPendingQueryID == 0 {
				s.NextPendingQueryID = q.ID
				if q.AccountID != accountID {
					return s, fmt.Errorf("task %d next pending query %d uses account %d, want %d", s.ID, q.ID, q.AccountID, accountID)
				}
			}
		case "running":
			s.RunningCount++
		case "done":
			s.DoneCount++
		case "failed", "skipped":
			s.FailedCount++
		default:
			return s, fmt.Errorf("task %d query %d has unexpected status %q", s.ID, q.ID, q.Status)
		}
	}
	if s.NextPendingQueryID == 0 {
		return s, fmt.Errorf("task %d has no pending query", s.ID)
	}
	count := func(table, where string, args ...any) (int, error) {
		var n int64
		err := db.WithContext(ctx).Table(table).Where(where, args...).Count(&n).Error
		return int(n), err
	}
	if s.CreditTransactionCount, err = count("credit_transactions", "ref_type = ? AND ref_id = ?", "metric_task", s.ID); err != nil {
		return s, err
	}
	if s.RevenueShareCount, err = count("revenue_shares", "ref_type = ? AND ref_id = ?", "metric_task", s.ID); err != nil {
		return s, err
	}
	if s.GeoCheckupCount, err = count("geo_checkups", "task_id = ?", s.ID); err != nil {
		return s, err
	}
	return s, nil
}

func validateDisposition(m *Manifest) error {
	byTenant := map[int64][]TaskSnapshot{}
	blockerSeen := false
	for _, s := range append(append([]TaskSnapshot{}, m.Delete...), m.Resume...) {
		if s.GeoCheckupCount != 0 {
			return fmt.Errorf("task %d is linked from geo_checkups; aborting", s.ID)
		}
		byTenant[s.TenantID] = append(byTenant[s.TenantID], s)
		for _, q := range s.Queries {
			if q.Status != "running" {
				continue
			}
			if q.ID != m.BlockerQueryID || !containsTask(m.Delete, s.ID) {
				return fmt.Errorf("unexpected running query %d on task %d", q.ID, s.ID)
			}
			if q.StartedAt == nil || q.StartedAt.After(time.Now().Add(-staleRunningAfter)) {
				return fmt.Errorf("blocker query %d is not provably stale", q.ID)
			}
			blockerSeen = true
		}
	}
	if !blockerSeen {
		return fmt.Errorf("blocker query %d not found in delete tasks", m.BlockerQueryID)
	}
	resumeByTenant := map[int64]int64{}
	for _, s := range m.Resume {
		if s.RunningCount != 0 {
			return fmt.Errorf("resume task %d has running query", s.ID)
		}
		if resumeByTenant[s.TenantID] != 0 {
			return fmt.Errorf("tenant %d has multiple resume tasks", s.TenantID)
		}
		resumeByTenant[s.TenantID] = s.ID
	}
	for tenantID, group := range byTenant {
		sort.Slice(group, func(i, j int) bool {
			if group[i].CreatedAt.Equal(group[j].CreatedAt) {
				return group[i].ID < group[j].ID
			}
			return group[i].CreatedAt.Before(group[j].CreatedAt)
		})
		if resumeByTenant[tenantID] != group[len(group)-1].ID {
			return fmt.Errorf("tenant %d must resume latest task %d", tenantID, group[len(group)-1].ID)
		}
	}
	return nil
}

func containsTask(tasks []TaskSnapshot, id int64) bool {
	for _, task := range tasks {
		if task.ID == id {
			return true
		}
	}
	return false
}

// Apply refuses any drift, other in-flight query, or foreign waiter. Callers
// must stop every metric scheduler and verify an external backup first.
func Apply(ctx context.Context, db *gorm.DB, m *Manifest, confirmHash, screenshotRoot string) (*ApplyResult, error) {
	if err := m.VerifyDigest(); err != nil {
		return nil, err
	}
	if confirmHash != m.SHA256 {
		return nil, errors.New("--confirm-sha256 does not match manifest")
	}
	if db == nil {
		return nil, errors.New("database is nil")
	}
	if err := ensureRepairNoDispatchLeases(db.WithContext(ctx)); err != nil {
		return nil, err
	}
	result := &ApplyResult{BatchSHA256: m.SHA256, DeletedTaskIDs: []int64{}, ResumedTaskIDs: []int64{}}
	for _, t := range m.Delete {
		result.DeletedTaskIDs = append(result.DeletedTaskIDs, t.ID)
	}
	for _, t := range m.Resume {
		result.ResumedTaskIDs = append(result.ResumedTaskIDs, t.ID)
	}
	var existing int64
	if err := db.WithContext(ctx).Table("metric_task_repair_audits").Where("batch_hash = ?", m.SHA256).Count(&existing).Error; err != nil {
		return nil, err
	}
	if existing > 0 {
		if existing != int64(len(m.Delete)+len(m.Resume)) {
			return nil, errors.New("partial repair audit exists; manual inspection required")
		}
		var audits []struct {
			TaskID int64
			Action string
		}
		if err := db.WithContext(ctx).Table("metric_task_repair_audits").
			Select("task_id, action").Where("batch_hash = ?", m.SHA256).Find(&audits).Error; err != nil {
			return nil, err
		}
		expected := map[int64]string{}
		for _, t := range m.Delete {
			expected[t.ID] = "purge"
		}
		for _, t := range m.Resume {
			expected[t.ID] = "resume"
		}
		for _, a := range audits {
			if expected[a.TaskID] != a.Action {
				return nil, errors.New("repair audit task/action mismatch")
			}
			delete(expected, a.TaskID)
		}
		if len(expected) != 0 {
			return nil, errors.New("repair audit missing task")
		}
		for _, t := range m.Delete {
			var n int64
			if err := db.WithContext(ctx).Table("metric_tasks").Where("id = ?", t.ID).Count(&n).Error; err != nil {
				return nil, err
			}
			if n != 0 {
				return nil, errors.New("repair audit exists but deleted task still exists")
			}
		}
		for _, t := range m.Resume {
			var n int64
			if err := db.WithContext(ctx).Table("metric_tasks").Where("id = ?", t.ID).Count(&n).Error; err != nil {
				return nil, err
			}
			if n != 1 {
				return nil, errors.New("repair audit exists but resumed task is missing")
			}
		}
		result.AlreadyApplied = true
		cleanupScreenshots(screenshotRoot, result)
		return result, nil
	}

	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		allIDs := make([]int64, 0, len(m.Delete)+len(m.Resume))
		for _, s := range append(append([]TaskSnapshot{}, m.Delete...), m.Resume...) {
			allIDs = append(allIDs, s.ID)
		}
		sort.Slice(allIDs, func(i, j int) bool { return allIDs[i] < allIDs[j] })
		var locked []struct{ ID int64 }
		if err := tx.Table("metric_tasks").Select("id").Where("id IN ?", allIDs).
			Order("id ASC").Clauses(clause.Locking{Strength: "UPDATE"}).Find(&locked).Error; err != nil {
			return err
		}
		if len(locked) != len(allIDs) {
			return ErrManifestDrift
		}
		live := &Manifest{Version: manifestVersion, AccountID: m.AccountID, BlockerQueryID: m.BlockerQueryID}
		deleteIDs, resumeIDs := make([]int64, 0, len(m.Delete)), make([]int64, 0, len(m.Resume))
		for _, s := range m.Delete {
			deleteIDs = append(deleteIDs, s.ID)
		}
		for _, s := range m.Resume {
			resumeIDs = append(resumeIDs, s.ID)
		}
		if err := fillManifest(ctx, tx, live, deleteIDs, resumeIDs); err != nil {
			return err
		}
		if !reflect.DeepEqual(live.Delete, m.Delete) || !reflect.DeepEqual(live.Resume, m.Resume) {
			return ErrManifestDrift
		}
		var otherRunning int64
		if err := tx.Table("metric_queries").Where("status = 'running' AND id <> ?", m.BlockerQueryID).Count(&otherRunning).Error; err != nil {
			return err
		}
		if otherRunning != 0 {
			return fmt.Errorf("%d other running queries remain; scheduler may still be active", otherRunning)
		}
		if err := ensureRepairDispatchAndTemplateIdle(tx, allIDs); err != nil {
			return err
		}
		for _, occupancy := range []struct {
			table string
			where string
			args  []any
		}{
			{"metric_login_sessions", "target_account_id = ? AND status IN ?", []any{m.AccountID, []string{"waiting", "scanned"}}},
			{"desktop_login_sessions", "target_account_id = ? AND mode IN ? AND status IN ?", []any{m.AccountID, []string{"relogin", "open"}, []string{"waiting_credentials", "uploaded", "validating", "confirmation_required"}}},
			{"metric_account_probes", "account_id = ? AND status = 'running'", []any{m.AccountID}},
		} {
			var n int64
			if err := tx.Table(occupancy.table).Where(occupancy.where, occupancy.args...).Count(&n).Error; err != nil {
				return err
			}
			if n != 0 {
				return fmt.Errorf("account %d still has %d active rows in %s", m.AccountID, n, occupancy.table)
			}
		}
		var waiters []struct{ TaskID int64 }
		if err := tx.Table("metric_query_waiters").Select("task_id").Where("account_id = ?", m.AccountID).Find(&waiters).Error; err != nil {
			return fmt.Errorf("metric_query_waiters migration required: %w", err)
		}
		for _, w := range waiters {
			found := false
			for _, id := range allIDs {
				if id == w.TaskID {
					found = true
					break
				}
			}
			if !found {
				return fmt.Errorf("account %d has waiter for unrelated task %d", m.AccountID, w.TaskID)
			}
		}
		for _, s := range m.Delete {
			if err := insertAudit(tx, m, s, "purge", "no_refund"); err != nil {
				return err
			}
		}
		for _, s := range m.Resume {
			if err := insertAudit(tx, m, s, "resume", "unchanged"); err != nil {
				return err
			}
		}
		if err := tx.Exec("DELETE FROM metric_query_waiters WHERE task_id IN ?", deleteIDs).Error; err != nil {
			return err
		}
		for _, table := range []string{"metric_query_insights", "metric_guided_snapshots", "metric_task_query_snapshots", "metric_reports", "metric_queries", "metric_questions"} {
			if err := tx.Exec("DELETE FROM "+table+" WHERE task_id IN ?", deleteIDs).Error; err != nil {
				return fmt.Errorf("delete %s: %w", table, err)
			}
		}
		if err := tx.Exec("DELETE FROM metric_tasks WHERE id IN ?", deleteIDs).Error; err != nil {
			return err
		}
		if err := tx.Exec("DELETE FROM metric_query_waiters WHERE task_id IN ? AND account_id = ?", resumeIDs, m.AccountID).Error; err != nil {
			return err
		}
		ordered := append([]TaskSnapshot{}, m.Resume...)
		sort.Slice(ordered, func(i, j int) bool {
			if ordered[i].CreatedAt.Equal(ordered[j].CreatedAt) {
				return ordered[i].ID < ordered[j].ID
			}
			return ordered[i].CreatedAt.Before(ordered[j].CreatedAt)
		})
		now := time.Now()
		for i, s := range ordered {
			var next QuerySnapshot
			for _, q := range s.Queries {
				if q.ID == s.NextPendingQueryID {
					next = q
					break
				}
			}
			if next.ID == 0 || next.Status != "pending" || next.AccountID != m.AccountID {
				return ErrManifestDrift
			}
			if err := tx.Exec(`INSERT INTO metric_query_waiters
				(query_id, task_id, tenant_id, account_id, proxy_id, wait_reason, waiting_since, next_eligible_at)
				VALUES (?, ?, ?, ?, ?, 'account_busy', ?, NULL)`,
				next.ID, s.ID, s.TenantID, m.AccountID, next.ProxyID, s.CreatedAt).Error; err != nil {
				return err
			}
			// The durable waiter determines FIFO. Distinct scheduled_at values
			// avoid a startup burst before the queue-admission check runs.
			if err := tx.Exec(`UPDATE metric_tasks SET status = 'queued', stage = 'asking', scheduled_at = ?, error = ''
				WHERE id = ? AND tenant_id = ? AND status IN ('queued', 'waiting_account')`,
				now.Add(time.Duration(i)*time.Second), s.ID, s.TenantID).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	cleanupScreenshots(screenshotRoot, result)
	return result, nil
}

// A terminal query can still own a browser lease. Older databases have
// neither new schema; partially applied template migrations fail closed.
func ensureRepairDispatchAndTemplateIdle(tx *gorm.DB, taskIDs []int64) error {
	if err := ensureRepairNoDispatchLeases(tx); err != nil {
		return err
	}
	hasTemplateRunID, err := repairColumnExists(tx, "metric_tasks", "template_run_id")
	if err != nil {
		return err
	}
	hasTemplateRuns, err := repairTableExists(tx, "metric_template_runs")
	if err != nil {
		return err
	}
	if hasTemplateRunID != hasTemplateRuns {
		return errors.New("metric template run migration is incomplete; repair aborted")
	}
	if !hasTemplateRuns {
		return nil
	}
	var linked int64
	if err := tx.Table("metric_tasks").Where("id IN ? AND template_run_id IS NOT NULL", taskIDs).Count(&linked).Error; err != nil {
		return err
	}
	if linked != 0 {
		return fmt.Errorf("%d repair tasks are linked to metric template runs", linked)
	}
	if err := tx.Table("metric_template_runs").Where("task_id IN ?", taskIDs).Count(&linked).Error; err != nil {
		return err
	}
	if linked != 0 {
		return fmt.Errorf("%d metric template runs reference repair tasks", linked)
	}
	return nil
}

func ensureRepairNoDispatchLeases(tx *gorm.DB) error {
	hasDispatchOwner, err := repairColumnExists(tx, "metric_queries", "dispatch_owner")
	if err != nil {
		return err
	}
	if hasDispatchOwner {
		var leased int64
		if err := tx.Table("metric_queries").Where("dispatch_owner <> ''").Count(&leased).Error; err != nil {
			return err
		}
		if leased != 0 {
			return fmt.Errorf("%d metric query dispatch leases remain; browser activity must be resolved before repair", leased)
		}
	}
	return nil
}

func repairColumnExists(tx *gorm.DB, table, column string) (bool, error) {
	var count int64
	err := tx.Raw(`SELECT COUNT(*) FROM information_schema.COLUMNS
		WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? AND COLUMN_NAME = ?`, table, column).Scan(&count).Error
	return count != 0, err
}

func repairTableExists(tx *gorm.DB, table string) (bool, error) {
	var count int64
	err := tx.Raw(`SELECT COUNT(*) FROM information_schema.TABLES
		WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ?`, table).Scan(&count).Error
	return count != 0, err
}

func insertAudit(tx *gorm.DB, m *Manifest, s TaskSnapshot, action, refundPolicy string) error {
	blockerID := int64(0)
	for _, q := range s.Queries {
		if q.ID == m.BlockerQueryID {
			blockerID = q.ID
			break
		}
	}
	return tx.Exec(`INSERT INTO metric_task_repair_audits
		(batch_hash, action, task_id, tenant_id, account_id, blocker_query_id, next_pending_query_id, original_status,
		 query_count, done_count, failed_count, running_count, pending_count,
		 credit_transaction_count, revenue_share_count, billing_ref_type, billing_ref_id, refund_policy)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'metric_task', ?, ?)`,
		m.SHA256, action, s.ID, s.TenantID, m.AccountID, blockerID, s.NextPendingQueryID, s.Status,
		len(s.Queries), s.DoneCount, s.FailedCount, s.RunningCount, s.PendingCount,
		s.CreditTransactionCount, s.RevenueShareCount, s.ID, refundPolicy).Error
}

func cleanupScreenshots(root string, result *ApplyResult) {
	if root == "" || result == nil {
		return
	}
	for _, id := range result.DeletedTaskIDs {
		if err := os.RemoveAll(filepath.Join(root, fmt.Sprint(id))); err != nil {
			result.ScreenshotCleanupErr = append(result.ScreenshotCleanupErr, id)
		}
	}
}
