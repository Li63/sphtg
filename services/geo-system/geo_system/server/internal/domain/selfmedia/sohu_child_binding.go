package selfmedia

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const sohuChildIDExtraKey = "sohu_target_account_id"
const sohuChildNameExtraKey = "sohu_target_account_name"
const sohuRecordChildHashKey = "sohu_child_id_hash"

var sohuNumericID = regexp.MustCompile(`^[1-9][0-9]{0,19}$`)
var sohuHexHash = regexp.MustCompile(`^[0-9a-f]{64}$`)

// If an older credential already contains a numeric child ID, compare it to
// the runtime observation. New attempts also support name-only credentials;
// their numeric child is resolved from the current authenticated page.
func sohuChildHashFromBundle(bundle *platform.CookieBundle, parentHash string) (string, error) {
	if bundle == nil || bundle.Extra == nil || strings.TrimSpace(bundle.Extra[sohuChildIDExtraKey]) == "" {
		return "", nil // older credentials can still publish; they cannot auto-reconcile.
	}
	childID := bundle.Extra[sohuChildIDExtraKey]
	if !sohuNumericID.MatchString(childID) || strings.TrimSpace(bundle.Extra[sohuChildNameExtraKey]) == "" ||
		!sohuHexHash.MatchString(parentHash) {
		return "", errors.New("sohu child credential binding invalid")
	}
	var parent struct {
		ID json.Number `json:"id"`
	}
	_, storage := bundle.StorageForOrigin("https://mp.sohu.com")
	if err := json.Unmarshal([]byte(storage["currentAccount"]), &parent); err != nil ||
		!sohuNumericID.MatchString(parent.ID.String()) ||
		platformaccount.HashPlatformSubject("sohu", parent.ID.String()) != parentHash {
		return "", errors.New("sohu parent credential binding invalid")
	}
	h := sha256.Sum256([]byte("sohu-child\x00" + childID))
	return hex.EncodeToString(h[:]), nil
}

func bindSohuRecordChildHash(raw json.RawMessage, childHash string) (json.RawMessage, error) {
	if childHash == "" {
		var data map[string]json.RawMessage
		if len(raw) > 0 && string(raw) != "null" && json.Unmarshal(raw, &data) != nil {
			return nil, errors.New("sohu record binding malformed")
		}
		if _, exists := data[sohuRecordChildHashKey]; exists {
			return nil, errors.New("sohu historical child binding no longer available")
		}
		return raw, nil
	}
	if !sohuHexHash.MatchString(childHash) {
		return nil, errors.New("sohu child hash invalid")
	}
	data := map[string]json.RawMessage{}
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &data); err != nil {
			return nil, err
		}
	}
	if value, ok := data[sohuRecordChildHashKey]; ok {
		var prior string
		if json.Unmarshal(value, &prior) != nil || prior != childHash {
			return nil, errors.New("sohu historical child binding changed")
		}
		return raw, nil
	}
	encoded, _ := json.Marshal(childHash)
	data[sohuRecordChildHashKey] = encoded
	return json.Marshal(data)
}

func sohuHistoricalChildHash(raw json.RawMessage) string {
	var data map[string]json.RawMessage
	if json.Unmarshal(raw, &data) != nil {
		return ""
	}
	var value string
	if json.Unmarshal(data[sohuRecordChildHashKey], &value) != nil || !sohuHexHash.MatchString(value) {
		return ""
	}
	return value
}

// persistSohuRuntimeChildHash is the durable pre-write CAS for one online
// attempt. It stores only the domain-separated child digest (never the child
// ID) and binds the verified parent subject hash onto this attempt when the
// account credential was refreshed without a pre-stored platform_subject_hash.
func (s *Service) persistSohuRuntimeChildHash(rec publish.Record, childHash string, parentSubjectHash ...string) error {
	parentHash := ""
	if len(parentSubjectHash) > 0 {
		parentHash = strings.TrimSpace(parentSubjectHash[0])
	}
	if !sohuHexHash.MatchString(childHash) || rec.AttemptID == "" ||
		rec.PlatformCode != "sohu" || !sohuUsesChildBindingVersion(rec.PageRulesVersion) ||
		(parentHash != "" && !sohuHexHash.MatchString(parentHash)) {
		return errors.New("sohu runtime binding invalid")
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		var account platformaccount.Account
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Select("id, platform_subject_hash").Where("id = ?", rec.AccountID).
			First(&account).Error; err != nil {
			return errors.New("sohu parent binding changed")
		}
		effectiveParent := account.PlatformSubjectHash
		if effectiveParent != "" {
			if rec.AccountSubjectHash != effectiveParent ||
				(parentHash != "" && parentHash != effectiveParent) {
				return errors.New("sohu parent binding changed")
			}
		} else {
			if !sohuHexHash.MatchString(parentHash) {
				return errors.New("sohu parent binding missing")
			}
			if rec.AccountSubjectHash != "" && rec.AccountSubjectHash != parentHash {
				return errors.New("sohu parent binding changed")
			}
			effectiveParent = parentHash
		}
		var locked publish.Record
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND account_id = ? AND platform_code = ? AND page_rules_version = ? AND attempt_id = ? AND status = ? AND final_submit_started_at IS NULL",
				rec.ID, rec.AccountID, "sohu", rec.PageRulesVersion, rec.AttemptID, publish.StatusRunning).
			First(&locked).Error; err != nil {
			return errors.New("sohu attempt no longer bindable")
		}
		if account.PlatformSubjectHash != "" {
			if locked.AccountSubjectHash != account.PlatformSubjectHash {
				return errors.New("sohu attempt no longer bindable")
			}
		} else if locked.AccountSubjectHash != "" && locked.AccountSubjectHash != effectiveParent {
			return errors.New("sohu attempt no longer bindable")
		}
		bound, err := bindSohuRecordChildHash(locked.Extra, childHash)
		if err != nil {
			return err
		}
		updates := map[string]any{"extra": bound, "updated_at": time.Now()}
		if locked.AccountSubjectHash == "" {
			updates["account_subject_hash"] = effectiveParent
		}
		res := tx.Model(&publish.Record{}).
			Where("id = ? AND attempt_id = ? AND status = ? AND final_submit_started_at IS NULL", rec.ID, rec.AttemptID, publish.StatusRunning).
			Updates(updates)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return errors.New("sohu attempt binding CAS failed")
		}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
}

// sohuCheckpointBindingMatches rejects any missing or changed identity before
// the one permitted final-submit checkpoint is written.
func sohuCheckpointBindingMatches(rec publish.Record, e recordExtra, currentParentHash string) bool {
	if rec.PlatformCode != "sohu" || !sohuUsesChildBindingVersion(rec.PageRulesVersion) {
		return true
	}
	return sohuHexHash.MatchString(e.SohuChildIDHash) &&
		sohuHistoricalChildHash(rec.Extra) == e.SohuChildIDHash &&
		sohuHexHash.MatchString(rec.AccountSubjectHash) &&
		(currentParentHash == "" || currentParentHash == rec.AccountSubjectHash)
}
