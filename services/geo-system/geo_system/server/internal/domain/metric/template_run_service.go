package metric

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/metric/template"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func templateTaskInput(tmpl *template.Template, runID int64) CreateTaskInput {
	in := CreateTaskInput{
		TemplateRunID: &runID, TenantID: tmpl.TenantID, UserID: tmpl.CreatedBy,
		Name: tmpl.Name + " · 自动", BrandName: tmpl.BrandName,
		ProductDescription: tmpl.ProductDescription, BrandDescription: tmpl.BrandDescription,
		Region: tmpl.Region, SourceURL: tmpl.SourceURL,
		ConversionGoalID: tmpl.ConversionGoalID, Platforms: PlatformList(tmpl.Platforms),
		QuestionCount: tmpl.QuestionCount, KeywordStrategy: tmpl.KeywordStrategy,
		QuestionMode: tmpl.QuestionMode, EvalKind: tmpl.EvalKind,
	}
	_ = json.Unmarshal(tmpl.BrandAliases, &in.BrandAliases)
	_ = json.Unmarshal(tmpl.ExtraParams, &in.ExtraParams)
	_ = json.Unmarshal(tmpl.KnowledgeBaseIDs, &in.KnowledgeBaseIDs)
	_ = json.Unmarshal(tmpl.KeywordGroupIDs, &in.KeywordGroupIDs)
	return in
}

func (s *Service) templateTask(ctx context.Context, run *template.Run) (*Task, error) {
	return s.repo.FindTaskByTemplateRun(ctx, run.TenantID, run.ID)
}

// closePendingTemplateTask is a CAS: a task that already became queued must
// never be marked failed by a late template worker.
func (s *Service) closePendingTemplateTask(ctx context.Context, task *Task, reason string) error {
	if task == nil {
		return nil
	}
	lease, guarded := templateRunLeaseFromContext(ctx)
	return s.repo.DB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var current Task
		if err := tx.Select("id", "tenant_id", "status", "template_run_id").
			Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND tenant_id = ?", task.ID, task.TenantID).
			Take(&current).Error; err != nil {
			return err
		}
		if current.Status != TaskStatusPending {
			if current.Status == TaskStatusFailed || current.Status == TaskStatusCancelled {
				return nil
			}
			return fmt.Errorf("template task %d changed to %s", task.ID, current.Status)
		}
		if guarded {
			if current.TemplateRunID == nil || *current.TemplateRunID != lease.runID {
				return ErrTemplateRunLeaseLost
			}
			if err := checkTemplateRunLeaseTx(tx, lease); err != nil {
				return err
			}
		}
		return tx.Model(&Task{}).Where("id = ? AND tenant_id = ? AND status = ?", task.ID, task.TenantID, TaskStatusPending).
			Updates(map[string]any{"status": TaskStatusFailed, "error": reason, "completed_at": time.Now()}).Error
	})
}

func (s *Service) finishTemplateRun(runID int64, owner, status, reason string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return s.templates.FinishRun(ctx, runID, owner, status, reason)
}

func formatQuestionGenTaskError(err error) string {
	const prefix = "自动任务:生成提问词失败"
	if err == nil {
		return prefix
	}
	message := strings.ToLower(err.Error())
	status := extractQuestionGenHTTPStatus(message)
	has := func(fragment string) bool { return strings.Contains(message, fragment) }
	switch {
	case questionGenServiceUnavailable(message, status):
		return prefix + "（大模型服务不可用或余额不足）"
	case status == "429", has("rate_limit"), has("rate limit"):
		return prefix + "（大模型接口限流，请稍后重试）"
	case status == "502", status == "503", status == "504", has("eof"), has("connection reset"),
		has("timeout"), has("interrupted"), has("deadline exceeded"):
		return prefix + "（大模型接口网络波动）"
	case has("解析 llm 输出失败"), has("empty response"), has("json"):
		return prefix + "（大模型返回格式异常）"
	case has("provider"), has("供应商"):
		return prefix + "（大模型服务不可用或余额不足）"
	default:
		return prefix
	}
}

func (s *Service) processTemplateRun(ctx context.Context, runID int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	run, owner, err := s.templates.AcquireReadyRun(ctx, runID)
	if err != nil || run == nil {
		return err
	}
	deadline := time.Now().Add(4 * time.Minute)
	opCtx, cancel := context.WithDeadline(context.Background(), deadline)
	defer cancel()
	opCtx = withTemplateRunLease(opCtx, run.ID, owner)
	task, err := s.templateTask(opCtx, run)
	if err != nil {
		return err
	}
	if task != nil {
		if err := s.templates.AttachTask(opCtx, run.ID, owner, task.ID); err != nil {
			return err
		}
		if task.Status != TaskStatusPending {
			queries, err := s.repo.ListQueriesByTask(opCtx, task.ID)
			if err != nil {
				return err
			}
			if len(queries) > 0 || task.Status == TaskStatusDone || task.Status == TaskStatusCancelled {
				return s.finishTemplateRun(run.ID, owner, template.RunEnqueued, "")
			}
			return s.finishTemplateRun(run.ID, owner, template.RunFailed, task.Error)
		}
	}
	tmpl, err := s.templates.RunTemplate(opCtx, run.TemplateID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		tmpl = nil
		err = nil
	}
	if err != nil {
		return err
	}
	if tmpl == nil || tmpl.Enabled != 1 || tmpl.ReviewStatus != template.ReviewApproved {
		if err := s.closePendingTemplateTask(opCtx, task, "自动任务:模板已停用或修改"); err != nil {
			return err
		}
		return s.finishTemplateRun(run.ID, owner, template.RunSkipped, "模板已停用或修改")
	}
	if err := s.ensureMetricUsable(tmpl.TenantID); err != nil {
		if closeErr := s.closePendingTemplateTask(opCtx, task, "自动任务:企业测评能力不可用"); closeErr != nil {
			return closeErr
		}
		return s.finishTemplateRun(run.ID, owner, template.RunSkipped, err.Error())
	}
	if run.Attempts > template.MaxRunAttempts() {
		if err := s.closePendingTemplateTask(opCtx, task, "自动任务:多次中断，已停止"); err != nil {
			return err
		}
		return s.finishTemplateRun(run.ID, owner, template.RunFailed, "多次中断准备任务")
	}
	if task == nil {
		in := templateTaskInput(tmpl, run.ID)
		task, err = s.CreateTask(opCtx, in)
		if err != nil {
			// The task insert may have committed before its response was lost.
			task, _ = s.templateTask(opCtx, run)
			if task == nil {
				return err
			}
		}
		if err := s.templates.AttachTask(opCtx, run.ID, owner, task.ID); err != nil {
			return err
		}
	}
	questions, err := s.repo.ListQuestions(opCtx, task.ID)
	if err != nil {
		return err
	}
	if len(questions) == 0 {
		genCtx, cancelGen := context.WithDeadline(opCtx, deadline.Add(-10*time.Second))
		_, err := s.GenerateQuestions(genCtx, tmpl.TenantID, task.ID)
		cancelGen()
		if err != nil {
			if closeErr := s.closePendingTemplateTask(opCtx, task, formatQuestionGenTaskError(err)); closeErr != nil {
				return closeErr
			}
			return s.finishTemplateRun(run.ID, owner, template.RunFailed, err.Error())
		}
	}
	// A template may have been edited while the LLM generated questions.
	current, err := s.templates.RunTemplate(opCtx, run.TemplateID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		current = nil
		err = nil
	}
	if err != nil {
		return err
	}
	if current == nil || current.Enabled != 1 || current.ReviewStatus != template.ReviewApproved {
		if err := s.closePendingTemplateTask(opCtx, task, "自动任务:模板已停用或修改"); err != nil {
			return err
		}
		return s.finishTemplateRun(run.ID, owner, template.RunSkipped, "模板已停用或修改")
	}
	if err := s.StartTask(opCtx, task.TenantID, task.ID); err != nil {
		stored, getErr := s.repo.GetTask(opCtx, task.TenantID, task.ID)
		if getErr != nil {
			return getErr
		}
		if stored.Status != TaskStatusPending {
			queries, queryErr := s.repo.ListQueriesByTask(opCtx, task.ID)
			if queryErr != nil {
				return queryErr
			}
			if len(queries) > 0 {
				return s.finishTemplateRun(run.ID, owner, template.RunEnqueued, "")
			}
		}
		if closeErr := s.closePendingTemplateTask(opCtx, task, "自动任务:启动失败 "+err.Error()); closeErr != nil {
			return closeErr
		}
		return s.finishTemplateRun(run.ID, owner, template.RunFailed, err.Error())
	}
	return s.finishTemplateRun(run.ID, owner, template.RunEnqueued, "")
}
