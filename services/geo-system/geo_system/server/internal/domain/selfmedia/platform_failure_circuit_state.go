package selfmedia

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/yuanxujie/geo-system/internal/domain/systemsettings"
)

// durablePlatformCircuit is deliberately independent from publish_records.
// Operators may retry or delete a failed row, but that must never erase the
// safety event that opened a platform-wide circuit.
type durablePlatformCircuit struct {
	Samples     []platformFailureSample `json:"samples,omitempty"`
	Fingerprint string                  `json:"fingerprint,omitempty"`
	TriggeredAt time.Time               `json:"triggered_at,omitempty"`
	ResumeAt    time.Time               `json:"resume_at,omitempty"`
	ClearedAt   time.Time               `json:"cleared_at,omitempty"`
}

var errFinalSubmitCircuitOpen = errors.New("平台故障保护暂停发文，最终发布未点击")

// ErrFinalSubmitCircuitOpen is returned to the signed desktop endpoint when a
// cross-channel incident opens after claim but before final submit.
var ErrFinalSubmitCircuitOpen = errFinalSubmitCircuitOpen

func (s durablePlatformCircuit) active(now time.Time) bool {
	return s.Fingerprint != "" && !s.TriggeredAt.IsZero() &&
		!s.ResumeAt.IsZero() && now.Before(s.ResumeAt) &&
		(s.ClearedAt.IsZero() || s.ClearedAt.Before(s.TriggeredAt))
}

// recordPlatformFailureEventTx appends an immutable pre-submit failure event
// in the same transaction that turns the record failed. A setting row avoids a
// schema migration while still giving us a row lock shared by every process.
func recordPlatformFailureEventTx(
	tx *gorm.DB,
	platformCode, fingerprint string,
	at time.Time,
) error {
	platformCode = strings.ToLower(strings.TrimSpace(platformCode))
	fingerprint = strings.TrimSpace(fingerprint)
	if platformCode == "" || fingerprint == "" || at.IsZero() {
		return errors.New("invalid platform failure circuit event")
	}
	var row systemsettings.Setting
	lookup := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("category = ? AND setting_key = ?", settingsCategory, keyFailureCircuitState).
		Take(&row)
	if errors.Is(lookup.Error, gorm.ErrRecordNotFound) {
		seed := systemsettings.Setting{
			Category: settingsCategory, SettingKey: keyFailureCircuitState,
			SettingValue: "{}", Description: "selfmedia platform failure circuit state",
		}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&seed).Error; err != nil {
			return err
		}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("category = ? AND setting_key = ?", settingsCategory, keyFailureCircuitState).
			Take(&row).Error; err != nil {
			return err
		}
	} else if lookup.Error != nil {
		return lookup.Error
	}

	states := map[string]durablePlatformCircuit{}
	if strings.TrimSpace(row.SettingValue) != "" {
		if err := json.Unmarshal([]byte(row.SettingValue), &states); err != nil {
			return err
		}
	}
	state := states[platformCode]
	observedAt := time.Now().UTC()
	if at.After(observedAt) {
		observedAt = at
	}
	for _, sample := range state.Samples {
		if sample.At.After(observedAt) {
			observedAt = sample.At
		}
	}
	cutoff := observedAt.Add(-platformFailureWindow)
	kept := make([]platformFailureSample, 0, len(state.Samples)+1)
	allSamples := append(state.Samples, platformFailureSample{Fingerprint: fingerprint, At: at.UTC()})
	for _, sample := range allSamples {
		if sample.Fingerprint != "" && !sample.At.IsZero() && !sample.At.Before(cutoff) {
			kept = append(kept, sample)
		}
	}
	state.Samples = kept
	sort.SliceStable(state.Samples, func(i, j int) bool { return state.Samples[i].At.Before(state.Samples[j].At) })
	clearedCurrentEpoch := !state.ClearedAt.IsZero() && !state.ClearedAt.Before(state.TriggeredAt)
	if !state.active(observedAt) || clearedCurrentEpoch {
		eligible := state.Samples
		if !state.ClearedAt.IsZero() {
			eligible = make([]platformFailureSample, 0, len(state.Samples))
			for _, sample := range state.Samples {
				if sample.At.After(state.ClearedAt) {
					eligible = append(eligible, sample)
				}
			}
		}
		if triggeredAt := circuitTriggeredAt(eligible); !triggeredAt.IsZero() {
			state.Fingerprint = fingerprint
			state.TriggeredAt = triggeredAt.UTC()
			state.ResumeAt = triggeredAt.Add(platformFailureCooldown).UTC()
		}
	}
	states[platformCode] = state
	encoded, err := json.Marshal(states)
	if err != nil {
		return err
	}
	result := tx.Model(&systemsettings.Setting{}).Where("id = ?", row.ID).
		Updates(map[string]any{"setting_value": string(encoded), "updated_at": observedAt})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return errors.New("platform failure circuit state was not uniquely persisted")
	}
	return nil
}

// clearPlatformFailureCircuitTx records the exact successful safe-probe epoch.
// Existing samples remain as audit evidence, but only later samples may open a
// new circuit. The safe-probe outcome and this clear marker share one transaction.
func clearPlatformFailureCircuitTx(tx *gorm.DB, platformCode string, clearedAt time.Time) error {
	platformCode = strings.ToLower(strings.TrimSpace(platformCode))
	if platformCode == "" || clearedAt.IsZero() {
		return errors.New("invalid platform failure circuit clear")
	}
	var row systemsettings.Setting
	lookup := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("category = ? AND setting_key = ?", settingsCategory, keyFailureCircuitState).
		Take(&row)
	if errors.Is(lookup.Error, gorm.ErrRecordNotFound) {
		seed := systemsettings.Setting{
			Category: settingsCategory, SettingKey: keyFailureCircuitState,
			SettingValue: "{}", Description: "selfmedia platform failure circuit state",
		}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&seed).Error; err != nil {
			return err
		}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("category = ? AND setting_key = ?", settingsCategory, keyFailureCircuitState).
			Take(&row).Error; err != nil {
			return err
		}
	} else if lookup.Error != nil {
		return lookup.Error
	}
	states := map[string]durablePlatformCircuit{}
	if strings.TrimSpace(row.SettingValue) != "" {
		if err := json.Unmarshal([]byte(row.SettingValue), &states); err != nil {
			return err
		}
	}
	state := states[platformCode]
	if state.ClearedAt.IsZero() || clearedAt.After(state.ClearedAt) {
		state.ClearedAt = clearedAt.UTC()
	}
	states[platformCode] = state
	encoded, err := json.Marshal(states)
	if err != nil {
		return err
	}
	result := tx.Model(&systemsettings.Setting{}).Where("id = ?", row.ID).
		Updates(map[string]any{"setting_value": string(encoded), "updated_at": clearedAt})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return errors.New("platform failure circuit clear was not uniquely persisted")
	}
	return nil
}

// persistLegacyPlatformCircuitTx migrates an already-computed legacy epoch
// without replaying historical samples through the live-event window. The
// trigger may be older than platformFailureWindow while its cooldown is still
// active, so applying a now-based live-event cutoff would erase the evidence.
func persistLegacyPlatformCircuitTx(
	tx *gorm.DB,
	platformCode string,
	samples []platformFailureSample,
	triggeredAt time.Time,
) error {
	platformCode = strings.ToLower(strings.TrimSpace(platformCode))
	if platformCode == "" || triggeredAt.IsZero() {
		return errors.New("invalid legacy platform failure circuit")
	}
	validSamples := make([]platformFailureSample, 0, len(samples))
	triggerFingerprint := ""
	for _, sample := range samples {
		if sample.Fingerprint == "" || sample.At.IsZero() {
			continue
		}
		sample.At = sample.At.UTC()
		validSamples = append(validSamples, sample)
		if sample.At.Equal(triggeredAt) {
			triggerFingerprint = sample.Fingerprint
		}
	}
	if triggerFingerprint == "" {
		return errors.New("legacy platform failure trigger has no matching sample")
	}
	sort.SliceStable(validSamples, func(i, j int) bool { return validSamples[i].At.Before(validSamples[j].At) })

	var row systemsettings.Setting
	lookup := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("category = ? AND setting_key = ?", settingsCategory, keyFailureCircuitState).
		Take(&row)
	if errors.Is(lookup.Error, gorm.ErrRecordNotFound) {
		seed := systemsettings.Setting{Category: settingsCategory, SettingKey: keyFailureCircuitState,
			SettingValue: "{}", Description: "selfmedia platform failure circuit state"}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&seed).Error; err != nil {
			return err
		}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("category = ? AND setting_key = ?", settingsCategory, keyFailureCircuitState).
			Take(&row).Error; err != nil {
			return err
		}
	} else if lookup.Error != nil {
		return lookup.Error
	}
	states := map[string]durablePlatformCircuit{}
	if strings.TrimSpace(row.SettingValue) != "" {
		if err := json.Unmarshal([]byte(row.SettingValue), &states); err != nil {
			return err
		}
	}
	states[platformCode] = durablePlatformCircuit{
		Samples: validSamples, Fingerprint: triggerFingerprint,
		TriggeredAt: triggeredAt.UTC(), ResumeAt: triggeredAt.Add(platformFailureCooldown).UTC(),
	}
	encoded, err := json.Marshal(states)
	if err != nil {
		return err
	}
	result := tx.Model(&systemsettings.Setting{}).Where("id = ?", row.ID).
		Updates(map[string]any{"setting_value": string(encoded), "updated_at": time.Now().UTC()})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return errors.New("legacy platform failure circuit was not uniquely persisted")
	}
	return nil
}

func (s *Service) setPlatformCircuitFailureOverride(platformCode string) {
	if s == nil {
		return
	}
	platformCode = strings.ToLower(strings.TrimSpace(platformCode))
	if platformCode == "" {
		return
	}
	s.failureCircuitOverrideMu.Lock()
	if s.failureCircuitFailures == nil {
		s.failureCircuitFailures = make(map[string]struct{})
	}
	s.failureCircuitFailures[platformCode] = struct{}{}
	s.failureCircuitOverrideMu.Unlock()
}

func (s *Service) clearPlatformCircuitFailureOverride(platformCode string) {
	if s == nil {
		return
	}
	s.failureCircuitOverrideMu.Lock()
	delete(s.failureCircuitFailures, strings.ToLower(strings.TrimSpace(platformCode)))
	s.failureCircuitOverrideMu.Unlock()
}

func (s *Service) platformCircuitFailureOverride(platformCode string) bool {
	if s == nil {
		return false
	}
	s.failureCircuitOverrideMu.RLock()
	_, found := s.failureCircuitFailures[strings.ToLower(strings.TrimSpace(platformCode))]
	s.failureCircuitOverrideMu.RUnlock()
	return found
}

func (s *Service) durablePlatformCircuit(platformCode string) (durablePlatformCircuit, bool, error) {
	var row systemsettings.Setting
	err := s.db.Select("setting_value").
		Where("category = ? AND setting_key = ?", settingsCategory, keyFailureCircuitState).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return durablePlatformCircuit{}, false, nil
	}
	if err != nil {
		return durablePlatformCircuit{}, false, err
	}
	states := map[string]durablePlatformCircuit{}
	if err := json.Unmarshal([]byte(row.SettingValue), &states); err != nil {
		return durablePlatformCircuit{}, false, err
	}
	state, ok := states[strings.ToLower(strings.TrimSpace(platformCode))]
	return state, ok, nil
}

// requireNoActivePlatformCircuitTx is called after the publish record has been
// locked but before its irreversible final-submit checkpoint is written. This
// preserves the record -> circuit lock order used by failRecord.
func (s *Service) requireNoActivePlatformCircuitTx(tx *gorm.DB, platformCode string, now time.Time) error {
	if s.platformCircuitFailureOverride(platformCode) {
		return errFinalSubmitCircuitOpen
	}
	var row systemsettings.Setting
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Select("setting_value").
		Where("category = ? AND setting_key = ?", settingsCategory, keyFailureCircuitState).
		Take(&row).Error; err != nil {
		return errFinalSubmitCircuitOpen
	}
	active, err := platformCircuitActiveFromState(row.SettingValue, platformCode, now)
	if err != nil || active || s.platformCircuitFailureOverride(platformCode) {
		return errFinalSubmitCircuitOpen
	}
	return nil
}

func platformCircuitActiveFromState(raw, platformCode string, now time.Time) (bool, error) {
	states := map[string]durablePlatformCircuit{}
	if err := json.Unmarshal([]byte(raw), &states); err != nil {
		return false, err
	}
	if states == nil {
		return false, errors.New("invalid platform failure circuit state")
	}
	return states[strings.ToLower(strings.TrimSpace(platformCode))].active(now), nil
}
