package selfmedia

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"go.uber.org/zap"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/yuanxujie/geo-system/internal/domain/article"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
	"github.com/yuanxujie/geo-system/internal/domain/systemsettings"
)

const (
	probeInitialDelay      = time.Minute
	defaultProbeInterval   = 6 * time.Hour
	maxConcurrentSafeProbe = 3
	probeSuccessNotePrefix = "发布 dry-run 通过："
	probeFailureNotePrefix = "发布 dry-run 失败："
)

type safeProbeTarget struct {
	TenantID       int64  `json:"tenant_id"`
	AccountID      int64  `json:"account_id"`
	ArticleID      int64  `json:"article_id"`
	DeclareAI      bool   `json:"declare_ai"`
	SnapshotDigest string `json:"-"`
}

type safeProbeOutcome struct {
	Status         string    `json:"status"`
	TenantID       int64     `json:"tenant_id"`
	AccountID      int64     `json:"account_id"`
	ArticleID      int64     `json:"article_id"`
	DeclareAI      bool      `json:"declare_ai"`
	SnapshotDigest string    `json:"snapshot_digest"`
	CheckedAt      time.Time `json:"checked_at"`
	ErrorCode      string    `json:"error_code,omitempty"`

	// legacyTargetIdentity is set only while decoding state written before
	// declare_ai became part of the target identity. Such evidence must not arm
	// publishing because its original declaration behavior is unknowable.
	legacyTargetIdentity bool
}

func (outcome *safeProbeOutcome) UnmarshalJSON(data []byte) error {
	type encodedOutcome safeProbeOutcome
	var decoded encodedOutcome
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	*outcome = safeProbeOutcome(decoded)
	declareAI, declarePresent := fields["declare_ai"]
	digest, digestPresent := fields["snapshot_digest"]
	outcome.legacyTargetIdentity = !declarePresent || string(declareAI) == "null" ||
		!digestPresent || string(digest) == "null" || !validPublishEvidenceDigest(outcome.SnapshotDigest)
	return nil
}

func safeProbeTargetMatches(left, right safeProbeTarget) bool {
	return left.TenantID > 0 && left.AccountID > 0 && left.ArticleID > 0 &&
		right.TenantID > 0 && right.AccountID > 0 && right.ArticleID > 0 &&
		left.TenantID == right.TenantID &&
		left.AccountID == right.AccountID &&
		left.ArticleID == right.ArticleID &&
		left.DeclareAI == right.DeclareAI
}

func safeProbeSnapshotMatches(left, right safeProbeTarget) bool {
	return safeProbeTargetMatches(left, right) &&
		validPublishEvidenceDigest(left.SnapshotDigest) &&
		validPublishEvidenceDigest(right.SnapshotDigest) &&
		strings.EqualFold(strings.TrimSpace(left.SnapshotDigest), strings.TrimSpace(right.SnapshotDigest))
}

// currentSafeProbeTarget resolves the current immutable evidence identity for
// one configured target. It intentionally hashes actual content/config values
// instead of updated_at timestamps, because health and publish-status writes
// legitimately mutate those timestamps without changing the submitted input.
func (s *Service) currentSafeProbeTarget(platformCode string, target safeProbeTarget) (safeProbeTarget, error) {
	spec, ok := Get(platformCode)
	if !ok || !safeProbeTargetMatches(target, target) {
		return safeProbeTarget{}, ErrPlatformDisabled
	}
	account, err := s.accounts.GetForPublish(target.TenantID, target.AccountID)
	if err != nil {
		return safeProbeTarget{}, err
	}
	if account.PlatformCode != platformCode {
		return safeProbeTarget{}, errors.New("safe probe account platform mismatch")
	}
	publicConfig, sensitiveConfig, err := s.accountPublishConfig(account)
	if err != nil {
		return safeProbeTarget{}, err
	}
	art, err := s.articles.Get(target.TenantID, target.ArticleID)
	if err != nil {
		return safeProbeTarget{}, err
	}
	content, _ := prepareTablesForPlatform(articleContent(art), spec.TableMode)
	digest, err := publishEvidenceDigest(spec, account, art, content, publicConfig, sensitiveConfig, target.DeclareAI)
	if err != nil {
		return safeProbeTarget{}, err
	}
	target.SnapshotDigest = digest
	return target, nil
}

// currentSafeProbeTargetForPersistenceTx re-reads and locks the configured
// target plus every input row that contributes to its evidence digest. The
// caller persists the passed outcome and circuit clear in this same
// transaction, closing the gap where article/config/credential changes could
// otherwise race a stale dry-run result into the durable clear epoch.
func (s *Service) currentSafeProbeTargetForPersistenceTx(tx *gorm.DB, platformCode string) (safeProbeTarget, error) {
	spec, ok := Get(platformCode)
	if !ok {
		return safeProbeTarget{}, ErrPlatformDisabled
	}
	var setting systemsettings.Setting
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("category = ? AND setting_key = ?", settingsCategory, keySafeProbeTargets).
		Take(&setting).Error; err != nil {
		return safeProbeTarget{}, err
	}
	targets, err := decodeSafeProbeTargets(setting.SettingValue)
	if err != nil {
		return safeProbeTarget{}, err
	}
	target, configured := targets[platformCode]
	if !configured || !safeProbeTargetMatches(target, target) {
		return safeProbeTarget{}, errors.New("safe probe target is not configured")
	}
	var account platformaccount.Account
	accountQuery := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", target.AccountID)
	if target.TenantID == 0 {
		accountQuery = accountQuery.Where("tenant_id = 0 AND is_public_pool = 1")
	} else {
		accountQuery = accountQuery.Where("tenant_id = ? OR (tenant_id = 0 AND is_public_pool = 1)", target.TenantID)
	}
	if err := accountQuery.First(&account).Error; err != nil {
		return safeProbeTarget{}, err
	}
	if account.PlatformCode != platformCode {
		return safeProbeTarget{}, errors.New("safe probe account platform mismatch")
	}
	var art article.Article
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("tenant_id = ? AND id = ?", target.TenantID, target.ArticleID).First(&art).Error; err != nil {
		return safeProbeTarget{}, err
	}
	publicConfig, sensitiveConfig, err := s.accountPublishConfig(&account)
	if err != nil {
		return safeProbeTarget{}, err
	}
	content, _ := prepareTablesForPlatform(articleContent(&art), spec.TableMode)
	digest, err := publishEvidenceDigest(spec, &account, &art, content, publicConfig, sensitiveConfig, target.DeclareAI)
	if err != nil {
		return safeProbeTarget{}, err
	}
	target.SnapshotDigest = digest
	return target, nil
}

func (outcome safeProbeOutcome) matchesTarget(target safeProbeTarget) bool {
	if outcome.legacyTargetIdentity || !validPublishEvidenceDigest(target.SnapshotDigest) ||
		!strings.EqualFold(strings.TrimSpace(outcome.SnapshotDigest), strings.TrimSpace(target.SnapshotDigest)) {
		return false
	}
	return safeProbeTargetMatches(safeProbeTarget{
		TenantID:  outcome.TenantID,
		AccountID: outcome.AccountID,
		ArticleID: outcome.ArticleID,
		DeclareAI: outcome.DeclareAI,
	}, target)
}

// proactiveProbeLoop periodically runs only explicitly configured canaries.
// The default target set is empty: production credentials and a dedicated,
// approved canary article must never be guessed from customer data.
func (s *Service) proactiveProbeLoop() {
	timer := time.NewTimer(probeInitialDelay)
	defer timer.Stop()
	for {
		select {
		case <-s.rootCtx.Done():
			return
		case <-timer.C:
			s.runSafeProbeRound(s.rootCtx)
			timer.Reset(s.safeProbeInterval())
		}
	}
}

func (s *Service) safeProbeInterval() time.Duration {
	if s == nil || s.settings == nil {
		return defaultProbeInterval
	}
	minutes := s.settings.Int(settingsCategory, keySafeProbeInterval)
	if minutes <= 0 {
		return defaultProbeInterval
	}
	return time.Duration(minutes) * time.Minute
}

func (s *Service) safeProbeTargets() map[string]safeProbeTarget {
	if s == nil || s.settings == nil {
		return nil
	}
	raw := strings.TrimSpace(s.settings.Get(settingsCategory, keySafeProbeTargets))
	if raw == "" || raw == "{}" {
		return nil
	}
	targets, err := decodeSafeProbeTargets(raw)
	if err != nil {
		if s.log != nil {
			s.log.Warn("selfmedia safe probe targets are invalid JSON")
		}
		return nil
	}
	return targets
}

// safeProbeTargetsStrict is used by admission boundaries. Unlike the
// scheduler-facing compatibility helper, malformed configuration is an error,
// never an alias for an intentionally empty target map.
func (s *Service) safeProbeTargetsStrict() (map[string]safeProbeTarget, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	var row systemsettings.Setting
	err := s.db.Select("setting_value").
		Where("category = ? AND setting_key = ?", settingsCategory, keySafeProbeTargets).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	raw := strings.TrimSpace(row.SettingValue)
	if raw == "" || raw == "{}" {
		return nil, nil
	}
	targets, err := decodeSafeProbeTargets(raw)
	if err != nil {
		return nil, err
	}
	return targets, nil
}

func decodeSafeProbeTargets(raw string) (map[string]safeProbeTarget, error) {
	rawTargets := map[string]json.RawMessage{}
	if err := json.Unmarshal([]byte(raw), &rawTargets); err != nil {
		return nil, err
	}
	targets := make(map[string]safeProbeTarget, len(rawTargets))
	for code, encoded := range rawTargets {
		if _, ok := Get(code); !ok {
			return nil, errors.New("unknown safe probe platform")
		}
		fields := map[string]json.RawMessage{}
		if err := json.Unmarshal(encoded, &fields); err != nil {
			return nil, err
		}
		declareAI, present := fields["declare_ai"]
		if !present || string(declareAI) == "null" {
			return nil, errors.New("safe probe target must explicitly configure declare_ai")
		}
		var target safeProbeTarget
		if err := json.Unmarshal(encoded, &target); err != nil {
			return nil, err
		}
		if target.TenantID <= 0 || target.AccountID <= 0 || target.ArticleID <= 0 {
			return nil, errors.New("incomplete safe probe target")
		}
		targets[code] = target
	}
	return targets, nil
}

func (s *Service) runSafeProbeRound(ctx context.Context) {
	targets := s.safeProbeTargets()
	if len(targets) == 0 {
		return
	}
	codes := make([]string, 0, len(targets))
	for code := range targets {
		codes = append(codes, code)
	}
	sort.Strings(codes)
	sem := make(chan struct{}, maxConcurrentSafeProbe)
	var wg sync.WaitGroup
	for _, code := range codes {
		code, target := code, targets[code]
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			_, err := s.DryRunAccountPublish(ctx, DryRunInput{
				TenantID: target.TenantID, AccountID: target.AccountID,
				ArticleID: target.ArticleID, DeclareAIGenerated: target.DeclareAI,
			})
			if err == nil {
				// DryRunAccountPublish persisted the exact content/config/credential
				// snapshot. Rewriting it here with only configured IDs would discard
				// the immutable evidence binding.
				return
			}
			// A busy slot only means a real operation currently owns the account;
			// it is not evidence that the platform adapter is unhealthy.
			if errors.Is(err, ErrAccountPublishing) || errors.Is(err, context.Canceled) {
				return
			}
			errorCode := classifyErr(err)
			s.setSafeProbeFailureOverride(code, target, errorCode)
			_ = s.accounts.MarkHealthForPublish(
				target.TenantID, target.AccountID, platformaccount.StatusUnknown,
				probeFailureNotePrefix+errorCode,
			)
			if stateErr := s.recordSafeProbeOutcome(code, target, "failed", errorCode); stateErr != nil && s.log != nil {
				s.log.Warn("persist selfmedia safe probe failure failed", zap.String("platform", code))
			}
			if s.log != nil {
				s.log.Warn("selfmedia safe probe failed",
					zap.String("platform", code), zap.Int64("account", target.AccountID),
					zap.String("error_code", errorCode))
			}
		}()
	}
	wg.Wait()
}

// platformProbeMaintenance reports the latest explicit probe outcome for a
// platform. A failure remains fail-closed until a later successful safe
// dry-run replaces it; ordinary login health and ordinary publish success do
// not clear maintenance.
func (s *Service) platformProbeMaintenance(rec publish.Record) (bool, error) {
	targets, err := s.safeProbeTargetsStrict()
	if err != nil {
		return true, fmt.Errorf("decode safe probe targets: %w", err)
	}
	target, configured := targets[rec.PlatformCode]
	if !configured {
		return false, nil
	}
	outcome, found, err := s.safeProbeOutcomeForPlatform(rec.PlatformCode)
	if err != nil {
		return true, err
	}
	// A configured platform needs a fresh, exact success from this process.
	// Missing state, persisted failures and successes from an earlier boot all
	// remain fail-closed until recordSafeProbeOutcome commits the new evidence.
	if !found || outcome.Status != "passed" || s.safeProbeBootAt.IsZero() || outcome.CheckedAt.Before(s.safeProbeBootAt) {
		return true, nil
	}
	currentTarget, err := s.currentSafeProbeTarget(rec.PlatformCode, target)
	if err != nil {
		return true, fmt.Errorf("resolve current safe probe snapshot: %w", err)
	}
	if !outcome.matchesTarget(currentTarget) {
		return true, nil
	}
	return false, nil
}

func (s *Service) safeProbeOutcomeForPlatform(platformCode string) (safeProbeOutcome, bool, error) {
	if override, ok := s.safeProbeFailureOverride(platformCode); ok {
		if _, configured := s.safeProbeTargets()[platformCode]; configured {
			return override, true, nil
		}
	}
	var row systemsettings.Setting
	err := s.db.Where("category = ? AND setting_key = ?", settingsCategory, keySafeProbeState).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return safeProbeOutcome{}, false, nil
	}
	if err != nil {
		return safeProbeOutcome{}, false, err
	}
	states := map[string]safeProbeOutcome{}
	if err := json.Unmarshal([]byte(row.SettingValue), &states); err != nil {
		return safeProbeOutcome{}, false, err
	}
	outcome, found := states[platformCode]
	if found && outcome.Status != "passed" && outcome.Status != "failed" {
		return safeProbeOutcome{}, false, errors.New("invalid safe probe status")
	}
	if found && outcome.Status == "failed" {
		if _, configured := s.safeProbeTargets()[platformCode]; !configured {
			return safeProbeOutcome{}, false, nil
		}
	}
	if found && !s.safeProbeBootAt.IsZero() && outcome.CheckedAt.Before(s.safeProbeBootAt) {
		// A success from an earlier process is not fresh boot evidence. A
		// persisted failure, however, remains fail-closed across restarts for an
		// explicitly configured platform until this process records a new exact
		// success. Unconfigured platforms must not be globally locked by stale
		// historical probe rows.
		if outcome.Status != "failed" {
			return safeProbeOutcome{}, false, nil
		}
	}
	return outcome, found, nil
}

func (s *Service) setSafeProbeFailureOverride(platformCode string, target safeProbeTarget, errorCode string) {
	if s == nil {
		return
	}
	s.safeProbeOverrideMu.Lock()
	if s.safeProbeFailures == nil {
		s.safeProbeFailures = make(map[string]safeProbeOutcome)
	}
	s.safeProbeFailures[platformCode] = safeProbeOutcome{
		Status: "failed", TenantID: target.TenantID, AccountID: target.AccountID,
		ArticleID: target.ArticleID, DeclareAI: target.DeclareAI,
		CheckedAt: time.Now().UTC(), ErrorCode: errorCode,
	}
	s.safeProbeOverrideMu.Unlock()
}

func (s *Service) safeProbeFailureOverride(platformCode string) (safeProbeOutcome, bool) {
	if s == nil {
		return safeProbeOutcome{}, false
	}
	s.safeProbeOverrideMu.RLock()
	outcome, ok := s.safeProbeFailures[platformCode]
	s.safeProbeOverrideMu.RUnlock()
	return outcome, ok
}

func (s *Service) clearSafeProbeFailureOverride(platformCode string) {
	if s == nil {
		return
	}
	s.safeProbeOverrideMu.Lock()
	delete(s.safeProbeFailures, platformCode)
	s.safeProbeOverrideMu.Unlock()
}

func (s *Service) recordSafeProbeOutcome(platformCode string, target safeProbeTarget, status, errorCode string) error {
	if _, ok := Get(platformCode); !ok ||
		!safeProbeTargetMatches(target, target) ||
		(status != "passed" && status != "failed") ||
		(status == "passed" && !validPublishEvidenceDigest(target.SnapshotDigest)) {
		return errors.New("invalid safe probe outcome")
	}
	if status == "failed" {
		s.setSafeProbeFailureOverride(platformCode, target, errorCode)
	}
	checkedAt := time.Now().UTC()
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if status == "passed" {
			currentTarget, err := s.currentSafeProbeTargetForPersistenceTx(tx, platformCode)
			if err != nil {
				return fmt.Errorf("resolve current safe probe snapshot: %w", err)
			}
			if !safeProbeSnapshotMatches(currentTarget, target) {
				return errors.New("safe probe snapshot changed before persistence")
			}
		}
		var row systemsettings.Setting
		lookup := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("category = ? AND setting_key = ?", settingsCategory, keySafeProbeState).
			Take(&row)
		if errors.Is(lookup.Error, gorm.ErrRecordNotFound) {
			seed := systemsettings.Setting{
				Category: settingsCategory, SettingKey: keySafeProbeState,
				SettingValue: "{}", Description: "selfmedia safe probe state",
			}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&seed).Error; err != nil {
				return err
			}
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
				Where("category = ? AND setting_key = ?", settingsCategory, keySafeProbeState).
				Take(&row).Error; err != nil {
				return err
			}
		} else if lookup.Error != nil {
			return lookup.Error
		}
		states := map[string]safeProbeOutcome{}
		if strings.TrimSpace(row.SettingValue) != "" {
			if err := json.Unmarshal([]byte(row.SettingValue), &states); err != nil {
				return err
			}
		}
		states[platformCode] = safeProbeOutcome{
			Status: status, TenantID: target.TenantID, AccountID: target.AccountID,
			ArticleID: target.ArticleID, DeclareAI: target.DeclareAI, SnapshotDigest: target.SnapshotDigest,
			CheckedAt: checkedAt, ErrorCode: errorCode,
		}
		encoded, err := json.Marshal(states)
		if err != nil {
			return err
		}
		result := tx.Model(&systemsettings.Setting{}).Where("id = ?", row.ID).
			Updates(map[string]any{"setting_value": string(encoded), "updated_at": checkedAt})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return errors.New("safe probe outcome was not uniquely persisted")
		}
		if status == "passed" {
			return clearPlatformFailureCircuitTx(tx, platformCode, checkedAt)
		}
		return nil
	})
	if err == nil && s.settings != nil {
		s.settings.Invalidate()
	}
	if err == nil && status == "passed" {
		s.clearSafeProbeFailureOverride(platformCode)
		s.clearPlatformCircuitFailureOverride(platformCode)
	} else if err != nil && status == "passed" {
		s.setPlatformCircuitFailureOverride(platformCode)
	}
	return err
}
