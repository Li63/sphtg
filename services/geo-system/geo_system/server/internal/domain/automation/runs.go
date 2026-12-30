// runs.go 自动任务「运行实体」:每次执行(cron/手动)一行 automation_runs(迁移 0178)。
//
// 解决的旧病:
//   - cron 重入 / 多实例双跑:同一计划槽 (template_id, scheduled_slot) 唯一,认领失败即让路,
//     每轮不再各自 NewBillRefID 双计费;
//   - 轮换卡死:词/矩阵/提示词/转化目标的轮换游标改用「认领时递增的模板 run_seq」(持久、事务内原子)。
//     旧实现用 last_run_at 分钟数取模,调度间隔(分钟)被候选数整除时推进量恒 0 —— 线上实拍
//     756 词矩阵 41 篇文章钉死在同一个词;
//   - 失败不可见:任何阶段失败都落 error_code/error_message + 模板 last_error/last_attempt_at,
//     门户能直接看到「最近一次什么时候跑的、为什么失败」,不再只有成功才写 last_run_at。
package automation

import (
	"errors"
	"strings"
	"time"

	"gorm.io/gorm"
)

// Run 一次自动任务执行记录。
type Run struct {
	ID          int64  `gorm:"primaryKey" json:"id"`
	TemplateID  int64  `gorm:"not null" json:"template_id"`
	TenantID    int64  `gorm:"not null" json:"tenant_id"`
	TriggerKind string `gorm:"size:16;not null;default:'cron'" json:"trigger_kind"`
	// ScheduledSlot cron=北京时间分钟槽(yyyymmddHHMM);manual=调用方幂等键。同模板唯一。
	ScheduledSlot string `gorm:"size:48;not null" json:"scheduled_slot"`
	RunSeq        int64  `gorm:"not null;default:0" json:"run_seq"`
	Status        string `gorm:"size:16;not null;default:'running'" json:"status"`
	Stage         string `gorm:"size:32;not null;default:'claimed'" json:"stage"`
	// BillRefID 本轮生成会话稳定计费 ref(段 i=ref+i)。不外发(审计经后台查库)。
	BillRefID    int64      `gorm:"not null;default:0" json:"-"`
	ArticleID    int64      `gorm:"not null;default:0" json:"article_id"`
	ErrorCode    string     `gorm:"size:64;not null;default:''" json:"error_code"`
	ErrorMessage string     `gorm:"size:1000;not null;default:''" json:"error_message"`
	StartedAt    *time.Time `json:"started_at,omitempty"`
	FinishedAt   *time.Time `json:"finished_at,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

func (Run) TableName() string { return "automation_runs" }

// Run 状态/触发方式常量。
const (
	RunStatusRunning   = "running"
	RunStatusSucceeded = "succeeded"
	RunStatusFailed    = "failed"

	TriggerCron   = "cron"
	TriggerManual = "manual"

	// Run 阶段(粗粒度,失败时指向出事环节)。
	StageClaimed     = "claimed"
	StageGenerating  = "generating"
	StageBilling     = "billing"
	StageApproving   = "approving"
	StageDispatching = "dispatching"
	StageDone        = "done"
)

// ErrRunSlotTaken 同一计划槽已被认领(cron 重入 / 另一实例已跑 / 手动重复提交):调用方静默让路。
var ErrRunSlotTaken = errors.New("automation: run slot already claimed")

// isDuplicateKey 判定 MySQL 唯一键冲突(gorm 方言翻译 + 裸错误信息双保险)。
func isDuplicateKey(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return true
	}
	return strings.Contains(err.Error(), "Duplicate entry")
}

// ClaimRun 原子认领一次执行:同一事务里 ①模板 run_seq +1(轮换游标)+ 记 last_attempt_at,
// ②插入 (template_id, scheduled_slot) 唯一的 run 行。槽位已被占 → 整个事务回滚(游标不空推),
// 返回 ErrRunSlotTaken。成功后把最新 run_seq 同步回调用方内存里的 t。
func (s *Service) ClaimRun(t *Template, triggerKind, slot string) (*Run, error) {
	if t == nil || t.ID <= 0 {
		return nil, errors.New("automation: template required")
	}
	slot = strings.TrimSpace(slot)
	if slot == "" {
		return nil, errors.New("automation: scheduled slot required")
	}
	if triggerKind != TriggerManual {
		triggerKind = TriggerCron
	}
	now := time.Now()
	run := &Run{
		TemplateID:    t.ID,
		TenantID:      t.TenantID,
		TriggerKind:   triggerKind,
		ScheduledSlot: slot,
		Status:        RunStatusRunning,
		Stage:         StageClaimed,
		StartedAt:     &now,
	}
	err := s.db.Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&Template{}).Where("id = ? AND tenant_id = ?", t.ID, t.TenantID).
			Updates(map[string]any{
				"run_seq":         gorm.Expr("run_seq + 1"),
				"last_attempt_at": now,
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		var seq int64
		if e := tx.Model(&Template{}).Select("run_seq").Where("id = ?", t.ID).Scan(&seq).Error; e != nil {
			return e
		}
		run.RunSeq = seq
		return tx.Create(run).Error
	})
	if err != nil {
		if isDuplicateKey(err) {
			return nil, ErrRunSlotTaken
		}
		return nil, err
	}
	t.RunSeq = run.RunSeq
	return run, nil
}

// SetRunStage 推进 run 的阶段指针(尽力而为:失败只影响可观测性,不阻断执行主流程)。
func (s *Service) SetRunStage(runID int64, stage string) {
	if runID <= 0 {
		return
	}
	_ = s.db.Model(&Run{}).Where("id = ?", runID).Update("stage", stage).Error
}

// SetRunBillRef 记录本轮生成会话计费 ref(崩溃后审计/对账用,恢复时严禁重新生成新 ref 双扣)。
func (s *Service) SetRunBillRef(runID, billRefID int64) {
	if runID <= 0 || billRefID <= 0 {
		return
	}
	_ = s.db.Model(&Run{}).Where("id = ?", runID).Update("bill_ref_id", billRefID).Error
}

// FinishRun 终结一次执行并回写模板可见性列:
//   - succeeded → 模板 last_success_at=now、last_error 清空;
//   - failed    → 模板 last_error = "code: message"(截断),供门户「最近失败原因」直读。
//
// run 行与模板列分两条 UPDATE(非同事务):都幂等且只影响可观测性,失败仅记录方丢失、不影响资金/产物。
func (s *Service) FinishRun(run *Run, status, stage, errCode, errMsg string, articleID int64) error {
	if run == nil || run.ID <= 0 {
		return nil
	}
	now := time.Now()
	fields := map[string]any{
		"status":      status,
		"stage":       stage,
		"finished_at": now,
	}
	if articleID > 0 {
		fields["article_id"] = articleID
	}
	if errCode != "" || errMsg != "" {
		fields["error_code"] = truncateVarchar(errCode, 64)
		fields["error_message"] = truncateVarchar(errMsg, 1000)
	}
	if err := s.db.Model(&Run{}).Where("id = ?", run.ID).Updates(fields).Error; err != nil {
		return err
	}
	tplFields := map[string]any{}
	switch status {
	case RunStatusSucceeded:
		tplFields["last_success_at"] = now
		tplFields["last_error"] = ""
	case RunStatusFailed:
		msg := errCode
		if errMsg != "" {
			if msg != "" {
				msg += ": "
			}
			msg += errMsg
		}
		tplFields["last_error"] = truncateVarchar(msg, 500)
	}
	if len(tplFields) > 0 {
		return s.db.Model(&Template{}).Where("id = ?", run.TemplateID).Updates(tplFields).Error
	}
	return nil
}

// ListRuns 门户查看某模板的运行历史(倒序):成功/失败/阶段/错误一目了然。
func (s *Service) ListRuns(tenantID, templateID int64, page, pageSize int) ([]Run, int64, error) {
	if tenantID <= 0 || templateID <= 0 {
		return nil, 0, errors.New("tenant_id and template_id required")
	}
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 || pageSize > 200 {
		pageSize = 20
	}
	q := s.db.Model(&Run{}).Where("tenant_id = ? AND template_id = ?", tenantID, templateID)
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []Run
	if err := q.Order("id DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

// truncateVarchar 按 rune 截断到 VARCHAR 容量(中文安全)。
func truncateVarchar(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}
