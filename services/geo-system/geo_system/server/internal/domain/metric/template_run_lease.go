package metric

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/metric/template"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var ErrTemplateRunLeaseLost = errors.New("metric: automatic template run lease lost")

type templateRunLease struct {
	runID int64
	owner string
}
type templateRunLeaseContextKey struct{}

func withTemplateRunLease(ctx context.Context, runID int64, owner string) context.Context {
	return context.WithValue(ctx, templateRunLeaseContextKey{}, templateRunLease{runID: runID, owner: owner})
}
func templateRunLeaseFromContext(ctx context.Context) (templateRunLease, bool) {
	lease, ok := ctx.Value(templateRunLeaseContextKey{}).(templateRunLease)
	return lease, ok && lease.runID > 0 && lease.owner != ""
}

// The row lock fences an expired worker against its replacement. Callers hold
// it through the associated task/question/charge mutation transaction.
func checkTemplateRunLeaseTx(tx *gorm.DB, lease templateRunLease) error {
	var run template.Run
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", lease.runID).Take(&run).Error; err != nil {
		return err
	}
	if run.Status != template.RunWorking || run.LeaseOwner != lease.owner ||
		run.LeaseUntil == nil || !run.LeaseUntil.After(time.Now()) {
		return ErrTemplateRunLeaseLost
	}
	return nil
}

func recordTemplateQuestionCoverageTx(tx *gorm.DB, lease templateRunLease, tenantID int64, qs []*Question) error {
	seen := make(map[string]bool)
	now := time.Now()
	for _, q := range qs {
		if q == nil || len(q.SourceWords) == 0 {
			continue
		}
		var words []string
		if err := json.Unmarshal(q.SourceWords, &words); err != nil {
			return err
		}
		for _, raw := range words {
			word := capRunes(normalizeWord(raw), 255)
			if word == "" {
				continue
			}
			hash := wordHash(word)
			if seen[hash] {
				continue
			}
			seen[hash] = true
			inserted := tx.Exec(`INSERT IGNORE INTO metric_template_run_word_coverage
     (run_id, tenant_id, word_hash, word, created_at) VALUES (?, ?, ?, ?, ?)`,
				lease.runID, tenantID, hash, word, now)
			if inserted.Error != nil {
				return inserted.Error
			}
			if inserted.RowsAffected != 1 {
				continue
			}
			if err := tx.Exec(`INSERT INTO metric_keyword_coverage
     (tenant_id, word, word_hash, times, first_used_at, last_used_at, created_at, updated_at)
     VALUES (?, ?, ?, 1, ?, ?, ?, ?)
     ON DUPLICATE KEY UPDATE times = times + 1, last_used_at = VALUES(last_used_at), updated_at = VALUES(updated_at)`,
				tenantID, word, hash, now, now, now, now).Error; err != nil {
				return fmt.Errorf("record template word coverage: %w", err)
			}
		}
	}
	return nil
}

func (r *Repository) CheckTemplateRunLease(ctx context.Context, runID int64, owner string) error {
	lease := templateRunLease{runID: runID, owner: owner}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error { return checkTemplateRunLeaseTx(tx, lease) })
}
