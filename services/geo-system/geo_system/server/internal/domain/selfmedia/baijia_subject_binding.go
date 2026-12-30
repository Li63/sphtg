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

var baijiaSubjectHash = regexp.MustCompile(`^[0-9a-f]{64}$`)

func (s *Service) OnRecordBaijiaSubjectBinding(recordID int64, attemptID, subjectHash string) (bool, error) {
	if attemptID == "" || !baijiaSubjectHash.MatchString(subjectHash) {
		return false, errors.New("百家号账号主体绑定请求无效")
	}
	s.recordStepSinksMu.Lock()
	sink, ok := s.recordStepSinks[recordID]
	s.recordStepSinksMu.Unlock()
	if ok && sink.attemptID == attemptID && sink.bindBaijia != nil {
		return true, sink.bindBaijia(subjectHash)
	}
	return false, nil
}

// persistBaijiaRuntimeSubject atomically binds a reviewed, stable-ID digest to
// the current credential generation and running attempt before any field write.
func (s *Service) persistBaijiaRuntimeSubject(rec publish.Record, credentialVersion uint64, observed string) error {
	if rec.PlatformCode != "baijiahao" || !baijiahaoUsesStableSubjectBinding(rec.PageRulesVersion) ||
		rec.AttemptID == "" || credentialVersion == 0 || !baijiaSubjectHash.MatchString(observed) {
		return errors.New("baijia runtime subject binding invalid")
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		var account platformaccount.Account
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Select("id, tenant_id, platform_code, credential_version, platform_subject_hash").
			Where("id = ? AND tenant_id = ? AND platform_code = ? AND credential_version = ?",
				rec.AccountID, rec.TenantID, "baijiahao", credentialVersion).
			First(&account).Error; err != nil {
			return errors.New("baijia credential generation changed")
		}
		if account.PlatformSubjectHash != "" && account.PlatformSubjectHash != observed {
			return errors.New("baijia account subject changed")
		}
		var locked publish.Record
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND tenant_id = ? AND account_id = ? AND platform_code = ? AND page_rules_version = ? AND attempt_id = ? AND status = ? AND final_submit_started_at IS NULL",
				rec.ID, rec.TenantID, rec.AccountID, "baijiahao", rec.PageRulesVersion, rec.AttemptID, publish.StatusRunning).
			First(&locked).Error; err != nil {
			return errors.New("baijia attempt no longer bindable")
		}
		if locked.AccountSubjectHash != "" && locked.AccountSubjectHash != observed {
			return errors.New("baijia attempt subject changed")
		}
		if account.PlatformSubjectHash == observed && locked.AccountSubjectHash == observed {
			return nil
		}
		if account.PlatformSubjectHash != locked.AccountSubjectHash {
			return errors.New("baijia account and attempt subject differ")
		}
		res := tx.Model(&platformaccount.Account{}).
			Where("id = ? AND tenant_id = ? AND platform_code = ? AND credential_version = ? AND platform_subject_hash = ?",
				rec.AccountID, rec.TenantID, "baijiahao", credentialVersion, account.PlatformSubjectHash).
			Updates(map[string]any{"platform_subject_hash": observed, "updated_at": time.Now()})
		if res.Error != nil || res.RowsAffected != 1 {
			return errors.New("baijia account subject CAS failed")
		}
		res = tx.Model(&publish.Record{}).
			Where("id = ? AND tenant_id = ? AND account_id = ? AND attempt_id = ? AND status = ? AND final_submit_started_at IS NULL AND account_subject_hash = ?",
				rec.ID, rec.TenantID, rec.AccountID, rec.AttemptID, publish.StatusRunning, locked.AccountSubjectHash).
			Updates(map[string]any{"account_subject_hash": observed, "updated_at": time.Now()})
		if res.Error != nil || res.RowsAffected != 1 {
			return errors.New("baijia attempt subject CAS failed")
		}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
}

func baijiaCheckpointBindingMatches(rec publish.Record, observed, currentAccount string) bool {
	if rec.PlatformCode != "baijiahao" || !baijiahaoUsesStableSubjectBinding(rec.PageRulesVersion) {
		return true
	}
	return baijiaSubjectHash.MatchString(observed) && rec.AccountSubjectHash == observed &&
		currentAccount == observed
}
