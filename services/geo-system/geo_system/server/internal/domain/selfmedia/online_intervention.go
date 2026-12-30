package selfmedia

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/domain/publish"
	"github.com/yuanxujie/geo-system/internal/infra/pybrowser"
)

var (
	ErrRecordNotRunning       = errors.New("发布记录未在执行中")
	ErrInterventionNotAllowed = errors.New("当前发布任务不允许人工介入")
	ErrFinalSubmitLocked      = errors.New("已进入最终提交，不能人工介入")
	ErrEngineUnsupported      = errors.New("当前发布引擎不支持人工介入")
	ErrInterventionTimeout    = errors.New("人工介入已超时")
	ErrPublishSessionNotFound = errors.New("发布会话不存在或已结束")
	ErrAttemptMismatch        = errors.New("发布轮次已变更")
)

type OnlineInterventionResult = pybrowser.PublishInterventionResult

func onlineInterventionAllowed(rec publish.Record) bool {
	var ex recordExtra
	return rec.ExecutionChannel == publish.ExecutionOnline && json.Unmarshal(rec.Extra, &ex) == nil && ex.AllowManualIntervention
}

func onlineInterventionBudget(rec publish.Record) time.Duration {
	if onlineInterventionAllowed(rec) {
		return manualInterventionBudget
	}
	return 0
}

func (s *Service) IsRecordViewerInteractive(recordID int64) bool {
	s.viewerMu.RLock()
	defer s.viewerMu.RUnlock()
	return s.viewerInteractive[recordID]
}

func (s *Service) setRecordViewerInteractive(recordID int64, interactive bool) bool {
	s.viewerMu.Lock()
	defer s.viewerMu.Unlock()
	if !interactive {
		delete(s.viewerInteractive, recordID)
		if _, pending := s.interventionPending[recordID]; pending {
			s.interventionPending[recordID] = false
		}
		return true
	}
	if valid, pending := s.interventionPending[recordID]; pending && !valid {
		return false
	}
	if s.viewerInteractive == nil {
		s.viewerInteractive = make(map[int64]bool)
	}
	s.viewerInteractive[recordID] = true
	return true
}

func (s *Service) PauseOnlineIntervention(ctx context.Context, tenantID, recordID, userID int64) (OnlineInterventionResult, error) {
	return s.setOnlineIntervention(ctx, tenantID, recordID, "pause")
}

func (s *Service) ResumeOnlineIntervention(ctx context.Context, tenantID, recordID, userID int64) (OnlineInterventionResult, error) {
	return s.setOnlineIntervention(ctx, tenantID, recordID, "resume")
}

func (s *Service) interventionRecord(tenantID, recordID int64) (*publish.Record, error) {
	rec, err := s.GetRecord(tenantID, recordID)
	if err != nil {
		return nil, err
	}
	if rec.Status != publish.StatusRunning {
		return nil, ErrRecordNotRunning
	}
	var ex recordExtra
	if rec.ExecutionChannel != publish.ExecutionOnline || json.Unmarshal(rec.Extra, &ex) != nil || !ex.AllowManualIntervention {
		return nil, ErrInterventionNotAllowed
	}
	if rec.FinalSubmitStartedAt != nil || strings.TrimSpace(ex.SubmitState) != "" {
		return nil, ErrFinalSubmitLocked
	}
	if s.GetRecordPage(recordID) != nil || s.pyClient == nil {
		return nil, ErrEngineUnsupported
	}
	return rec, nil
}

func interventionError(err error) error {
	if apiErr, ok := pybrowser.AsAPIError(err); ok {
		switch apiErr.Code {
		case pybrowser.CodePublishSessionNotFound:
			return ErrPublishSessionNotFound
		case pybrowser.CodeInterventionNotAllowed:
			return ErrInterventionNotAllowed
		case pybrowser.CodeFinalSubmitLocked:
			return ErrFinalSubmitLocked
		case pybrowser.CodeAttemptMismatch:
			return ErrAttemptMismatch
		case pybrowser.CodeInterventionTimeout:
			return ErrInterventionTimeout
		}
	}
	return err
}

func (s *Service) setOnlineIntervention(ctx context.Context, tenantID, recordID int64, action string) (OnlineInterventionResult, error) {
	var empty OnlineInterventionResult
	rec, err := s.interventionRecord(tenantID, recordID)
	if err != nil {
		return empty, err
	}
	pause := action == "pause"
	from, to, step := "manual", "agent", "人工介入已结束，继续自动发布"
	if pause {
		from, to, step = "agent", "manual", "人工介入中（自动执行已暂停）"
	}
	if rec.ControlMode != from {
		return empty, ErrInterventionNotAllowed
	}
	s.viewerMu.Lock()
	if _, pending := s.interventionPending[recordID]; pending {
		s.viewerMu.Unlock()
		return empty, ErrInterventionNotAllowed
	}
	if s.interventionPending == nil {
		s.interventionPending = make(map[int64]bool)
	}
	wasInteractive := s.viewerInteractive[recordID]
	s.interventionPending[recordID] = true
	if !pause {
		// Resume: stop forwarding viewer input immediately before asking pybrowser to resume.
		delete(s.viewerInteractive, recordID)
	}
	s.viewerMu.Unlock()
	defer func() {
		s.viewerMu.Lock()
		delete(s.interventionPending, recordID)
		s.viewerMu.Unlock()
	}()

	sid := strconv.FormatInt(recordID, 10)
	compensateResume := func() {
		compCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = s.pyClient.SetPublishIntervention(compCtx, sid, rec.AttemptID, "resume")
		s.setRecordViewerInteractive(recordID, false)
	}

	result, err := s.pyClient.SetPublishIntervention(ctx, sid, rec.AttemptID, action)
	if err != nil {
		mapped := interventionError(err)
		// Transport/timeout uncertainty: query pybrowser's actual state to reconcile
		// so a lost response after pybrowser applied pause/resume never splits state.
		var apiErr *pybrowser.APIError
		if errors.As(err, &apiErr) && (apiErr.TransportAmbiguous || apiErr.Code == pybrowser.CodePlatformDown) {
			reconcileCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			statusRes, statusErr := s.pyClient.SetPublishIntervention(reconcileCtx, sid, rec.AttemptID, "status")
			cancel()
			if statusErr == nil && statusRes.OK && statusRes.ControlMode == to && statusRes.Readonly != pause {
				result = statusRes
				err = nil
			}
		}
		if err != nil {
			if !pause && wasInteractive &&
				!errors.Is(mapped, ErrPublishSessionNotFound) &&
				!errors.Is(mapped, ErrFinalSubmitLocked) &&
				!errors.Is(mapped, ErrInterventionTimeout) {
				// pybrowser did not resume; restore interactive input so the operator is not locked out.
				s.setRecordViewerInteractive(recordID, true)
			}
			return empty, mapped
		}
	}
	if !result.OK || result.ControlMode != to || result.Readonly == pause {
		if pause {
			compensateResume()
		}
		return empty, ErrInterventionNotAllowed
	}
	now := time.Now()
	updates := map[string]any{
		"control_mode": to, "current_step": step, "updated_at": now,
		"extra": gorm.Expr("JSON_SET(extra, '$.current_step', ?)", step),
	}
	if pause {
		updates["manual_intervention_at"] = now
	}
	applyDB := func() *gorm.DB {
		q := s.db.Model(&publish.Record{}).
			Where("id = ? AND tenant_id = ? AND status = ? AND attempt_id = ?", recordID, tenantID, publish.StatusRunning, rec.AttemptID).
			Where("execution_channel = ? AND control_mode = ?", publish.ExecutionOnline, from).
			Where("JSON_UNQUOTE(JSON_EXTRACT(extra, '$.allow_manual_intervention')) = 'true'")
		if pause {
			q = q.Where("final_submit_started_at IS NULL").
				Where("TRIM(COALESCE(JSON_UNQUOTE(JSON_EXTRACT(extra, '$.submit_state')), '')) = ''")
		}
		return q.Updates(updates)
	}
	res := applyDB()
	if res.Error != nil && !pause {
		// pybrowser has already resumed; retry DB sync once before giving up so
		// control_mode does not remain stuck on 'manual' on transient DB errors.
		res = applyDB()
	}
	if res.Error != nil {
		if pause {
			compensateResume()
		}
		return empty, res.Error
	}
	if res.RowsAffected != 1 {
		if pause {
			compensateResume()
		}
		current, err := s.interventionRecord(tenantID, recordID)
		if err != nil {
			return empty, err
		}
		if current.AttemptID != rec.AttemptID {
			return empty, ErrAttemptMismatch
		}
		return empty, ErrInterventionNotAllowed
	}
	if pause && !s.setRecordViewerInteractive(recordID, true) {
		compensateResume()
		_ = s.db.Model(&publish.Record{}).
			Where("id = ? AND tenant_id = ? AND status = ? AND attempt_id = ?", recordID, tenantID, publish.StatusRunning, rec.AttemptID).
			Updates(map[string]any{"control_mode": "agent", "updated_at": time.Now()}).Error
		return empty, ErrFinalSubmitLocked
	}
	return result, nil
}
