package selfmedia

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/yuanxujie/geo-system/internal/domain/publish"
	"github.com/yuanxujie/geo-system/internal/domain/systemsettings"
)

const rolloutObservationPeriod = 24 * time.Hour

const (
	rolloutPhaseDisabled   = "disabled"
	rolloutPhaseCanary     = "canary"
	rolloutPhaseOpen       = "open"
	rolloutPhaseManualOpen = "manual_open"

	rolloutStateObserving = "observing"
	rolloutStateFailed    = "failed"
)

// rolloutPlatformConfig keeps canary permission bound to one durable record
// and account. The separate online-only global switch is explicit and defaults
// to off; this per-platform configuration has no implicit wildcard.
type rolloutPlatformConfig struct {
	Phase           string `json:"phase"`
	CanaryAccountID int64  `json:"canary_account_id,omitempty"`
	CanaryRecordID  int64  `json:"canary_record_id,omitempty"`
	// ManualReview explicitly permits post-publication human review without a
	// safe dry-run; format checks, deduplication and checkpoints still apply.
	ManualReview bool `json:"manual_review,omitempty"`
	// ApprovedAt is mandatory for open and must be written after the 24-hour
	// observation boundary.  Do not infer approval from the setting row's
	// updated_at: an admin "save all" or metadata refresh can touch that row
	// without representing a deliberate rollout decision.
	ApprovedAt time.Time `json:"approved_at,omitempty"`
}

// rolloutPlatformState is maintained by the worker after the explicitly
// permitted canary returns. A successful canary starts, rather than completes,
// the observation period. Expanding to open additionally requires an operator
// to change the configured phase after the full period has elapsed.
type rolloutPlatformState struct {
	Status               string    `json:"status"`
	CanaryAccountID      int64     `json:"canary_account_id"`
	CanaryRecordID       int64     `json:"canary_record_id"`
	ObservationStartedAt time.Time `json:"observation_started_at,omitempty"`
	UpdatedAt            time.Time `json:"updated_at"`
	ErrorCode            string    `json:"error_code,omitempty"`
}

type rolloutAdmission struct {
	Allowed      bool
	Canary       bool
	OnlineGlobal bool
	Reason       string
	Config       rolloutPlatformConfig
}

func rolloutGateKeysForChannel(channel string) (string, string) {
	if channel == publish.ExecutionDesktop {
		return keyDesktopRolloutGateConfig, keyDesktopRolloutGateState
	}
	return keyRolloutGateConfig, keyRolloutGateState
}

func decodeOnlineRolloutOpenAll(raw string) (bool, error) {
	switch strings.TrimSpace(raw) {
	case "", "false":
		return false, nil
	case "true":
		return true, nil
	default:
		return false, errors.New("invalid online rollout switch")
	}
}

func (s *Service) onlineRolloutOpenAll() (bool, error) {
	raw, _, err := s.rolloutSettingValue(keyOnlineRolloutOpenAll)
	if err != nil {
		return false, err
	}
	return decodeOnlineRolloutOpenAll(raw)
}

// The claim and final checkpoint lock the same row as an operator's setting
// update, so a revocation cannot race through either durable transition.
func onlineRolloutOpenAllTx(tx *gorm.DB) (bool, error) {
	var row systemsettings.Setting
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("category = ? AND setting_key = ?", settingsCategory, keyOnlineRolloutOpenAll).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return decodeOnlineRolloutOpenAll(row.SettingValue)
}

func decodeRolloutGateConfig(raw string) (map[string]rolloutPlatformConfig, error) {
	configs := map[string]rolloutPlatformConfig{}
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&configs); err != nil {
		return nil, err
	}
	if err := requireJSONEOF(dec); err != nil {
		return nil, err
	}
	for code, cfg := range configs {
		if _, ok := Get(code); !ok {
			return nil, fmt.Errorf("unknown rollout platform %q", code)
		}
		switch cfg.Phase {
		case rolloutPhaseDisabled:
			// A disabled entry may retain old canary IDs without granting access.
		case rolloutPhaseCanary, rolloutPhaseOpen:
			if cfg.ManualReview {
				return nil, fmt.Errorf("platform %s cannot combine manual review with canary/open", code)
			}
			if cfg.CanaryAccountID <= 0 || cfg.CanaryRecordID <= 0 {
				return nil, fmt.Errorf("platform %s requires one canary account and record", code)
			}
			if cfg.Phase == rolloutPhaseOpen && cfg.ApprovedAt.IsZero() {
				return nil, fmt.Errorf("platform %s open phase requires approved_at", code)
			}
		case rolloutPhaseManualOpen:
			if !cfg.ManualReview || cfg.ApprovedAt.IsZero() || cfg.CanaryAccountID != 0 || cfg.CanaryRecordID != 0 {
				return nil, fmt.Errorf("platform %s requires explicit manual review approval without canary IDs", code)
			}
		default:
			return nil, fmt.Errorf("platform %s has invalid rollout phase", code)
		}
	}
	return configs, nil
}

func decodeRolloutGateState(raw string) (map[string]rolloutPlatformState, error) {
	states := map[string]rolloutPlatformState{}
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&states); err != nil {
		return nil, err
	}
	if err := requireJSONEOF(dec); err != nil {
		return nil, err
	}
	for code, state := range states {
		if _, ok := Get(code); !ok {
			return nil, fmt.Errorf("unknown rollout state platform %q", code)
		}
		if state.Status != rolloutStateObserving && state.Status != rolloutStateFailed {
			return nil, fmt.Errorf("platform %s has invalid rollout state", code)
		}
		if state.CanaryAccountID <= 0 || state.CanaryRecordID <= 0 || state.UpdatedAt.IsZero() {
			return nil, fmt.Errorf("platform %s has incomplete rollout state", code)
		}
		if state.Status == rolloutStateObserving && state.ObservationStartedAt.IsZero() {
			return nil, fmt.Errorf("platform %s has no observation start", code)
		}
	}
	return states, nil
}

func requireJSONEOF(dec *json.Decoder) error {
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("multiple JSON values are not allowed")
		}
		return err
	}
	return nil
}

func evaluateRolloutAdmission(rec publish.Record, cfg rolloutPlatformConfig, configured bool, state rolloutPlatformState, now time.Time) rolloutAdmission {
	deny := func(reason string) rolloutAdmission {
		return rolloutAdmission{Reason: reason, Config: cfg}
	}
	if !configured || cfg.Phase == rolloutPhaseDisabled {
		return deny("真实发布灰度门禁关闭，任务保持排队")
	}
	if cfg.Phase == rolloutPhaseManualOpen {
		if rec.ExecutionChannel != publish.ExecutionOnline {
			return deny("平台人工验收仅允许线上发布，桌面任务保持排队")
		}
		if !cfg.ManualReview || cfg.ApprovedAt.IsZero() || cfg.ApprovedAt.After(now) ||
			cfg.CanaryAccountID != 0 || cfg.CanaryRecordID != 0 || state.Status == rolloutStateFailed {
			return deny("人工验收放行配置无效或平台灰度已失败，任务保持排队")
		}
		return rolloutAdmission{Allowed: true, Config: cfg}
	}
	if cfg.CanaryAccountID <= 0 || cfg.CanaryRecordID <= 0 {
		return deny("真实发布灰度配置不完整，任务保持排队")
	}
	if cfg.Phase == rolloutPhaseCanary {
		if rec.AccountID != cfg.CanaryAccountID || rec.ID != cfg.CanaryRecordID {
			return deny("平台处于单账号单记录灰度，当前任务未获许可")
		}
		return rolloutAdmission{Allowed: true, Canary: true, Config: cfg}
	}
	if cfg.Phase != rolloutPhaseOpen {
		return deny("真实发布灰度阶段无效，任务保持排队")
	}
	if state.Status == rolloutStateFailed {
		return deny("平台灰度记录失败，禁止扩大真实发布")
	}
	if state.Status != rolloutStateObserving || state.CanaryAccountID != cfg.CanaryAccountID || state.CanaryRecordID != cfg.CanaryRecordID || state.ObservationStartedAt.IsZero() {
		return deny("平台缺少匹配的灰度成功记录，禁止扩大真实发布")
	}
	if now.Before(state.ObservationStartedAt.Add(rolloutObservationPeriod)) {
		return deny("平台灰度观察未满24小时，任务保持排队")
	}
	// Do not allow an operator to pre-arm `open` before observation begins and
	// have it fan out automatically when the clock expires. The config itself
	// must carry an explicit approval timestamp at or after the completed
	// observation boundary.
	if cfg.ApprovedAt.Before(state.ObservationStartedAt.Add(rolloutObservationPeriod)) || cfg.ApprovedAt.After(now) {
		return deny("平台观察期已满，但尚未在观察后显式批准扩大发布")
	}
	return rolloutAdmission{Allowed: true, Config: cfg}
}

// rolloutGateAdmission reads the raw database rows rather than a typed setting
// fallback. Missing rows mean no grant; malformed rows return an error so the
// caller can fail closed instead of silently accepting a default.
func (s *Service) rolloutGateAdmission(rec publish.Record, now time.Time) (rolloutAdmission, error) {
	if s == nil || s.db == nil {
		return rolloutAdmission{}, errors.New("rollout gate database unavailable")
	}
	if rec.ExecutionChannel == publish.ExecutionOnline {
		openAll, err := s.onlineRolloutOpenAll()
		if err != nil {
			return rolloutAdmission{}, err
		}
		if openAll {
			outcome, found, err := s.safeProbeOutcomeForPlatform(rec.PlatformCode)
			if err != nil {
				return rolloutAdmission{}, err
			}
			_, failedInMemory := s.safeProbeFailureOverride(rec.PlatformCode)
			if failedInMemory || (found && outcome.Status == "failed") {
				return rolloutAdmission{Reason: "平台安全探针已失败，任务保持排队"}, nil
			}
			return rolloutAdmission{Allowed: true, OnlineGlobal: true}, nil
		}
	}
	configKey, stateKey := rolloutGateKeysForChannel(rec.ExecutionChannel)
	configRaw, _, err := s.rolloutSettingValue(configKey)
	if err != nil {
		return rolloutAdmission{}, err
	}
	if strings.TrimSpace(configRaw) == "" {
		return evaluateRolloutAdmission(rec, rolloutPlatformConfig{}, false, rolloutPlatformState{}, now), nil
	}
	configs, err := decodeRolloutGateConfig(configRaw)
	if err != nil {
		return rolloutAdmission{}, fmt.Errorf("decode rollout config: %w", err)
	}
	cfg, configured := configs[rec.PlatformCode]
	if !configured || (cfg.Phase != rolloutPhaseOpen && cfg.Phase != rolloutPhaseManualOpen) {
		admission := evaluateRolloutAdmission(rec, cfg, configured, rolloutPlatformState{}, now)
		return s.requireChannelDryRun(rec, admission, now)
	}
	stateRaw, _, err := s.rolloutSettingValue(stateKey)
	if err != nil {
		return rolloutAdmission{}, err
	}
	if strings.TrimSpace(stateRaw) == "" {
		return evaluateRolloutAdmission(rec, cfg, true, rolloutPlatformState{}, now), nil
	}
	states, err := decodeRolloutGateState(stateRaw)
	if err != nil {
		return rolloutAdmission{}, fmt.Errorf("decode rollout state: %w", err)
	}
	admission := evaluateRolloutAdmission(rec, cfg, true, states[rec.PlatformCode], now)
	if cfg.Phase == rolloutPhaseManualOpen {
		return admission, nil
	}
	return s.requireChannelDryRun(rec, admission, now)
}

// A desktop task may spend minutes in the editor after claim. Check the
// operator's current record-scoped grant again before persisting the one-shot
// final-submit checkpoint. Lock both gate rows so a concurrent settings save
// cannot revoke the grant between this check and the checkpoint commit.
func desktopCheckpointRolloutAdmissionTx(tx *gorm.DB, rec publish.Record, now time.Time) error {
	var rows []systemsettings.Setting
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("category = ? AND setting_key IN ?", settingsCategory, []string{keyDesktopRolloutGateConfig, keyDesktopRolloutGateState}).
		Order("setting_key ASC").Find(&rows).Error; err != nil {
		return ErrDesktopUnsafeCheckpoint
	}
	values := make(map[string]string, len(rows))
	for _, row := range rows {
		values[row.SettingKey] = row.SettingValue
	}
	configs, err := decodeRolloutGateConfig(values[keyDesktopRolloutGateConfig])
	if err != nil {
		return ErrDesktopUnsafeCheckpoint
	}
	states, err := decodeRolloutGateState(values[keyDesktopRolloutGateState])
	if err != nil {
		return ErrDesktopUnsafeCheckpoint
	}
	cfg, configured := configs[rec.PlatformCode]
	if rec.ExecutionChannel != publish.ExecutionDesktop ||
		!evaluateRolloutAdmission(rec, cfg, configured, states[rec.PlatformCode], now).Allowed {
		return ErrDesktopUnsafeCheckpoint
	}
	return nil
}

func (s *Service) requireChannelDryRun(rec publish.Record, admission rolloutAdmission, now time.Time) (rolloutAdmission, error) {
	if rec.ExecutionChannel == publish.ExecutionDesktop {
		return s.requireDesktopDryRunEvidence(rec, admission, now, rec.ExecutorRevision)
	}
	return s.requireSuccessfulSafeProbe(rec, admission, now)
}

func (s *Service) requireSuccessfulSafeProbe(rec publish.Record, admission rolloutAdmission, now time.Time) (rolloutAdmission, error) {
	if !admission.Allowed {
		return admission, nil
	}
	target, configured := s.safeProbeTargets()[rec.PlatformCode]
	if admission.Canary && (!configured || !safeProbeTargetMatches(target, safeProbeTarget{
		TenantID: rec.TenantID, AccountID: rec.AccountID, ArticleID: rec.ArticleID,
		DeclareAI: rec.DeclareAIGenerated,
	})) {
		admission.Allowed = false
		admission.Canary = false
		admission.Reason = "灰度记录与安全 dry-run 的账号、文章或声明设置不一致"
		return admission, nil
	}
	if configured {
		var snapshotErr error
		target, snapshotErr = s.currentSafeProbeTarget(rec.PlatformCode, target)
		if snapshotErr != nil {
			return rolloutAdmission{}, fmt.Errorf("resolve safe probe snapshot: %w", snapshotErr)
		}
	}
	outcome, found, err := s.safeProbeOutcomeForPlatform(rec.PlatformCode)
	if err != nil {
		return rolloutAdmission{}, fmt.Errorf("read safe probe prerequisite: %w", err)
	}
	maxAge := 2 * s.safeProbeInterval()
	return applySafeProbePrerequisite(admission, target, outcome, found, configured, now, maxAge), nil
}

func applySafeProbePrerequisite(admission rolloutAdmission, target safeProbeTarget, outcome safeProbeOutcome, found, configured bool, now time.Time, maxAge time.Duration) rolloutAdmission {
	fresh := maxAge > 0 && !outcome.CheckedAt.After(now) && !outcome.CheckedAt.Before(now.Add(-maxAge))
	if !configured || !found || outcome.Status != "passed" || !outcome.matchesTarget(target) || outcome.CheckedAt.IsZero() || !fresh {
		admission.Allowed = false
		admission.Canary = false
		admission.Reason = "平台尚未配置并通过近期安全 dry-run，真实发布任务保持排队"
	}
	return admission
}

func (s *Service) rolloutSettingValue(key string) (string, time.Time, error) {
	var row systemsettings.Setting
	err := s.db.Select("setting_value, updated_at").Where("category = ? AND setting_key = ?", settingsCategory, key).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", time.Time{}, nil
	}
	if err != nil {
		return "", time.Time{}, err
	}
	return row.SettingValue, row.UpdatedAt, nil
}

// recordRolloutCanaryOutcome is intentionally called only for an admission
// identified as the exact configured canary. A success starts the 24-hour clock;
// any error marks the gate failed. Neither outcome can itself open the platform.
func (s *Service) recordRolloutCanaryOutcome(rec publish.Record, runErr error, now time.Time) error {
	_, stateKey := rolloutGateKeysForChannel(rec.ExecutionChannel)
	status := rolloutStateObserving
	errorCode := ""
	startedAt := now.UTC()
	if runErr != nil {
		status = rolloutStateFailed
		errorCode = classifyErr(runErr)
		startedAt = time.Time{}
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		var row systemsettings.Setting
		lookup := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("category = ? AND setting_key = ?", settingsCategory, stateKey).
			Take(&row)
		if errors.Is(lookup.Error, gorm.ErrRecordNotFound) {
			seed := systemsettings.Setting{Category: settingsCategory, SettingKey: stateKey, SettingValue: "{}", Description: "selfmedia rollout gate state"}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&seed).Error; err != nil {
				return err
			}
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("category = ? AND setting_key = ?", settingsCategory, stateKey).Take(&row).Error; err != nil {
				return err
			}
		} else if lookup.Error != nil {
			return lookup.Error
		}
		if rec.ExecutionChannel == publish.ExecutionOnline && rec.AttemptID != "" {
			var current publish.Record
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id, attempt_id").
				Where("id = ? AND attempt_id = ?", rec.ID, rec.AttemptID).Take(&current).Error; errors.Is(err, gorm.ErrRecordNotFound) {
				// A late worker must not change the rollout gate for a new round.
				return nil
			} else if err != nil {
				return err
			}
		}
		states := map[string]rolloutPlatformState{}
		if strings.TrimSpace(row.SettingValue) != "" {
			if err := json.Unmarshal([]byte(row.SettingValue), &states); err != nil {
				return err
			}
		}
		states[rec.PlatformCode] = rolloutPlatformState{
			Status: status, CanaryAccountID: rec.AccountID, CanaryRecordID: rec.ID,
			ObservationStartedAt: startedAt, UpdatedAt: now.UTC(), ErrorCode: errorCode,
		}
		encoded, err := json.Marshal(states)
		if err != nil {
			return err
		}
		return tx.Model(&systemsettings.Setting{}).Where("id = ?", row.ID).
			Updates(map[string]any{"setting_value": string(encoded), "updated_at": now}).Error
	})
}
