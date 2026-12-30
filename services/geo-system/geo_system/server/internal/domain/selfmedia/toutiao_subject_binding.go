package selfmedia

import (
	"database/sql"
	"errors"
	"regexp"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var toutiaoSubjectHash = regexp.MustCompile(`^[0-9a-f]{64}$`)

func (s *Service) OnRecordToutiaoSubjectBinding(recordID int64, attemptID, subjectHash string) (bool, error) {
	if attemptID == "" || !toutiaoSubjectHash.MatchString(subjectHash) {
		return false, errors.New("头条账号主体绑定请求无效")
	}
	s.recordStepSinksMu.Lock()
	sink, ok := s.recordStepSinks[recordID]
	s.recordStepSinksMu.Unlock()
	if ok && sink.attemptID == attemptID && sink.bindToutiao != nil {
		return true, sink.bindToutiao(subjectHash)
	}
	return false, nil
}

// persistToutiaoRuntimeSubject binds the official editor subject to this
// attempt before any field is written. The account table is never backfilled.
func (s *Service) persistToutiaoRuntimeSubject(rec publish.Record, observed string) error {
	if rec.PlatformCode != "toutiao" || !toutiaoUsesRuntimeSubjectBinding(rec.PageRulesVersion) ||
		rec.AttemptID == "" || !toutiaoSubjectHash.MatchString(observed) {
		return errors.New("toutiao runtime subject binding invalid")
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		var account platformaccount.Account
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Select("id, platform_subject_hash").Where("id = ?", rec.AccountID).
			First(&account).Error; err != nil || account.PlatformSubjectHash != rec.AccountSubjectHash {
			return errors.New("toutiao account binding changed")
		}
		if account.PlatformSubjectHash != "" && account.PlatformSubjectHash != observed {
			return errors.New("toutiao editor subject mismatch")
		}
		var locked publish.Record
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND tenant_id = ? AND account_id = ? AND platform_code = ? AND page_rules_version = ? AND attempt_id = ? AND status = ? AND final_submit_started_at IS NULL",
				rec.ID, rec.TenantID, rec.AccountID, "toutiao", rec.PageRulesVersion, rec.AttemptID, publish.StatusRunning).
			First(&locked).Error; err != nil || locked.AccountSubjectHash != rec.AccountSubjectHash {
			return errors.New("toutiao attempt no longer bindable")
		}
		res := tx.Model(&publish.Record{}).
			Where("id = ? AND attempt_id = ? AND status = ? AND final_submit_started_at IS NULL AND account_subject_hash = ?",
				rec.ID, rec.AttemptID, publish.StatusRunning, rec.AccountSubjectHash).
			Updates(map[string]any{"account_subject_hash": observed, "updated_at": time.Now()})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return errors.New("toutiao attempt binding CAS failed")
		}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
}

func toutiaoCheckpointBindingMatches(rec publish.Record, observed string, currentAccount string) bool {
	if rec.PlatformCode != "toutiao" || !toutiaoUsesRuntimeSubjectBinding(rec.PageRulesVersion) {
		return true
	}
	return toutiaoSubjectHash.MatchString(observed) && rec.AccountSubjectHash == observed &&
		(currentAccount == "" || currentAccount == observed)
}
