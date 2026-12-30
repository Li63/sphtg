// Package articleshortvideo manages the one-to-one short-video copy derived
// from an article. All reads and writes are tenant scoped.
package articleshortvideo

import (
	"encoding/json"
	"errors"
	"strings"
	"time"

	mysqldriver "github.com/go-sql-driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	StatusGenerating = "generating"
	StatusReady      = "ready"
	StatusFailed     = "failed"

	generationLease = 5 * time.Minute
)

var (
	ErrNotFound          = errors.New("short video script not found")
	ErrAlreadyExists     = errors.New("short video script already exists")
	ErrGenerationRunning = errors.New("short video script generation is running")
	ErrGenerationLost    = errors.New("short video script generation lease lost")
)

type Script struct {
	ID           int64           `gorm:"primaryKey" json:"id"`
	TenantID     int64           `gorm:"not null" json:"-"`
	ArticleID    int64           `gorm:"not null" json:"article_id"`
	TemplateKey  string          `gorm:"size:50;not null;default:'short_video_qa'" json:"template_key"`
	TemplateName string          `gorm:"size:120;not null;default:'问答解析型短视频文案'" json:"template_name"`
	ContentType  string          `gorm:"size:30;not null;default:'short_video'" json:"content_type"`
	Status       string          `gorm:"size:20;not null;default:'generating'" json:"status"`
	Title        string          `gorm:"size:200;not null;default:''" json:"title"`
	Tags         json.RawMessage `gorm:"type:json" json:"tags"`
	Description  string          `gorm:"size:500;not null;default:''" json:"description"`
	Body         string          `gorm:"type:mediumtext;not null" json:"body"`
	BillRefID    int64           `gorm:"not null;default:0" json:"-"`
	LastError    string          `gorm:"size:500;not null;default:''" json:"-"`
	GeneratedBy  int64           `gorm:"not null;default:0" json:"-"`
	UpdatedBy    int64           `gorm:"not null;default:0" json:"-"`
	GeneratedAt  *time.Time      `json:"generated_at,omitempty"`
	CreatedAt    time.Time       `json:"created_at"`
	UpdatedAt    time.Time       `json:"updated_at"`
}

func (Script) TableName() string { return "article_short_video_scripts" }

type ContentInput struct {
	Title       string
	Tags        json.RawMessage
	Description string
	Body        string
	UpdatedBy   int64
}

type TemplateSelection struct {
	Key         string
	Name        string
	ContentType string
}

type StatusInfo struct {
	Status      string
	TemplateKey string
	ContentType string
}

type WorkbenchListItem struct {
	ArticleID    int64     `json:"article_id"`
	ArticleTitle string    `json:"article_title"`
	Title        string    `json:"title"`
	UpdatedAt    time.Time `json:"updated_at"`
}

type WorkbenchScript struct {
	WorkbenchListItem
	Tags        json.RawMessage `json:"tags"`
	Description string          `json:"description"`
	Body        string          `json:"body"`
}

type Service struct {
	db  *gorm.DB
	now func() time.Time
}

func NewService(db *gorm.DB) *Service {
	return &Service{db: db, now: time.Now}
}

func (s *Service) scoped(tenantID int64) *gorm.DB {
	return s.db.Where("tenant_id = ?", tenantID)
}

// BeginGeneration atomically claims the one generation slot for an article.
// Ready rows are immutable through this path. Failed rows and stale generating
// rows can be reclaimed with a new bill reference.
func (s *Service) BeginGeneration(tenantID, articleID, userID, billRefID int64, selection TemplateSelection) error {
	if tenantID <= 0 || articleID <= 0 || billRefID <= 0 ||
		strings.TrimSpace(selection.Key) == "" || strings.TrimSpace(selection.Name) == "" ||
		strings.TrimSpace(selection.ContentType) == "" {
		return ErrNotFound
	}
	now := s.now().UTC()
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var row Script
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("tenant_id = ? AND article_id = ?", tenantID, articleID).
			First(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			row = Script{
				TenantID: tenantID, ArticleID: articleID, Status: StatusGenerating,
				TemplateKey: selection.Key, TemplateName: selection.Name, ContentType: selection.ContentType,
				Tags: json.RawMessage("[]"), BillRefID: billRefID,
				GeneratedBy: userID, UpdatedBy: userID, CreatedAt: now, UpdatedAt: now,
			}
			if createErr := tx.Create(&row).Error; createErr != nil {
				var mysqlErr *mysqldriver.MySQLError
				if errors.As(createErr, &mysqlErr) && mysqlErr.Number == 1062 {
					return ErrGenerationRunning
				}
				return createErr
			}
			return nil
		}
		if err != nil {
			return err
		}
		switch row.Status {
		case StatusReady:
			return ErrAlreadyExists
		case StatusGenerating:
			if row.UpdatedAt.After(now.Add(-generationLease)) {
				return ErrGenerationRunning
			}
		}
		return tx.Model(&Script{}).
			Where("id = ?", row.ID).
			Updates(map[string]any{
				"template_key": selection.Key, "template_name": selection.Name,
				"content_type": selection.ContentType,
				"status":       StatusGenerating, "title": "", "tags": json.RawMessage("[]"),
				"description": "", "body": "", "bill_ref_id": billRefID,
				"last_error": "", "generated_by": userID, "updated_by": userID,
				"generated_at": nil, "updated_at": now,
			}).Error
	})
	return err
}

func (s *Service) MarkFailed(tenantID, articleID, billRefID int64, message string) error {
	message = strings.TrimSpace(message)
	runes := []rune(message)
	if len(runes) > 500 {
		message = string(runes[:500])
	}
	return s.scoped(tenantID).Model(&Script{}).
		Where("article_id = ? AND status = ? AND bill_ref_id = ?", articleID, StatusGenerating, billRefID).
		Updates(map[string]any{
			"status": StatusFailed, "last_error": message, "updated_at": s.now().UTC(),
		}).Error
}

func (s *Service) Complete(tenantID, articleID, billRefID int64, in ContentInput) error {
	now := s.now().UTC()
	res := s.scoped(tenantID).Model(&Script{}).
		Where("article_id = ? AND status = ? AND bill_ref_id = ?", articleID, StatusGenerating, billRefID).
		Updates(map[string]any{
			"status": StatusReady, "title": in.Title, "tags": in.Tags,
			"description": in.Description, "body": in.Body, "last_error": "",
			"updated_by": in.UpdatedBy, "generated_at": now, "updated_at": now,
		})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrGenerationLost
	}
	return nil
}

func (s *Service) GetReady(tenantID, articleID int64) (*Script, error) {
	var row Script
	if err := s.scoped(tenantID).
		Where("article_id = ? AND status = ?", articleID, StatusReady).
		First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if len(row.Tags) == 0 {
		row.Tags = json.RawMessage("[]")
	}
	return &row, nil
}

// Workbench reads include only the current user's ready short-video copy from live articles.
func (s *Service) ListForWorkbench(tenantID, userID int64, keyword string, page, pageSize int) ([]WorkbenchListItem, int64, error) {
	if tenantID <= 0 || userID <= 0 {
		return nil, 0, ErrNotFound
	}
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 50 {
		pageSize = 20
	}
	q := s.db.Table("article_short_video_scripts AS s").
		Joins("JOIN articles AS a ON a.id = s.article_id AND a.tenant_id = s.tenant_id AND a.deleted_at IS NULL").
		Where("s.tenant_id = ? AND s.generated_by = ? AND s.status = ? AND s.content_type = ?", tenantID, userID, StatusReady, "short_video")
	if keyword = strings.TrimSpace(keyword); keyword != "" {
		q = q.Where("a.title LIKE ?", "%"+keyword+"%")
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []WorkbenchListItem
	err := q.Select("s.article_id, a.title AS article_title, s.title, s.updated_at").
		Order("s.updated_at DESC, s.article_id DESC").Offset((page - 1) * pageSize).Limit(pageSize).Scan(&rows).Error
	return rows, total, err
}

func (s *Service) GetForWorkbench(tenantID, userID, articleID int64) (*WorkbenchScript, error) {
	if tenantID <= 0 || userID <= 0 || articleID <= 0 {
		return nil, ErrNotFound
	}
	var row WorkbenchScript
	err := s.db.Table("article_short_video_scripts AS s").
		Joins("JOIN articles AS a ON a.id = s.article_id AND a.tenant_id = s.tenant_id AND a.deleted_at IS NULL").
		Where("s.tenant_id = ? AND s.generated_by = ? AND s.article_id = ? AND s.status = ? AND s.content_type = ?", tenantID, userID, articleID, StatusReady, "short_video").
		Select("s.article_id, a.title AS article_title, s.title, s.tags, s.description, s.body, s.updated_at").
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if len(row.Tags) == 0 {
		row.Tags = json.RawMessage("[]")
	}
	return &row, nil
}

// UpdateReady edits only the generated content fields. TemplateKey,
// TemplateName, ContentType and generation/billing metadata are deliberately
// excluded so the template selected for an article remains immutable.
func (s *Service) UpdateReady(tenantID, articleID int64, in ContentInput) (*Script, error) {
	res := s.scoped(tenantID).Model(&Script{}).
		Where("article_id = ? AND status = ?", articleID, StatusReady).
		Updates(map[string]any{
			"title": in.Title, "tags": in.Tags, "description": in.Description,
			"body": in.Body, "updated_by": in.UpdatedBy, "updated_at": s.now().UTC(),
		})
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected == 0 {
		if _, err := s.GetReady(tenantID, articleID); err != nil {
			return nil, err
		}
	}
	return s.GetReady(tenantID, articleID)
}

// Statuses returns only rows that exist. Callers use "none" for missing IDs.
func (s *Service) Statuses(tenantID int64, articleIDs []int64) (map[int64]StatusInfo, error) {
	out := make(map[int64]StatusInfo)
	if tenantID <= 0 || len(articleIDs) == 0 {
		return out, nil
	}
	type statusRow struct {
		ArticleID   int64
		Status      string
		TemplateKey string
		ContentType string
	}
	var rows []statusRow
	if err := s.scoped(tenantID).Model(&Script{}).
		Select("article_id, status, template_key, content_type").Where("article_id IN ?", articleIDs).
		Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, row := range rows {
		out[row.ArticleID] = StatusInfo{Status: row.Status, TemplateKey: row.TemplateKey, ContentType: row.ContentType}
	}
	return out, nil
}
