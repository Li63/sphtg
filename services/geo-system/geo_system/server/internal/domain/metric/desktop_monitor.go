package metric

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"image/png"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"go.uber.org/zap"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/yuanxujie/geo-system/internal/domain/metric/prober"
	"github.com/yuanxujie/geo-system/internal/domain/metric/rule"
	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/domain/proxy"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
)

const (
	DesktopScreenshotMaxBytes = 10 << 20
	desktopLeaseTTL           = 5 * time.Minute
)

var (
	ErrDesktopLeaseLost  = errors.New("桌面测评租约已失效")
	ErrDesktopInput      = errors.New("桌面测评参数无效")
	ErrDesktopCredential = errors.New("测评账号凭据不可用，请重新登录")
)

type DesktopQueryClaim struct {
	LeaseID        string                 `json:"lease_id"`
	LeaseExpiresAt time.Time              `json:"lease_expires_at"`
	QueryID        int64                  `json:"query_id"`
	TaskID         int64                  `json:"task_id"`
	TaskName       string                 `json:"task_name"`
	EvalKind       string                 `json:"eval_kind"`
	QuestionID     int64                  `json:"question_id"`
	Question       string                 `json:"question"`
	PlatformCode   string                 `json:"platform_code"`
	AccountID      int64                  `json:"account_id"`
	CookieBundle   *platform.CookieBundle `json:"cookie_bundle"`
	Rule           *rule.Rule             `json:"rule"`
	BrandNames     []string               `json:"brand_names"`
}

type DesktopQueryCompleteInput struct {
	LeaseID        string            `json:"lease_id"`
	Status         string            `json:"status"`
	ResponseText   string            `json:"response_text"`
	ShareURL       string            `json:"share_url"`
	ScreenshotPath string            `json:"screenshot_path"`
	Citations      []prober.Citation `json:"citations"`
	CitationsJSON  []prober.Citation `json:"citations_json"`
	DurationMs     int               `json:"duration_ms"`
	ResultMode     string            `json:"result_mode"`
	ErrorCode      string            `json:"error_code"`
	ErrorMessage   string            `json:"error_message"`
}

func (s *Service) ExecutionChannelForTenant(tenantID int64) (channel string, reason string, err error) {
	_, channel, reason, err = s.metricExecutionPolicy(tenantID)
	return
}

func (s *Service) metricExecutionPolicy(tenantID int64) (source, channel, reason string, err error) {
	if s.tenants == nil {
		return tenant.MetricAccountSourceTenant, ExecutionChannelOnline, "", nil
	}
	org, err := s.tenants.Get(tenantID)
	if err != nil {
		return "", "", "", err
	}
	source, err = tenant.NormalizeMetricAccountSource(org.MetricAccountSource)
	if err != nil {
		return "", "", "", err
	}
	if source == tenant.MetricAccountSourcePlatform || org.ParentAgentID == 0 || isOperatorOrgType(org.OrgType) || (s.pricing != nil && s.pricing.IsNodeMode()) {
		return source, ExecutionChannelOnline, "", nil
	}
	if s.proxySvc == nil {
		return "", "", "", errors.New("代理 IP 池服务未就绪")
	}
	_, err = s.proxySvc.TenantAllowedProxyIDs(tenantID)
	switch {
	case errors.Is(err, proxy.ErrAgentPoolDisabled):
		return source, ExecutionChannelDesktop, "所属代理商未开启代理 IP 池，请使用桌面客户端执行测评", nil
	case errors.Is(err, proxy.ErrAgentPoolEmpty):
		return source, ExecutionChannelDesktop, "所属代理商未分配可用代理 IP，请使用桌面客户端执行测评", nil
	case err != nil:
		return "", "", "", err
	default:
		return source, ExecutionChannelOnline, "", nil
	}
}

func failDesktopQueryAndAdvanceTaskTx(ctx context.Context, tx *gorm.DB, taskID, tenantID, queryID int64, fromStatus, toStatus, failureReason, errMsg string, now time.Time) (int64, error) {
	// Lock the task row first so concurrent completion/reclaim transactions
	// serialize terminal counting and never miss the transition to analyzing.
	var task Task
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Select("id, status").
		Where("id = ? AND tenant_id = ? AND execution_channel = ?", taskID, tenantID, ExecutionChannelDesktop).
		Take(&task).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return 0, nil
		}
		return 0, err
	}
	res := tx.Model(&Query{}).
		Where("id = ? AND task_id = ? AND tenant_id = ? AND status = ?", queryID, taskID, tenantID, fromStatus).
		Updates(map[string]any{
			"status":         toStatus,
			"failure_reason": failureReason,
			"error":          errMsg,
			"completed_at":   now,
		})
	if res.Error != nil {
		return 0, res.Error
	}
	if res.RowsAffected == 0 {
		return 0, nil
	}
	total, terminal, _, err := NewRepository(tx).QueryTerminalStats(ctx, taskID)
	if err != nil || total == 0 {
		return 0, err
	}
	if task.Status != TaskStatusQueued && task.Status != TaskStatusRunning {
		return 0, nil
	}
	if total == terminal {
		upd := tx.Model(&Task{}).
			Where("id = ? AND tenant_id = ? AND execution_channel = ? AND status IN ?", taskID, tenantID, ExecutionChannelDesktop, []string{TaskStatusQueued, TaskStatusRunning}).
			Updates(map[string]any{"status": TaskStatusAnalyzing, "stage": TaskStageAnalyzing, "progress": 92, "updated_at": now})
		if upd.Error != nil {
			return 0, upd.Error
		}
		if upd.RowsAffected == 1 {
			return taskID, nil
		}
		return 0, nil
	}
	return 0, tx.Model(&Task{}).
		Where("id = ? AND tenant_id = ? AND execution_channel = ? AND status IN ?", taskID, tenantID, ExecutionChannelDesktop, []string{TaskStatusQueued, TaskStatusRunning}).
		Update("progress", 10+terminal*80/total).Error
}

// failDesktopLeaseTx terminates an active lease fail-closed so a query that may
// have already been sent to an AI platform is never re-sent as pending.
func failDesktopLeaseTx(ctx context.Context, tx *gorm.DB, lease *DesktopLease, leaseStatus, queryStatus, failureReason, errMsg string, now time.Time) (int64, error) {
	if err := tx.Model(lease).Update("status", leaseStatus).Error; err != nil {
		return 0, err
	}
	return failDesktopQueryAndAdvanceTaskTx(ctx, tx, lease.TaskID, lease.TenantID, lease.QueryID, QueryStatusRunning, queryStatus, failureReason, errMsg, now)
}

func expireDesktopLeases(ctx context.Context, tx *gorm.DB, tenantID int64, now time.Time) ([]int64, error) {
	q := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("status = 'active' AND lease_expires_at <= ?", now)
	if tenantID > 0 {
		q = q.Where("tenant_id = ?", tenantID)
	}
	var expired []DesktopLease
	if err := q.Order("lease_expires_at ASC").Limit(50).Find(&expired).Error; err != nil {
		return nil, err
	}
	var analyzeIDs []int64
	for index := range expired {
		taskID, err := failDesktopLeaseTx(ctx, tx, &expired[index], "expired", QueryStatusFailed,
			"desktop_lease_expired", "桌面客户端执行超时未上报，为避免重复提问已终止该条", now)
		if err != nil {
			return nil, err
		}
		if taskID > 0 {
			analyzeIDs = append(analyzeIDs, taskID)
		}
	}
	return analyzeIDs, nil
}

func (s *Service) ClaimDesktopQuery(ctx context.Context, tenantID int64, deviceID, revision string, supportedPlatforms []string) (*DesktopQueryClaim, error) {
	return s.claimDesktopQuery(ctx, tenantID, 0, deviceID, revision, supportedPlatforms)
}

func (s *Service) ClaimMemberDesktopQuery(ctx context.Context, tenantID, userID int64, deviceID, revision string, supportedPlatforms []string) (*DesktopQueryClaim, error) {
	if userID <= 0 {
		return nil, ErrDesktopInput
	}
	return s.claimDesktopQuery(ctx, tenantID, userID, deviceID, revision, supportedPlatforms)
}

func (s *Service) findUsableReplacementAccountTx(tx *gorm.DB, tenantID int64, platformCode string, excludeAccountID int64) (*platformaccount.Account, *platform.CookieBundle) {
	if s.accountsSvc == nil {
		return nil, nil
	}
	var candidates []platformaccount.Account
	q := tx.Where("tenant_id = ? AND platform_code = ? AND is_public_pool = 0 AND deleted_at IS NULL AND status IN ?",
		tenantID, platformCode, []string{platformaccount.StatusHealthy, platformaccount.StatusUnknown})
	if excludeAccountID > 0 {
		q = q.Where("id <> ?", excludeAccountID)
	}
	if err := q.Order("id ASC").Limit(20).Find(&candidates).Error; err != nil {
		return nil, nil
	}
	for i := range candidates {
		bundle, err := s.accountsSvc.DecodeCredentialBundle(&candidates[i])
		if err == nil && platformaccount.MetricCredentialPresent(bundle) {
			return &candidates[i], bundle
		}
	}
	return nil, nil
}

func (s *Service) claimDesktopQuery(ctx context.Context, tenantID, createdBy int64, deviceID, revision string, supportedPlatforms []string) (*DesktopQueryClaim, error) {
	if tenantID <= 0 || strings.TrimSpace(deviceID) == "" || len(deviceID) > 64 || len(revision) > 40 || len(supportedPlatforms) > 100 {
		return nil, ErrDesktopInput
	}
	var claim *DesktopQueryClaim
	var analyzeIDs []int64
	err := s.repo.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		now := time.Now()
		var expErr error
		analyzeIDs, expErr = expireDesktopLeases(ctx, tx, tenantID, now)
		if expErr != nil {
			return expErr
		}
		for attempt := 0; attempt < 10; attempt++ {
			candidates := tx.Table("metric_queries AS q").Select("q.*").
				Joins("JOIN metric_tasks AS t ON t.id = q.task_id AND t.tenant_id = q.tenant_id AND t.deleted_at IS NULL").
				Joins("JOIN organizations AS org ON org.id = q.tenant_id AND org.deleted_at IS NULL AND org.metric_enabled = 1").
				Joins("JOIN platform_accounts AS a ON a.id = q.account_id AND a.tenant_id = q.tenant_id AND a.platform_code = q.platform_code").
				Joins("JOIN metric_rules AS r ON r.platform_code = q.platform_code AND r.deleted_at IS NULL AND r.enabled = 1").
				Where("q.tenant_id = ? AND q.status = ? AND q.dispatch_owner = ''", tenantID, QueryStatusPending).
				Where("t.execution_channel = ? AND t.status IN ? AND (t.scheduled_at IS NULL OR t.scheduled_at <= ?)", ExecutionChannelDesktop, []string{TaskStatusQueued, TaskStatusRunning}, now).
				Where("org.metric_account_source IN ('tenant','') AND a.deleted_at IS NULL AND a.is_public_pool = 0 AND a.status IN ?", []string{platformaccount.StatusHealthy, platformaccount.StatusUnknown}).
				Where("NOT EXISTS (SELECT 1 FROM metric_queries busy WHERE busy.account_id = q.account_id AND (busy.status = 'running' OR busy.dispatch_owner <> ''))").
				Where("NOT EXISTS (SELECT 1 FROM metric_login_sessions ml WHERE ml.target_account_id = q.account_id AND ml.status IN ('waiting','scanned'))").
				Where("NOT EXISTS (SELECT 1 FROM desktop_login_sessions dl WHERE dl.target_account_id = q.account_id AND dl.mode IN ('relogin','open') AND dl.status IN ('waiting_credentials','uploaded','validating','confirmation_required'))")
			if createdBy > 0 {
				candidates = candidates.Where("a.created_by = ?", createdBy)
			}
			if len(supportedPlatforms) > 0 {
				candidates = candidates.Where("q.platform_code IN ?", supportedPlatforms)
			}
			var query Query
			err := candidates.Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).Order("q.id ASC").Take(&query).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			if err != nil {
				return err
			}
			var account platformaccount.Account
			if err := tx.Where("id = ? AND tenant_id = ? AND platform_code = ? AND is_public_pool = 0", query.AccountID, tenantID, query.PlatformCode).Take(&account).Error; err != nil {
				return err
			}
			bundle, err := s.accountsSvc.DecodeCredentialBundle(&account)
			if err != nil || !platformaccount.MetricCredentialPresent(bundle) {
				// Avoid head-of-line blocking when a healthy/unknown account has corrupted/empty credentials.
				if replacement, repBundle := s.findUsableReplacementAccountTx(tx, tenantID, query.PlatformCode, account.ID); replacement != nil && repBundle != nil && (createdBy == 0 || replacement.CreatedBy == createdBy) {
					if updErr := tx.Model(&query).Update("account_id", replacement.ID).Error; updErr != nil {
						return updErr
					}
					query.AccountID = replacement.ID
					account = *replacement
					bundle = repBundle
				} else {
					tid, ferr := failDesktopQueryAndAdvanceTaskTx(ctx, tx, query.TaskID, tenantID, query.ID,
						QueryStatusPending, QueryStatusFailed, "credential_unavailable", "测评账号登录凭据已失效，请重新登录", now)
					if ferr != nil {
						return ferr
					}
					if tid > 0 {
						analyzeIDs = append(analyzeIDs, tid)
					}
					continue
				}
			}
			var rules rule.Rule
			if err := tx.Where("platform_code = ? AND enabled = 1", query.PlatformCode).Take(&rules).Error; err != nil {
				return err
			}
			var question Question
			if err := tx.Where("id = ? AND task_id = ? AND tenant_id = ?", query.QuestionID, query.TaskID, tenantID).Take(&question).Error; err != nil {
				return err
			}
			var task Task
			if err := tx.Where("id = ? AND tenant_id = ?", query.TaskID, tenantID).Take(&task).Error; err != nil {
				return err
			}
			var token [24]byte
			if _, err := rand.Read(token[:]); err != nil {
				return err
			}
			lease := DesktopLease{ID: hex.EncodeToString(token[:]), TaskID: query.TaskID, QueryID: query.ID, TenantID: tenantID,
				DeviceID: deviceID, ExecutorRevision: revision, Status: "active", LeaseExpiresAt: time.Now().Add(desktopLeaseTTL).Truncate(time.Second)}
			if err := tx.Create(&lease).Error; err != nil {
				return err
			}
			if err := tx.Model(&query).Updates(map[string]any{"status": QueryStatusRunning, "started_at": now}).Error; err != nil {
				return err
			}
			if task.Status == TaskStatusQueued {
				if err := tx.Model(&task).Updates(queuedTaskClaimPatch(now)).Error; err != nil {
					return err
				}
			}
			claim = &DesktopQueryClaim{LeaseID: lease.ID, LeaseExpiresAt: lease.LeaseExpiresAt, QueryID: query.ID, TaskID: task.ID,
				TaskName: task.Name, EvalKind: task.EvalKind,
				QuestionID: question.ID, Question: question.Question, PlatformCode: query.PlatformCode, AccountID: account.ID,
				CookieBundle: bundle, Rule: &rules, BrandNames: brandNamesFromTaskFields(&task)}
			return nil
		}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, err
	}
	for _, taskID := range analyzeIDs {
		if s.desktopAnalysis != nil {
			s.desktopAnalysis(taskID)
		}
	}
	return claim, nil
}

func (s *Service) withDesktopLease(ctx context.Context, tenantID int64, deviceID string, queryID int64, leaseID string, apply func(*gorm.DB, *DesktopLease, *Task, *Query) error) error {
	if tenantID <= 0 || queryID <= 0 || deviceID == "" || leaseID == "" {
		return ErrDesktopInput
	}
	err := s.repo.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		lock := clause.Locking{Strength: "UPDATE"}
		var lease DesktopLease
		if err := tx.Clauses(lock).Where("id = ? AND tenant_id = ? AND device_id = ? AND query_id = ? AND status = 'active'", leaseID, tenantID, deviceID, queryID).Take(&lease).Error; err != nil {
			return err
		}
		var task Task
		if err := tx.Clauses(lock).Where("id = ? AND tenant_id = ? AND execution_channel = ?", lease.TaskID, tenantID, ExecutionChannelDesktop).Take(&task).Error; err != nil {
			return err
		}
		var query Query
		if err := tx.Clauses(lock).Where("id = ? AND tenant_id = ? AND task_id = ? AND status = ?", queryID, tenantID, task.ID, QueryStatusRunning).Take(&query).Error; err != nil {
			return err
		}
		if !lease.LeaseExpiresAt.After(time.Now()) || (task.Status != TaskStatusRunning && task.Status != TaskStatusCancelled) {
			return ErrDesktopLeaseLost
		}
		return apply(tx, &lease, &task, &query)
	})
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrDesktopLeaseLost
	}
	return err
}

func (s *Service) RenewDesktopLease(ctx context.Context, tenantID int64, deviceID string, queryID int64, leaseID string) (cancelled bool, expiresAt time.Time, err error) {
	err = s.withDesktopLease(ctx, tenantID, deviceID, queryID, leaseID, func(tx *gorm.DB, lease *DesktopLease, task *Task, query *Query) error {
		if task.Status == TaskStatusCancelled {
			cancelled = true
			_, err := failDesktopLeaseTx(ctx, tx, lease, "cancelled", QueryStatusSkipped, "task_cancelled", "任务已取消", time.Now())
			return err
		}
		expiresAt = time.Now().Add(desktopLeaseTTL).Truncate(time.Second)
		return tx.Model(lease).Update("lease_expires_at", expiresAt).Error
	})
	return
}

func (s *Service) ReleaseDesktopQuery(ctx context.Context, tenantID int64, deviceID string, queryID int64, leaseID, reason string) error {
	var analyzeTaskID int64
	err := s.withDesktopLease(ctx, tenantID, deviceID, queryID, leaseID, func(tx *gorm.DB, lease *DesktopLease, task *Task, query *Query) error {
		msg := "桌面客户端已停止或中断，为避免重复提问已终止该条"
		if strings.TrimSpace(reason) != "" {
			msg = msg + " (" + strings.TrimSpace(reason) + ")"
		}
		var ferr error
		analyzeTaskID, ferr = failDesktopLeaseTx(ctx, tx, lease, "released", QueryStatusFailed, "desktop_stopped", msg, time.Now())
		return ferr
	})
	if err == nil && analyzeTaskID > 0 && s.desktopAnalysis != nil {
		s.desktopAnalysis(analyzeTaskID)
	}
	return err
}

func (s *Service) SaveDesktopQueryScreenshot(ctx context.Context, tenantID int64, deviceID string, queryID int64, leaseID string, pngData []byte) (string, error) {
	if len(pngData) == 0 || len(pngData) > DesktopScreenshotMaxBytes {
		return "", ErrDesktopInput
	}
	config, err := png.DecodeConfig(bytes.NewReader(pngData))
	if err != nil || int64(config.Width)*int64(config.Height) > 32_000_000 {
		return "", ErrDesktopInput
	}
	if _, err := png.Decode(bytes.NewReader(pngData)); err != nil {
		return "", ErrDesktopInput
	}
	if s.shotRoot == "" {
		return "", errors.New("screenshot root 未配置")
	}
	var relative string
	err = s.withDesktopLease(ctx, tenantID, deviceID, queryID, leaseID, func(tx *gorm.DB, lease *DesktopLease, task *Task, query *Query) error {
		if task.Status != TaskStatusRunning {
			return ErrDesktopLeaseLost
		}
		relative = fmt.Sprintf("task-%d/%d.png", task.ID, query.ID)
		path := filepath.Join(s.shotRoot, relative)
		if err := os.MkdirAll(filepath.Dir(path), 0750); err != nil {
			return err
		}
		temp, err := os.CreateTemp(filepath.Dir(path), ".metric-*")
		if err != nil {
			return err
		}
		defer os.Remove(temp.Name())
		_, writeErr := temp.Write(pngData)
		closeErr := temp.Close()
		if writeErr != nil || closeErr != nil {
			return errors.Join(writeErr, closeErr)
		}
		if err := os.Rename(temp.Name(), path); err != nil {
			return err
		}
		return tx.Model(query).Update("screenshot_path", relative).Error
	})
	return relative, err
}

func desktopWebURL(raw string) bool {
	parsed, err := url.Parse(raw)
	return err == nil && (parsed.Scheme == "https" || parsed.Scheme == "http") && parsed.Hostname() != "" && parsed.User == nil
}

func (s *Service) CompleteDesktopQuery(ctx context.Context, tenantID int64, deviceID string, queryID int64, in DesktopQueryCompleteInput) (string, error) {
	if (in.Status != QueryStatusDone && in.Status != QueryStatusFailed) || (in.Status == QueryStatusDone && strings.TrimSpace(in.ResponseText) == "") ||
		(in.ResultMode != "" && in.ResultMode != ResultModeNatural) || in.DurationMs < 0 || in.DurationMs > 2147483647 ||
		utf8.RuneCountInString(in.ErrorCode) > 32 || utf8.RuneCountInString(in.ErrorMessage) > 500 ||
		(in.ShareURL != "" && (!desktopWebURL(in.ShareURL) || utf8.RuneCountInString(in.ShareURL) > 1000)) {
		return "", ErrDesktopInput
	}
	if in.CitationsJSON != nil {
		if in.Citations != nil {
			return "", ErrDesktopInput
		}
		in.Citations = in.CitationsJSON
	}
	if in.Citations == nil {
		in.Citations = []prober.Citation{}
	}
	for _, citation := range in.Citations {
		if !desktopWebURL(citation.Link) {
			return "", ErrDesktopInput
		}
	}
	var taskStatus string
	var taskID int64
	err := s.withDesktopLease(ctx, tenantID, deviceID, queryID, in.LeaseID, func(tx *gorm.DB, lease *DesktopLease, task *Task, query *Query) error {
		if task.Status != TaskStatusRunning {
			return ErrDesktopLeaseLost
		}
		if in.ScreenshotPath != "" && in.ScreenshotPath != query.ScreenshotPath {
			return ErrDesktopInput
		}
		mentioned, rank := prober.AnalyzeBrandMention(in.ResponseText, brandNamesFromTaskFields(task))
		leaseStatus := "completed"
		if in.Status == QueryStatusFailed {
			leaseStatus = "failed"
			mentioned, rank = false, 0
		}
		if err := tx.Model(query).Updates(map[string]any{
			"status": in.Status, "response_text": in.ResponseText, "share_url": in.ShareURL, "screenshot_path": query.ScreenshotPath,
			"citations": citationJSON(in.Citations), "duration_ms": in.DurationMs, "result_mode": ResultModeNatural,
			"mentioned_brand": boolToInt8(mentioned), "mention_rank": rank, "completed_at": time.Now(),
			"failure_reason": in.ErrorCode, "error": in.ErrorMessage,
		}).Error; err != nil {
			return err
		}
		if err := tx.Model(lease).Update("status", leaseStatus).Error; err != nil {
			return err
		}
		total, terminal, _, err := NewRepository(tx).QueryTerminalStats(ctx, task.ID)
		if err != nil {
			return err
		}
		if total == 0 {
			return ErrDesktopLeaseLost
		}
		taskID, taskStatus = task.ID, task.Status
		if total == terminal {
			taskStatus = TaskStatusAnalyzing
			return tx.Model(task).Updates(map[string]any{"status": taskStatus, "stage": TaskStageAnalyzing, "progress": 92}).Error
		}
		return tx.Model(task).Update("progress", 10+terminal*80/total).Error
	})
	if err != nil {
		return "", err
	}
	if taskStatus == TaskStatusAnalyzing && s.desktopAnalysis != nil {
		s.desktopAnalysis(taskID)
	}
	return taskStatus, nil
}

func (s *Scheduler) startDesktopAnalysis(taskID int64) {
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		for !s.globalLim.tryAcquire() {
			select {
			case <-s.stop:
				return
			case <-time.After(time.Second):
			}
		}
		defer s.globalLim.release()
		s.runClaimedAnalysis(taskID)
	}()
}

func (s *Service) reclaimExpiredDesktopLeases(ctx context.Context) {
	var analyzeIDs []int64
	err := s.repo.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var expErr error
		analyzeIDs, expErr = expireDesktopLeases(ctx, tx, 0, time.Now())
		return expErr
	})
	if err != nil {
		if s.log != nil {
			s.log.Warn("metric desktop lease global reclaim failed", zap.Error(err))
		}
		return
	}
	for _, taskID := range analyzeIDs {
		if s.desktopAnalysis != nil {
			s.desktopAnalysis(taskID)
		}
	}
}

// reconcileStuckDesktopQueries converges pending desktop queries whose bound
// account was deleted/invalidated, whose platform rule was disabled/deleted,
// or whose tenant switched to platform-managed accounts so paid tasks never
// stall permanently before reaching analyzing.
func (s *Service) reconcileStuckDesktopQueries(ctx context.Context) {
	now := time.Now()
	var stuck []struct {
		ID            int64
		TaskID        int64
		TenantID      int64
		PlatformCode  string
		AccountID     int64
		RuleEnabled   *int8
		AccountOK     int8
		SourceChanged int8
	}
	err := s.repo.db.WithContext(ctx).Table("metric_queries AS q").
		Select(`q.id, q.task_id, q.tenant_id, q.platform_code, q.account_id,
			r.enabled AS rule_enabled,
			CASE WHEN a.id IS NOT NULL AND a.deleted_at IS NULL AND a.is_public_pool = 0 AND a.status IN ('healthy','unknown') THEN 1 ELSE 0 END AS account_ok,
			CASE WHEN org.id IS NULL OR org.deleted_at IS NOT NULL OR org.metric_enabled <> 1 OR org.metric_account_source = 'platform' THEN 1 ELSE 0 END AS source_changed`).
		Joins("JOIN metric_tasks AS t ON t.id = q.task_id AND t.tenant_id = q.tenant_id AND t.deleted_at IS NULL").
		Joins("LEFT JOIN organizations AS org ON org.id = q.tenant_id").
		Joins("LEFT JOIN metric_rules AS r ON r.platform_code = q.platform_code AND r.deleted_at IS NULL").
		Joins("LEFT JOIN platform_accounts AS a ON a.id = q.account_id AND a.tenant_id = q.tenant_id AND a.platform_code = q.platform_code").
		Where("t.execution_channel = ? AND t.status IN ? AND q.status = ? AND q.dispatch_owner = ''",
			ExecutionChannelDesktop, []string{TaskStatusQueued, TaskStatusRunning}, QueryStatusPending).
		Where("(r.enabled IS NULL OR r.enabled <> 1) OR (a.id IS NULL OR a.deleted_at IS NOT NULL OR a.is_public_pool <> 0 OR a.status NOT IN ('healthy','unknown')) OR (org.id IS NULL OR org.deleted_at IS NOT NULL OR org.metric_enabled <> 1 OR org.metric_account_source = 'platform')").
		Order("q.id ASC").Limit(50).Scan(&stuck).Error
	if err != nil {
		if s.log != nil {
			s.log.Warn("metric desktop stuck query scan failed", zap.Error(err))
		}
		return
	}
	for _, item := range stuck {
		var analyzeTaskID int64
		txErr := s.repo.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if item.SourceChanged == 1 {
				var ferr error
				analyzeTaskID, ferr = failDesktopQueryAndAdvanceTaskTx(ctx, tx, item.TaskID, item.TenantID, item.ID,
					QueryStatusPending, QueryStatusFailed, "account_source_changed", "企业账号模式已变更，存量本地监测任务已终止", now)
				return ferr
			}
			if item.RuleEnabled == nil || *item.RuleEnabled != 1 {
				var ferr error
				analyzeTaskID, ferr = failDesktopQueryAndAdvanceTaskTx(ctx, tx, item.TaskID, item.TenantID, item.ID,
					QueryStatusPending, QueryStatusFailed, "rule_disabled", "该 AI 平台规则已停用或删除", now)
				return ferr
			}
			if item.AccountOK == 0 {
				if replacement, _ := s.findUsableReplacementAccountTx(tx, item.TenantID, item.PlatformCode, item.AccountID); replacement != nil {
					return tx.Model(&Query{}).Where("id = ? AND status = ?", item.ID, QueryStatusPending).
						Update("account_id", replacement.ID).Error
				}
				var ferr error
				analyzeTaskID, ferr = failDesktopQueryAndAdvanceTaskTx(ctx, tx, item.TaskID, item.TenantID, item.ID,
					QueryStatusPending, QueryStatusFailed, "account_unavailable", "绑定的 AI 平台账号已删除或不可用", now)
				return ferr
			}
			return nil
		})
		if txErr != nil && s.log != nil {
			s.log.Warn("metric desktop stuck query reconcile failed", zap.Int64("query", item.ID), zap.Error(txErr))
		}
		if txErr == nil && analyzeTaskID > 0 && s.desktopAnalysis != nil {
			s.desktopAnalysis(analyzeTaskID)
		}
	}
}

// reconcileTerminalDesktopTasks catches any desktop task whose queries have all
// reached terminal states while the task itself remained queued/running.
func (s *Service) reconcileTerminalDesktopTasks(ctx context.Context) {
	now := time.Now()
	var taskIDs []int64
	err := s.repo.db.WithContext(ctx).Table("metric_tasks AS t").
		Where("t.deleted_at IS NULL AND t.execution_channel = ? AND t.status IN ?", ExecutionChannelDesktop, []string{TaskStatusQueued, TaskStatusRunning}).
		Where("EXISTS (SELECT 1 FROM metric_queries q WHERE q.task_id = t.id)").
		Where("NOT EXISTS (SELECT 1 FROM metric_queries q WHERE q.task_id = t.id AND q.status IN ?)", []string{QueryStatusPending, QueryStatusRunning}).
		Order("t.id ASC").Limit(20).Pluck("t.id", &taskIDs).Error
	if err != nil {
		if s.log != nil {
			s.log.Warn("metric desktop terminal task scan failed", zap.Error(err))
		}
		return
	}
	for _, taskID := range taskIDs {
		res := s.repo.db.WithContext(ctx).Model(&Task{}).
			Where("id = ? AND execution_channel = ? AND status IN ?", taskID, ExecutionChannelDesktop, []string{TaskStatusQueued, TaskStatusRunning}).
			Updates(map[string]any{"status": TaskStatusAnalyzing, "stage": TaskStageAnalyzing, "progress": 92, "updated_at": now})
		if res.Error != nil {
			if s.log != nil {
				s.log.Warn("metric desktop terminal task advance failed", zap.Int64("task", taskID), zap.Error(res.Error))
			}
			continue
		}
		if res.RowsAffected == 1 && s.desktopAnalysis != nil {
			s.desktopAnalysis(taskID)
		}
	}
}

func (s *Service) recoverDesktopAnalyses(ctx context.Context) {
	s.reclaimExpiredDesktopLeases(ctx)
	s.reconcileStuckDesktopQueries(ctx)
	s.reconcileTerminalDesktopTasks(ctx)
	cutoff := time.Now().Add(-metricZombieStaleAfter)
	var taskIDs []int64
	stale := func() *gorm.DB {
		return s.repo.db.WithContext(ctx).Model(&Task{}).Where("execution_channel = ? AND status = ? AND updated_at < ?", ExecutionChannelDesktop, TaskStatusAnalyzing, cutoff)
	}
	if err := stale().Order("updated_at").Limit(20).Pluck("id", &taskIDs).Error; err != nil {
		s.log.Warn("metric desktop analysis recovery scan failed", zap.Error(err))
		return
	}
	for _, taskID := range taskIDs {
		result := stale().Where("id = ?", taskID).Update("updated_at", time.Now())
		if result.Error != nil {
			s.log.Warn("metric desktop analysis recovery failed", zap.Int64("task", taskID), zap.Error(result.Error))
		} else if result.RowsAffected == 1 {
			s.desktopAnalysis(taskID)
		}
	}
}
