package selfmedia

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/yuanxujie/geo-system/internal/domain/article"
	platformaccount "github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
)

const (
	desktopDryRunExecutionTTL = 30 * time.Minute
	desktopDryRunEvidenceTTL  = 12 * time.Hour
	desktopDryRunPrepared     = "prepared"
	desktopDryRunPassed       = "passed"
	desktopDryRunFailed       = "failed"
	desktopDryRunCancelled    = "cancelled"
)

var ErrDesktopDryRunConflict = errors.New("desktop dry-run is invalid, expired, or conflicts with its snapshot")
var ErrDesktopDryRunInput = errors.New("desktop dry-run input is invalid")

// DesktopDryRun stores only non-secret evidence. Article text, cookies, account
// configuration, proxy details and asset references never enter this table.
type DesktopDryRun struct {
	ID                  string     `gorm:"type:char(36);primaryKey"`
	TenantID            int64      `gorm:"not null;index:idx_desktop_dry_run_target,priority:1"`
	AccountID           int64      `gorm:"not null;index:idx_desktop_dry_run_target,priority:2"`
	ArticleID           int64      `gorm:"not null;index:idx_desktop_dry_run_target,priority:3"`
	DeviceID            string     `gorm:"type:char(36);not null"`
	PlatformCode        string     `gorm:"size:40;not null;index:idx_desktop_dry_run_target,priority:4"`
	ClientVersion       string     `gorm:"size:40;not null"`
	DeclareAIGenerated  bool       `gorm:"not null"`
	SnapshotDigest      string     `gorm:"type:char(64);not null"`
	Status              string     `gorm:"size:16;not null"`
	PlatformPostID      string     `gorm:"size:16;not null;default:''"`
	OpenedEditor        bool       `gorm:"not null;default:0"`
	CheckpointRequested bool       `gorm:"not null;default:0"`
	ExpiresAt           time.Time  `gorm:"not null"`
	CompletedAt         *time.Time `gorm:"index:idx_desktop_dry_run_target,priority:5"`
	CreatedAt           time.Time  `gorm:"not null"`
}

func (DesktopDryRun) TableName() string { return "desktop_publish_dry_runs" }

type DesktopDryRunPrepareInput struct {
	TenantID           int64
	DeviceID           string
	ClientVersion      string
	AccountID          int64
	ArticleID          int64
	DeclareAIGenerated bool
}

type DesktopDryRunPrepareResult struct {
	RunID          string              `json:"run_id"`
	ExpiresAt      time.Time           `json:"expires_at"`
	SnapshotDigest string              `json:"snapshot_digest"`
	Task           *DesktopPublishTask `json:"task"`
}

type DesktopDryRunCompleteInput struct {
	Status              string `json:"status"`
	PlatformPostID      string `json:"platform_post_id"`
	OpenedEditor        bool   `json:"opened_editor"`
	CheckpointRequested bool   `json:"checkpoint_requested"`
}

type DesktopDryRunCompleteResult struct {
	Status      string     `json:"status"`
	CompletedAt *time.Time `json:"completed_at,omitempty"`
}

// desktopPublishInputDigest is independent of record/attempt identity. The
// existing desktopTaskSnapshotDigest remains bound to the final-submit token.
func desktopPublishInputDigest(task *DesktopPublishTask, credentialVersion uint64, bundleSchemaVersion int, subjectHash string) (string, error) {
	snapshot := struct {
		PlatformCode        string             `json:"platform_code"`
		Article             DesktopTaskArticle `json:"article"`
		AccountID           int64              `json:"account_id"`
		DeclareAI           bool               `json:"declare_ai"`
		CredentialVersion   uint64             `json:"credential_version"`
		BundleSchemaVersion int                `json:"bundle_schema_version"`
		PlatformSubjectHash string             `json:"platform_subject_hash"`
		PublicConfig        map[string]string  `json:"public_config"`
		SensitiveConfig     map[string]string  `json:"sensitive_config"`
		Assets              []DesktopTaskAsset `json:"assets"`
	}{
		PlatformCode: task.PlatformCode, Article: task.Article, AccountID: task.Account.ID,
		DeclareAI: task.DeclareAIGenerated, CredentialVersion: credentialVersion,
		BundleSchemaVersion: bundleSchemaVersion, PlatformSubjectHash: strings.TrimSpace(subjectHash),
		PublicConfig: task.Account.ExtraConfig, SensitiveConfig: task.Account.SensitiveConfig, Assets: task.Assets,
	}
	raw, err := json.Marshal(snapshot)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// desktopDryRunTask builds the same content/account/asset inputs as a formal
// desktop task without creating a publish record or a final-submit challenge.
func (s *Service) desktopDryRunTask(ctx context.Context, tenantID, accountID, articleID int64, platformCode string, declareAI bool) (*DesktopPublishTask, string, error) {
	if s == nil || s.db == nil || s.accounts == nil || s.articles == nil {
		return nil, "", errors.New("desktop dry-run dependencies unavailable")
	}
	acc, bundle, err := s.accounts.GetWithCookiesForPublish(tenantID, accountID)
	if err != nil {
		return nil, "", fmt.Errorf("账号不可用: %w", err)
	}
	if acc.Status == platformaccount.StatusExpired || acc.Status == platformaccount.StatusBanned || acc.PlatformCode != platformCode {
		return nil, "", ErrDesktopDryRunInput
	}
	spec, ok := Get(acc.PlatformCode)
	if !ok || !spec.CanLogin() || !spec.SafeDryRun || !DesktopPublishSupported(acc.PlatformCode) {
		return nil, "", ErrDesktopDryRunInput
	}
	accountPayload, err := s.desktopTaskAccount(tenantID, acc, bundle)
	if err != nil {
		return nil, "", err
	}
	publishConfig := mergeAccountPublishConfig(accountPayload.ExtraConfig, accountPayload.SensitiveConfig)
	if reasons := spec.ValidateAccountConfig(publishConfig); len(reasons) > 0 {
		return nil, "", fmt.Errorf("%w: %s", ErrDesktopDryRunInput, strings.Join(reasons, ";"))
	}
	art, err := s.articles.Get(tenantID, articleID)
	if err != nil {
		return nil, "", fmt.Errorf("文章不可用: %w", err)
	}
	if art.Status != article.StatusApproved && art.Status != article.StatusPublished {
		return nil, "", ErrDesktopDryRunInput
	}
	content := articleContent(art)
	if hasUnresolvedInlinePlaceholder(content, art.ContentMD) {
		return nil, "", ErrDesktopDryRunInput
	}
	if reasons := spec.ValidateForAccount(strings.TrimSpace(art.Title), content, strings.TrimSpace(art.CoverURL), len(extractImageURLs(content)) > 0,
		publishConfig); len(reasons) > 0 {
		return nil, "", fmt.Errorf("%w: %s", ErrDesktopDryRunInput, strings.Join(reasons, ";"))
	}
	assets := desktopTaskAssets(art.CoverURL, content)
	task := &DesktopPublishTask{
		PlatformCode: platformCode, FinalSubmitMode: DesktopFinalSubmitManual, DeclareAIGenerated: declareAI,
		Article: DesktopTaskArticle{ID: art.ID, Title: strings.TrimSpace(art.Title), Content: content,
			Summary: strings.TrimSpace(art.Summary), CoverURL: strings.TrimSpace(art.CoverURL), Keywords: keywordsOf(art)},
		Account: accountPayload,
		Assets:  assets, MaxAssetBytes: desktopAssetMaxBytes, MaxTotalAssetBytes: DesktopAssetTotalMax,
	}
	digest, err := desktopPublishInputDigest(task, acc.CredentialVersion, acc.BundleSchemaVersion, acc.PlatformSubjectHash)
	return task, digest, err
}

func (s *Service) PrepareDesktopDryRun(ctx context.Context, in DesktopDryRunPrepareInput) (*DesktopDryRunPrepareResult, error) {
	if in.TenantID <= 0 || in.AccountID <= 0 || in.ArticleID <= 0 || strings.TrimSpace(in.DeviceID) == "" ||
		!DesktopRevisionAtLeast(in.ClientVersion, minDesktopAcceptanceRevision) {
		return nil, ErrDesktopDryRunInput
	}
	if s.tenants == nil {
		return nil, errors.New("desktop certification guard unavailable")
	}
	if err := s.tenants.EnsureCertVerified(in.TenantID); err != nil {
		return nil, err
	}
	acc, err := s.accounts.GetForPublish(in.TenantID, in.AccountID)
	if err != nil {
		return nil, err
	}
	if !DesktopPublishSupported(acc.PlatformCode) {
		return nil, ErrDesktopDryRunInput
	}
	// Untouched pending records may refresh expired evidence. A failed CSDN
	// record requires separate audited pre-submit review before another run.
	if err := desktopDryRunRecordSafe(s.db.WithContext(ctx), in.TenantID, in.AccountID,
		in.ArticleID, acc.PlatformCode, in.DeclareAIGenerated, false); err != nil {
		return nil, err
	}
	var attempts int64
	if err := s.db.WithContext(ctx).Model(&acceptancePublishAttempt{}).
		Where("tenant_id = ? AND account_id = ? AND article_id = ?", in.TenantID, in.AccountID, in.ArticleID).
		Count(&attempts).Error; err != nil {
		return nil, err
	}
	if attempts > 0 {
		return nil, ErrDesktopDryRunConflict
	}
	probeRecord := publish.Record{TenantID: in.TenantID, AccountID: in.AccountID,
		ArticleID: in.ArticleID, PlatformCode: acc.PlatformCode}
	ambiguous, err := hasAmbiguousPlatformSubmit(s.db.WithContext(ctx), probeRecord)
	if err != nil {
		return nil, err
	}
	if ambiguous {
		return nil, ErrDesktopDryRunConflict
	}
	conflict, _, err := s.dedupConflict(s.dedupModeForTenant(in.TenantID), in.TenantID, in.ArticleID, in.AccountID, acc.PlatformCode)
	if err != nil {
		return nil, err
	}
	if conflict {
		return nil, ErrDesktopDryRunConflict
	}
	task, digest, err := s.desktopDryRunTask(ctx, in.TenantID, in.AccountID, in.ArticleID, acc.PlatformCode, in.DeclareAIGenerated)
	if err != nil {
		return nil, err
	}
	runID, err := desktopUUID()
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	run := DesktopDryRun{ID: runID, TenantID: in.TenantID, AccountID: in.AccountID, ArticleID: in.ArticleID,
		DeviceID: in.DeviceID, PlatformCode: acc.PlatformCode, ClientVersion: in.ClientVersion,
		DeclareAIGenerated: in.DeclareAIGenerated, SnapshotDigest: digest, Status: desktopDryRunPrepared,
		ExpiresAt: now.Add(desktopDryRunExecutionTTL), CreatedAt: now}
	if err := s.db.WithContext(ctx).Create(&run).Error; err != nil {
		return nil, err
	}
	task.AttemptID = runID
	return &DesktopDryRunPrepareResult{RunID: runID, ExpiresAt: run.ExpiresAt, SnapshotDigest: digest, Task: task}, nil
}

func (s *Service) DesktopDryRunAsset(ctx context.Context, tenantID int64, deviceID, runID, assetID string) (*DesktopAsset, error) {
	run, err := s.desktopDryRunForDevice(ctx, tenantID, deviceID, runID)
	if err != nil || run.Status != desktopDryRunPrepared || !time.Now().Before(run.ExpiresAt) {
		return nil, ErrDesktopDryRunConflict
	}
	task, digest, err := s.desktopDryRunTask(ctx, run.TenantID, run.AccountID, run.ArticleID, run.PlatformCode, run.DeclareAIGenerated)
	if err != nil || digest != run.SnapshotDigest {
		return nil, ErrDesktopDryRunConflict
	}
	for _, asset := range task.Assets {
		if asset.ID == assetID {
			data, contentType, err := s.readDesktopAsset(ctx, asset.SourceRef)
			if err != nil {
				return nil, err
			}
			sum := sha256.Sum256(data)
			return &DesktopAsset{Name: assetID, ContentType: contentType, SHA256: hex.EncodeToString(sum[:]), Data: data}, nil
		}
	}
	return nil, ErrNotFound
}

func (s *Service) desktopDryRunForDevice(ctx context.Context, tenantID int64, deviceID, runID string) (DesktopDryRun, error) {
	var run DesktopDryRun
	if err := s.db.WithContext(ctx).Where("id = ? AND tenant_id = ? AND device_id = ?", runID, tenantID, deviceID).First(&run).Error; err != nil {
		return DesktopDryRun{}, ErrDesktopDryRunConflict
	}
	return run, nil
}

func (s *Service) CompleteDesktopDryRun(ctx context.Context, tenantID int64, deviceID, runID string, in DesktopDryRunCompleteInput) (*DesktopDryRunCompleteResult, error) {
	if in.Status != desktopDryRunPassed && in.Status != desktopDryRunFailed && in.Status != desktopDryRunCancelled {
		return nil, ErrDesktopDryRunInput
	}
	if strings.TrimSpace(in.PlatformPostID) != in.PlatformPostID || (in.PlatformPostID != "" && in.PlatformPostID != "dry-run") ||
		(in.Status == desktopDryRunPassed && (in.PlatformPostID != "dry-run" || !in.OpenedEditor || in.CheckpointRequested)) {
		return nil, ErrDesktopDryRunInput
	}
	now := time.Now().UTC()
	var result DesktopDryRunCompleteResult
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var run DesktopDryRun
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND tenant_id = ? AND device_id = ?", runID, tenantID, deviceID).First(&run).Error; err != nil {
			return ErrDesktopDryRunConflict
		}
		if run.Status != desktopDryRunPrepared {
			if run.Status == in.Status && run.PlatformPostID == in.PlatformPostID && run.OpenedEditor == in.OpenedEditor && run.CheckpointRequested == in.CheckpointRequested {
				result = DesktopDryRunCompleteResult{Status: run.Status, CompletedAt: run.CompletedAt}
				return nil
			}
			return ErrDesktopDryRunConflict
		}
		if !now.Before(run.ExpiresAt) {
			return ErrDesktopDryRunConflict
		}
		if in.Status == desktopDryRunPassed {
			if err := desktopDryRunRecordSafe(tx, run.TenantID, run.AccountID, run.ArticleID,
				run.PlatformCode, run.DeclareAIGenerated, true); err != nil {
				return err
			}
			_, digest, err := s.desktopDryRunTask(ctx, run.TenantID, run.AccountID, run.ArticleID, run.PlatformCode, run.DeclareAIGenerated)
			if err != nil || digest != run.SnapshotDigest {
				return ErrDesktopDryRunConflict
			}
		}
		updates := map[string]any{"status": in.Status, "platform_post_id": in.PlatformPostID,
			"opened_editor": in.OpenedEditor, "checkpoint_requested": in.CheckpointRequested, "completed_at": now}
		updated := tx.Model(&DesktopDryRun{}).Where("id = ? AND status = ?", run.ID, desktopDryRunPrepared).Updates(updates)
		if updated.Error != nil {
			return updated.Error
		}
		if updated.RowsAffected != 1 {
			return ErrDesktopDryRunConflict
		}
		result = DesktopDryRunCompleteResult{Status: in.Status, CompletedAt: &now}
		return nil
	})
	return &result, err
}

// desktopDryRunRecordSafe permits one untouched pending record or one failed
// CSDN record with a durable administrator review. Completion locks the record
// and rechecks its event history before accepting evidence.
func desktopDryRunRecordSafe(db *gorm.DB, tenantID, accountID, articleID int64, platformCode string, declareAI, lock bool) error {
	query := db.Model(&publish.Record{}).
		Where("tenant_id = ? AND account_id = ? AND article_id = ?", tenantID, accountID, articleID).
		Limit(2)
	if lock {
		query = query.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var records []publish.Record
	if err := query.Find(&records).Error; err != nil {
		return err
	}
	if len(records) == 0 {
		return nil
	}
	if len(records) != 1 {
		return ErrDesktopDryRunConflict
	}
	rec := records[0]
	if rec.PlatformCode != platformCode || rec.DeclareAIGenerated != declareAI ||
		rec.ExecutionChannel != publish.ExecutionDesktop {
		return ErrDesktopDryRunConflict
	}
	if rec.Status == publish.StatusFailed {
		return desktopReviewedDryRunSafe(db, rec)
	}
	if rec.Status != publish.StatusPending ||
		rec.AttemptID != "" || rec.ManualAttemptNo != 0 || rec.EventSequence != 0 ||
		rec.DeviceID != "" || rec.CurrentAgent != "" || rec.ProgressPercent != 0 ||
		rec.LastHeartbeatAt != nil || rec.ManualInterventionAt != nil ||
		rec.FinalSubmitStartedAt != nil || rec.PublishedAt != nil ||
		rec.PlatformPostID != "" || rec.PublishedURL != "" {
		return ErrDesktopDryRunConflict
	}
	for _, model := range []any{&DesktopPublishLease{}, &DesktopPublishEvent{}} {
		var count int64
		if err := db.Model(model).Where("record_id = ?", rec.ID).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return ErrDesktopDryRunConflict
		}
	}
	return nil
}

func (s *Service) requireDesktopDryRunEvidence(rec publish.Record, admission rolloutAdmission, now time.Time, clientVersion string) (rolloutAdmission, error) {
	if !admission.Allowed {
		return admission, nil
	}
	if !DesktopRevisionAtLeast(clientVersion, minDesktopAcceptanceRevision) {
		admission.Allowed, admission.Canary = false, false
		admission.Reason = "桌面客户端版本低于安全验收要求"
		return admission, nil
	}
	var evidence DesktopDryRun
	err := s.db.Where("tenant_id = ? AND account_id = ? AND article_id = ? AND platform_code = ? AND declare_ai_generated = ? AND status = ?",
		rec.TenantID, rec.AccountID, rec.ArticleID, rec.PlatformCode, rec.DeclareAIGenerated, desktopDryRunPassed).
		Order("completed_at DESC").First(&evidence).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		admission.Allowed, admission.Canary = false, false
		admission.Reason = "目标账号和文章缺少桌面 dry-run 通过证据"
		return admission, nil
	}
	if err != nil {
		return rolloutAdmission{}, err
	}
	_, digest, digestErr := s.desktopDryRunTask(context.Background(), rec.TenantID, rec.AccountID, rec.ArticleID, rec.PlatformCode, rec.DeclareAIGenerated)
	if digestErr != nil || !desktopDryRunEvidenceMatches(evidence, clientVersion, digest, now) {
		admission.Allowed, admission.Canary = false, false
		admission.Reason = "桌面 dry-run 证据过期，或文章、账号凭据与配置已变化"
	}
	return admission, nil
}

func desktopDryRunEvidenceMatches(evidence DesktopDryRun, clientVersion, digest string, now time.Time) bool {
	return evidence.Status == desktopDryRunPassed && evidence.PlatformPostID == "dry-run" &&
		evidence.OpenedEditor && !evidence.CheckpointRequested && evidence.CompletedAt != nil &&
		!evidence.CompletedAt.After(now) && !evidence.CompletedAt.Before(now.Add(-desktopDryRunEvidenceTTL)) &&
		DesktopRevisionAtLeast(clientVersion, evidence.ClientVersion) && digest != "" && digest == evidence.SnapshotDigest
}
