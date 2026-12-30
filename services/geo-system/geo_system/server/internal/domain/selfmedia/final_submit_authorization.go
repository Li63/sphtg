package selfmedia

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/yuanxujie/geo-system/internal/domain/article"
	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
	"github.com/yuanxujie/geo-system/internal/domain/systemsettings"
)

var errFinalSubmitAuthorizationExpired = fmt.Errorf(
	"%w: 最终提交授权已失效，任务已在点击发布前停止",
	platform.ErrContentRejected,
)

type finalSubmitAuthorizationSnapshot struct {
	OnlineGlobalGranted bool
	OnlineGlobalEnabled bool
	Config              rolloutPlatformConfig
	Configured          bool
	State               rolloutPlatformState
	ProbeTarget         safeProbeTarget
	ProbeOutcome        safeProbeOutcome
	ProbeFound          bool
	CurrentProbeTarget  safeProbeTarget
	CurrentRecordDigest string
	CheckpointDigest    string
	ProbeBootAt         time.Time
	ProbeFailure        bool
	Now                 time.Time
	ProbeMaxAge         time.Duration
}

func validateFinalSubmitAuthorization(rec publish.Record, snap finalSubmitAuthorizationSnapshot) error {
	if !validPublishEvidenceDigest(snap.CheckpointDigest) ||
		!validPublishEvidenceDigest(snap.CurrentRecordDigest) ||
		!strings.EqualFold(strings.TrimSpace(snap.CheckpointDigest), strings.TrimSpace(snap.CurrentRecordDigest)) {
		return errFinalSubmitAuthorizationExpired
	}
	if snap.ProbeFailure || (snap.ProbeFound && snap.ProbeOutcome.Status == "failed") {
		return errFinalSubmitAuthorizationExpired
	}
	if snap.OnlineGlobalGranted {
		if rec.ExecutionChannel != publish.ExecutionOnline || !snap.OnlineGlobalEnabled {
			return errFinalSubmitAuthorizationExpired
		}
		return nil
	}
	admission := evaluateRolloutAdmission(rec, snap.Config, snap.Configured, snap.State, snap.Now)
	if !admission.Allowed {
		return errFinalSubmitAuthorizationExpired
	}
	if snap.Config.Phase == rolloutPhaseManualOpen {
		// Human review replaces only the preflight dry-run/canary prerequisites.
		// A known failed probe still vetoes submission, and the immutable
		// checkpoint snapshot remains mandatory before the one final click.
		if snap.ProbeFound && snap.ProbeOutcome.Status == "failed" {
			return errFinalSubmitAuthorizationExpired
		}
		return nil
	}
	admission = applySafeProbePrerequisite(
		admission, snap.CurrentProbeTarget, snap.ProbeOutcome, snap.ProbeFound,
		safeProbeTargetMatches(snap.ProbeTarget, snap.CurrentProbeTarget), snap.Now, snap.ProbeMaxAge,
	)
	if !admission.Allowed || (!snap.ProbeBootAt.IsZero() && snap.ProbeOutcome.CheckedAt.Before(snap.ProbeBootAt)) {
		return errFinalSubmitAuthorizationExpired
	}
	if admission.Canary && (!safeProbeTargetMatches(snap.CurrentProbeTarget, safeProbeTarget{
		TenantID: rec.TenantID, AccountID: rec.AccountID, ArticleID: rec.ArticleID,
		DeclareAI: rec.DeclareAIGenerated,
	}) || !strings.EqualFold(strings.TrimSpace(snap.CheckpointDigest), strings.TrimSpace(snap.CurrentProbeTarget.SnapshotDigest))) {
		return errFinalSubmitAuthorizationExpired
	}
	return nil
}

func (s *Service) revalidateFinalSubmitAuthorizationTx(
	tx *gorm.DB,
	rec publish.Record,
	checkpointDigest string,
	onlineGlobalGranted bool,
	now time.Time,
) error {
	keys := []string{keyOnlineRolloutOpenAll, keyRolloutGateConfig, keyRolloutGateState, keySafeProbeState, keySafeProbeTargets}
	var rows []systemsettings.Setting
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("category = ? AND setting_key IN ?", settingsCategory, keys).
		Order("setting_key ASC").Find(&rows).Error; err != nil {
		return fmt.Errorf("%w: 无法锁定发布门禁", errFinalSubmitAuthorizationExpired)
	}
	values := make(map[string]string, len(rows))
	for _, row := range rows {
		values[row.SettingKey] = row.SettingValue
	}
	onlineGlobalEnabled, err := decodeOnlineRolloutOpenAll(values[keyOnlineRolloutOpenAll])
	if err != nil || (onlineGlobalGranted && !onlineGlobalEnabled) {
		return errFinalSubmitAuthorizationExpired
	}

	var cfg rolloutPlatformConfig
	var configured bool
	states := map[string]rolloutPlatformState{}
	if !onlineGlobalGranted {
		configs, decodeErr := decodeRolloutGateConfig(values[keyRolloutGateConfig])
		if decodeErr != nil {
			return fmt.Errorf("%w: 灰度配置无效", errFinalSubmitAuthorizationExpired)
		}
		cfg, configured = configs[rec.PlatformCode]
		if strings.TrimSpace(values[keyRolloutGateState]) != "" {
			states, err = decodeRolloutGateState(values[keyRolloutGateState])
		}
		if err != nil {
			return fmt.Errorf("%w: 灰度状态无效", errFinalSubmitAuthorizationExpired)
		}
	}
	targets, err := decodeSafeProbeTargets(values[keySafeProbeTargets])
	if err != nil {
		return fmt.Errorf("%w: 安全探针配置无效", errFinalSubmitAuthorizationExpired)
	}
	target, targetConfigured := targets[rec.PlatformCode]
	manualOpen := configured && cfg.Phase == rolloutPhaseManualOpen
	if !targetConfigured && !manualOpen && !onlineGlobalGranted {
		return errFinalSubmitAuthorizationExpired
	}
	probeStates := map[string]safeProbeOutcome{}
	if strings.TrimSpace(values[keySafeProbeState]) == "" || json.Unmarshal([]byte(values[keySafeProbeState]), &probeStates) != nil {
		return fmt.Errorf("%w: 安全探针状态无效", errFinalSubmitAuthorizationExpired)
	}
	probeOutcome, probeFound := probeStates[rec.PlatformCode]
	if probeFound && probeOutcome.Status != "passed" && probeOutcome.Status != "failed" {
		return fmt.Errorf("%w: 安全探针结果无效", errFinalSubmitAuthorizationExpired)
	}

	// Resolve the probe target first for a stable global lock order: settings,
	// probe account/article, publishing account/article, then publish record.
	var currentProbeTarget safeProbeTarget
	if targetConfigured && !onlineGlobalGranted {
		currentProbeTarget, err = s.currentSafeProbeTargetForPersistenceTx(tx, rec.PlatformCode)
		if err != nil {
			return fmt.Errorf("%w: 安全探针快照已变化", errFinalSubmitAuthorizationExpired)
		}
	}
	currentRecordDigest, err := s.currentPublishEvidenceDigestTx(tx, rec)
	if err != nil {
		return fmt.Errorf("%w: 发布内容或账号已变化", errFinalSubmitAuthorizationExpired)
	}
	_, probeFailedInMemory := s.safeProbeFailureOverride(rec.PlatformCode)
	return validateFinalSubmitAuthorization(rec, finalSubmitAuthorizationSnapshot{
		OnlineGlobalGranted: onlineGlobalGranted, OnlineGlobalEnabled: onlineGlobalEnabled,
		Config: cfg, Configured: configured, State: states[rec.PlatformCode],
		ProbeTarget: target, ProbeOutcome: probeOutcome, ProbeFound: probeFound,
		CurrentProbeTarget: currentProbeTarget, CurrentRecordDigest: currentRecordDigest,
		CheckpointDigest: checkpointDigest, ProbeBootAt: s.safeProbeBootAt,
		ProbeFailure: probeFailedInMemory, Now: now, ProbeMaxAge: 2 * s.safeProbeInterval(),
	})
}

func (s *Service) currentPublishEvidenceDigestTx(tx *gorm.DB, rec publish.Record) (string, error) {
	spec, ok := Get(rec.PlatformCode)
	if !ok || rec.TenantID <= 0 || rec.AccountID <= 0 || rec.ArticleID <= 0 {
		return "", ErrPlatformDisabled
	}
	var account platformaccount.Account
	accountQuery := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", rec.AccountID)
	if rec.TenantID == 0 {
		accountQuery = accountQuery.Where("tenant_id = 0 AND is_public_pool = 1")
	} else {
		accountQuery = accountQuery.Where("tenant_id = ? OR (tenant_id = 0 AND is_public_pool = 1)", rec.TenantID)
	}
	if err := accountQuery.First(&account).Error; err != nil {
		return "", err
	}
	if account.PlatformCode != rec.PlatformCode {
		return "", errors.New("publish account platform mismatch")
	}
	var art article.Article
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("tenant_id = ? AND id = ?", rec.TenantID, rec.ArticleID).First(&art).Error; err != nil {
		return "", err
	}
	publicConfig, sensitiveConfig, err := s.accountPublishConfig(&account)
	if err != nil {
		return "", err
	}
	content, _ := prepareTablesForPlatform(articleContent(&art), spec.TableMode)
	return publishEvidenceDigest(spec, &account, &art, content, publicConfig, sensitiveConfig, rec.DeclareAIGenerated)
}
