package article

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

type dryRunConnPool struct{}

func (dryRunConnPool) PrepareContext(context.Context, string) (*sql.Stmt, error) { return nil, nil }
func (dryRunConnPool) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, nil
}
func (dryRunConnPool) QueryContext(context.Context, string, ...any) (*sql.Rows, error) {
	return nil, nil
}
func (dryRunConnPool) QueryRowContext(context.Context, string, ...any) *sql.Row { return nil }

func TestResolveGenerationStatus(t *testing.T) {
	tests := []struct {
		name     string
		explicit string
		model    string
		status   string
		want     string
	}{
		{name: "manual article", status: StatusApproved, want: GenerationStatusNone},
		{name: "successful ai article", model: "model-a", status: StatusApproved, want: GenerationStatusSucceeded},
		{name: "retained ai draft", model: "model-a", status: StatusDraft, want: GenerationStatusNeedsReview},
		{name: "explicit billing hold", explicit: GenerationStatusBillingHold, model: "model-a", status: StatusDraft, want: GenerationStatusBillingHold},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := resolveGenerationStatus(tt.explicit, tt.model, tt.status); got != tt.want {
				t.Fatalf("resolveGenerationStatus() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestApplyListFiltersGenerationStatus(t *testing.T) {
	db, err := gorm.Open(mysql.New(mysql.Config{
		SkipInitializeWithVersion: true,
		Conn:                      dryRunConnPool{},
	}), &gorm.Config{DryRun: true})
	if err != nil {
		t.Fatalf("open dry-run gorm db: %v", err)
	}

	var rows []Article
	stmt := applyListFilters(db.Model(&Article{}).Where("tenant_id = ?", int64(7)), ListOpts{
		TenantID:         7,
		GenerationStatus: GenerationStatusNeedsReview,
	}).Find(&rows).Statement

	sqlStr := stmt.SQL.String()
	if !strings.Contains(sqlStr, "generation_status = ?") {
		t.Fatalf("expected generation_status filter in SQL, got: %s", sqlStr)
	}
	if strings.Contains(sqlStr, " AND status = ?") {
		t.Fatalf("did not expect status filter in SQL when Status is empty, got: %s", sqlStr)
	}
	found := false
	for _, v := range stmt.Vars {
		if s, ok := v.(string); ok && s == GenerationStatusNeedsReview {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected %q in SQL vars, got %#v", GenerationStatusNeedsReview, stmt.Vars)
	}
}

func TestApplyListFiltersExcludeGenerationStatus(t *testing.T) {
	db, err := gorm.Open(mysql.New(mysql.Config{
		SkipInitializeWithVersion: true,
		Conn:                      dryRunConnPool{},
	}), &gorm.Config{DryRun: true})
	if err != nil {
		t.Fatalf("open dry-run gorm db: %v", err)
	}

	var rows []Article
	stmt := applyListFilters(db.Model(&Article{}).Where("tenant_id = ?", int64(7)), ListOpts{
		TenantID:                7,
		ExcludeGenerationStatus: GenerationStatusNeedsReview,
	}).Find(&rows).Statement

	sqlStr := stmt.SQL.String()
	if !strings.Contains(sqlStr, "generation_status <> ?") {
		t.Fatalf("expected generation_status exclusion in SQL, got: %s", sqlStr)
	}
	found := false
	for _, v := range stmt.Vars {
		if s, ok := v.(string); ok && s == GenerationStatusNeedsReview {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected %q in SQL vars, got %#v", GenerationStatusNeedsReview, stmt.Vars)
	}
}
