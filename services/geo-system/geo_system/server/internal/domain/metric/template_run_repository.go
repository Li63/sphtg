package metric

import (
	"context"
	"errors"
	"gorm.io/gorm"
)

func (r *Repository) FindTaskByTemplateRun(ctx context.Context, tenantID, runID int64) (*Task, error) {
	var task Task
	err := r.db.WithContext(ctx).Where("tenant_id = ? AND template_run_id = ?", tenantID, runID).Take(&task).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &task, nil
}
