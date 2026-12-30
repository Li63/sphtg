// intents.go 自动任务「渠道发布意图」(automation_publish_intents,迁移 0178)。
//
// 旧病:文章生成后直接调三个渠道 helper(媒体广场 Place / 自媒体 Dispatch / 自定义站点 Dispatch),
// 在【建出发布记录之前】发生的任何失败(DB 抖动 / 配置解析失败 / 配图未就绪 / context 超时)
// 都只记日志 → 渠道 reconciler 无从重试 → 永久漏发。
// 现在文章批准后原子写入逐渠道意图行,由 automationexec 的后台 worker 认领执行 + 退避重试;
// (article_id, channel) 唯一键保证幂等,重复写入静默去重。
package automation

import (
	"encoding/json"
	"time"

	"gorm.io/gorm"
)

// PublishIntent 单渠道发布意图。payload 是模板渠道配置的 JSON 快照
// (模板后续被编辑/删除不影响已生成文章的派发口径)。
type PublishIntent struct {
	ID         int64           `gorm:"primaryKey" json:"id"`
	TenantID   int64           `gorm:"not null" json:"tenant_id"`
	TemplateID int64           `gorm:"not null" json:"template_id"`
	RunID      int64           `gorm:"not null;default:0" json:"run_id"`
	ArticleID  int64           `gorm:"not null" json:"article_id"`
	Channel    string          `gorm:"size:20;not null" json:"channel"`
	Payload    json.RawMessage `gorm:"type:json" json:"payload,omitempty"`
	Status     string          `gorm:"size:16;not null;default:'pending'" json:"status"`
	Attempts   int             `gorm:"not null;default:0" json:"attempts"`
	NextRetry  *time.Time      `gorm:"column:next_retry_at" json:"next_retry_at,omitempty"`
	LastError  string          `gorm:"size:500;not null;default:''" json:"last_error"`
	CreatedAt  time.Time       `json:"created_at"`
	UpdatedAt  time.Time       `json:"updated_at"`
}

func (PublishIntent) TableName() string { return "automation_publish_intents" }

// 渠道与意图状态常量。
const (
	ChannelMediaSquare = "media_square"
	ChannelSelfmedia   = "selfmedia"
	ChannelCustomSites = "custom_sites"

	IntentPending = "pending"
	IntentDone    = "done"
	IntentSkipped = "skipped"
	IntentFailed  = "failed"
)

// InsertIntents 批量写入意图;(article_id, channel) 冲突静默跳过(幂等)。
func (s *Service) InsertIntents(rows []PublishIntent) error {
	if len(rows) == 0 {
		return nil
	}
	for i := range rows {
		if rows[i].Status == "" {
			rows[i].Status = IntentPending
		}
	}
	// 逐条插入 + 唯一键冲突忽略:批量 OnConflict 在这里收益极小(每轮最多 3 行),逐条最直白。
	for i := range rows {
		if err := s.db.Create(&rows[i]).Error; err != nil {
			if isDuplicateKey(err) {
				continue
			}
			return err
		}
	}
	return nil
}

// ClaimDueIntents 认领一批到期的 pending 意图:把 next_retry_at 往后推出一个租约窗口,
// RowsAffected 命中的行才归本次调用处理(多实例/并发 tick 下同一行只会被一方租到)。
func (s *Service) ClaimDueIntents(limit int, lease time.Duration) ([]PublishIntent, error) {
	if limit <= 0 {
		limit = 10
	}
	now := time.Now()
	var due []PublishIntent
	if err := s.db.Where("status = ? AND (next_retry_at IS NULL OR next_retry_at <= ?)", IntentPending, now).
		Order("id ASC").Limit(limit).Find(&due).Error; err != nil {
		return nil, err
	}
	claimed := due[:0]
	leaseUntil := now.Add(lease)
	for i := range due {
		res := s.db.Model(&PublishIntent{}).
			Where("id = ? AND status = ? AND (next_retry_at IS NULL OR next_retry_at <= ?)", due[i].ID, IntentPending, now).
			Update("next_retry_at", leaseUntil)
		if res.Error != nil {
			return claimed, res.Error
		}
		if res.RowsAffected == 1 {
			claimed = append(claimed, due[i])
		}
	}
	return claimed, nil
}

// SettleIntent 终结/回推一个意图。
//   - status=done/skipped/failed:终态,记 last_error(skipped 用它说明原因);
//   - status=pending + retryAfter>0:退避重试,attempts+1;
//   - status=pending + retryAfter>0 + countAttempt=false:等待类回推(如配图未就绪),不消耗尝试次数。
func (s *Service) SettleIntent(id int64, status string, lastErr string, retryAfter time.Duration, countAttempt bool) error {
	fields := map[string]any{
		"status":     status,
		"last_error": truncateVarchar(lastErr, 500),
	}
	if status == IntentPending {
		fields["next_retry_at"] = time.Now().Add(retryAfter)
		if countAttempt {
			fields["attempts"] = gorm.Expr("attempts + 1")
		}
	}
	return s.db.Model(&PublishIntent{}).Where("id = ?", id).Updates(fields).Error
}

// SweepZombieRuns 把卡死超过 maxAge 的 running 运行记录标 failed(进程崩溃/断电后的收尸),
// 让门户不再显示永远"执行中"。返回收敛条数。
func (s *Service) SweepZombieRuns(maxAge time.Duration) int64 {
	cutoff := time.Now().Add(-maxAge)
	res := s.db.Model(&Run{}).
		Where("status = ? AND created_at < ?", RunStatusRunning, cutoff).
		Updates(map[string]any{
			"status":        RunStatusFailed,
			"error_code":    "zombie_timeout",
			"error_message": "运行超时未收敛(进程可能在执行期间重启),已由巡检收尸",
			"finished_at":   time.Now(),
		})
	return res.RowsAffected
}
