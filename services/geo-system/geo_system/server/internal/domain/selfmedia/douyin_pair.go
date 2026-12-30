package selfmedia

import (
	"errors"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
)

var errDouyinGroupDuplicate = errors.New("该文章在同一抖音账号已有发布记录")

func isDouyinPlatform(code string) bool {
	return code == "douyin" || code == "douyin_article"
}

func otherDouyinPlatform(code string) string {
	if code == "douyin" {
		return "douyin_article"
	}
	return "douyin"
}

// douyinAccountIDs returns only entries explicitly created from one login.
// Old independent accounts are never paired by a mutable display name.
func douyinAccountIDs(tx *gorm.DB, tenantID, accountID int64) ([]int64, int64, error) {
	var account platformaccount.Account
	if err := tx.Select("id", "platform_code", "douyin_group_id").
		Where("tenant_id = ? AND id = ?", tenantID, accountID).First(&account).Error; err != nil {
		return nil, 0, err
	}
	if !isDouyinPlatform(account.PlatformCode) || account.DouyinGroupID == 0 {
		return []int64{accountID}, 0, nil
	}
	var ids []int64
	if err := tx.Model(&platformaccount.Account{}).
		Where("tenant_id = ? AND douyin_group_id = ? AND platform_code IN ?",
			tenantID, account.DouyinGroupID, []string{"douyin", "douyin_article"}).
		Order("id").Pluck("id", &ids).Error; err != nil {
		return nil, 0, err
	}
	if len(ids) == 0 {
		return nil, 0, errors.New("抖音账号组不存在")
	}
	return ids, account.DouyinGroupID, nil
}

func douyinSafetyAccountIDs(tx *gorm.DB, tenantID, accountID int64) ([]int64, error) {
	ids, groupID, err := douyinAccountIDs(tx, tenantID, accountID)
	if err != nil || groupID == 0 {
		return ids, err
	}
	var all []int64
	if err := tx.Unscoped().Model(&platformaccount.Account{}).
		Where("tenant_id = ? AND douyin_group_id = ? AND platform_code IN ?",
			tenantID, groupID, []string{"douyin", "douyin_article"}).
		Order("id").Pluck("id", &all).Error; err != nil {
		return nil, err
	}
	return all, nil
}

func douyinPairBlockedStatus(tx *gorm.DB, tenantID, accountID int64) (string, error) {
	ids, _, err := douyinAccountIDs(tx, tenantID, accountID)
	if err != nil || len(ids) < 2 {
		return "", err
	}
	var accounts []platformaccount.Account
	if err := tx.Select("status").Where("tenant_id = ? AND id IN ?", tenantID, ids).Find(&accounts).Error; err != nil {
		return "", err
	}
	for _, account := range accounts {
		if account.Status == platformaccount.StatusBanned {
			return platformaccount.StatusBanned, nil
		}
		if account.Status == platformaccount.StatusExpired {
			return platformaccount.StatusExpired, nil
		}
	}
	return "", nil
}

// Lock the shared anchor before a member row, so both formats serialize on
// the same physical account even when workers claim different entries.
func lockDouyinGroupAnchor(tx *gorm.DB, tenantID, accountID int64) error {
	ids, anchor, err := douyinAccountIDs(tx, tenantID, accountID)
	if err != nil || anchor == 0 {
		return err
	}
	anchor = ids[0]
	if anchor == accountID {
		return nil
	}
	var locked struct{ ID int64 }
	return tx.Table("platform_accounts").Clauses(clause.Locking{Strength: "UPDATE"}).
		Select("id").Where("tenant_id = ? AND id = ?", tenantID, anchor).
		Take(&locked).Error
}

// A pair is one account for hard idempotency. The oldest existing record wins
// if two concurrent dispatches raced before either could observe the other.
func douyinGroupRecordConflict(tx *gorm.DB, rec publish.Record, finalCheckpoint bool) (bool, error) {
	if !isDouyinPlatform(rec.PlatformCode) {
		return false, nil
	}
	ids, err := douyinSafetyAccountIDs(tx, rec.TenantID, rec.AccountID)
	if err != nil {
		return false, err
	}
	if len(ids) < 2 {
		return false, nil
	}
	var siblings []publish.Record
	q := tx.Model(&publish.Record{}).
		Select("id, status, execution_channel, error_code, extra, final_submit_started_at, platform_post_id, published_url, published_at").
		Where("tenant_id = ? AND article_id = ? AND account_id IN ?", rec.TenantID, rec.ArticleID, ids)
	if rec.ID > 0 {
		q = q.Where("id <> ?", rec.ID)
	}
	if err := q.Find(&siblings).Error; err != nil {
		return false, err
	}
	for _, sibling := range siblings {
		if rec.ID == 0 || sibling.ID < rec.ID ||
			(finalCheckpoint && (sibling.Status == publish.StatusSuccess || sibling.Status == publish.StatusUnknown || RecordHasFinalSubmitEvidence(sibling))) {
			return true, nil
		}
	}
	return false, nil
}
