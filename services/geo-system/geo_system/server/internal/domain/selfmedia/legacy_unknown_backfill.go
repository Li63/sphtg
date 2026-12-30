package selfmedia

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/yuanxujie/geo-system/internal/domain/article"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
)

func (s *Service) ReconcileLegacyOnlineUnknownRecords(ctx context.Context) error {
	const batchSize = 100
	const scope = "execution_channel = ? AND status = ?"
	db := s.db.WithContext(ctx)
	var afterID int64
	for {
		var ids []int64
		if err := db.Model(&publish.Record{}).Where(scope, publish.ExecutionOnline, publish.StatusUnknown).
			Where("id > ?", afterID).Order("id ASC").Limit(batchSize).Pluck("id", &ids).Error; err != nil {
			return err
		}
		if len(ids) == 0 {
			return nil
		}
		err := db.Transaction(func(tx *gorm.DB) error {
			var records []publish.Record
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
				Select("id, tenant_id, article_id, final_submit_started_at, published_at, error_code, extra").Where("id IN ?", ids).
				Where(scope, publish.ExecutionOnline, publish.StatusUnknown).Order("id ASC").Find(&records).Error; err != nil {
				return err
			}
			now := time.Now()
			for _, record := range records {
				updates, err := legacyOnlineUnknownUpdates(record, now)
				if err != nil {
					return err
				}
				result := tx.Model(&publish.Record{}).Where("id = ? AND tenant_id = ?", record.ID, record.TenantID).
					Where(scope, publish.ExecutionOnline, publish.StatusUnknown).Updates(updates)
				if result.Error != nil {
					return result.Error
				}
				if result.RowsAffected == 1 && updates["status"] == publish.StatusSuccess {
					if err := tx.Model(&article.Article{}).
						Where("id = ? AND tenant_id = ? AND status = ?", record.ArticleID, record.TenantID, article.StatusApproved).
						Updates(map[string]any{"status": article.StatusPublished, "updated_at": now}).Error; err != nil {
						return err
					}
				}
			}
			return nil
		})
		if err != nil || len(ids) < batchSize {
			return err
		}
		afterID = ids[len(ids)-1]
	}
}

func legacyOnlineUnknownUpdates(record publish.Record, now time.Time) (map[string]any, error) {
	var payload any
	if len(record.Extra) > 0 {
		decoder := json.NewDecoder(bytes.NewReader(record.Extra))
		decoder.UseNumber()
		if err := decoder.Decode(&payload); err != nil {
			return nil, err
		}
	}
	extra, _ := payload.(map[string]any)
	if extra == nil {
		extra = make(map[string]any)
		if payload != nil {
			extra["legacy_extra"] = payload
		}
	}
	verification, _ := extra["verification"].(map[string]any)
	if verification == nil {
		verification = make(map[string]any)
		extra["verification"] = verification
	}
	verification["next_check_at"] = nil
	review, _ := extra["manual_review"].(map[string]any)
	revoked := verification["reason"] == "verification_revoked"
	updates := map[string]any{"updated_at": now}
	step := "发布失败"
	if record.FinalSubmitStartedAt != nil && review["outcome"] != "failed" && !revoked {
		step = "发布成功"
		updates["status"] = publish.StatusSuccess
		updates["error_code"], updates["error_message"] = "", ""
		if record.PublishedAt == nil {
			updates["published_at"] = *record.FinalSubmitStartedAt
		}
		extra["submission_receipt"] = finalClickSubmitted
		verification["stage"], verification["reason"] = "confirmed", finalClickSubmitted
	} else {
		updates["status"] = publish.StatusFailed
		if strings.TrimSpace(record.ErrorCode) == "" {
			updates["error_code"] = "submit_not_completed"
		}
		verification["stage"] = "failed"
		extra["retry_safety"] = retrySafetyOutcomeUnknown
		switch {
		case revoked:
			updates["error_message"] = "自动核验结果已由管理员撤销"
		case review["outcome"] == "failed":
			updates["error_message"] = "人工核对未确认收稿"
			verification["reason"] = "manual_review_failed"
		default:
			updates["error_message"] = "缺少最终提交检查点"
			verification["reason"] = "submit_not_completed"
		}
	}
	updates["current_step"], extra["current_step"] = step, step
	history, _ := extra["step_history"].([]any)
	history = append(history, "历史线上发布记录收敛："+step)
	if len(history) > maxStepHistory {
		history = history[len(history)-maxStepHistory:]
	}
	extra["step_history"] = history
	encoded, err := json.Marshal(extra)
	if err != nil {
		return nil, err
	}
	updates["extra"] = encoded
	return updates, nil
}
