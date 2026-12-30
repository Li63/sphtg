// Package prompt 管理提示词模板。
//
// 设计:
//   - tenant_id=0 + owner_agent_id=0:平台系统级共享模板,由 super_admin 维护
//   - tenant_id=0 + owner_agent_id>0:中心代理自建模板(迁移 0160),仅对该代理名下企业的
//     模板中心可见/可拉取;联邦下发节点仅限平台模板
//   - tenant_id>0:租户私有模板,由 org_admin 维护
//   - is_system=1 的模板不可删(只能 disabled)
//   - code 字段稳定标识系统模板(如 article_main_v1),业务层用 code 而非 ID 引用
package prompt

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/pkg/seqno"
)

const (
	// ArticleRewritePromptCode is the platform-owned, internal prompt used by
	// the optional second article-generation pass. It is deliberately excluded
	// from the normal prompt marketplace and can only be edited through its
	// dedicated admin endpoint.
	ArticleRewritePromptCode = "article_llm_rewrite_v1"
	// ArticleRewriteDraftVariable is the only runtime placeholder supported by
	// the managed article rewrite prompt. Generation resolves it to the
	// separately supplied <article_draft> data block instead of interpolating
	// untrusted article text into the system message.
	ArticleRewriteDraftVariable = "{{待优化初稿}}"
	articleRewriteMaxRunes      = 20000

	articleConversionPromptPrefix    = "article_conversion_"
	articleConversionCustomKeyPrefix = "custom_"
	articleConversionPromptMaxRunes  = 20000
)

// ArticleConversionPromptDefinition binds the stable enterprise-facing
// template key to its platform-owned prompt_templates code. The key is safe to
// expose to portal users; the code and prompt body remain server-side only.
type ArticleConversionPromptDefinition struct {
	Key  string
	Code string
}

var articleConversionPromptDefinitions = []ArticleConversionPromptDefinition{
	{Key: "short_video_qa", Code: articleConversionPromptPrefix + "short_video_qa_v1"},
	{Key: "xiaohongshu_avoidance", Code: articleConversionPromptPrefix + "xiaohongshu_avoidance_v1"},
	{Key: "xiaohongshu_tutorial", Code: articleConversionPromptPrefix + "xiaohongshu_tutorial_v1"},
	{Key: "xiaohongshu_insight", Code: articleConversionPromptPrefix + "xiaohongshu_insight_v1"},
}

// ArticleConversionPromptSeed supplies the immutable template metadata and its
// initial prompt. EnsureArticleConversionPrompts only inserts missing rows, so
// a platform administrator's saved content is never overwritten on restart.
type ArticleConversionPromptSeed struct {
	Key         string
	Name        string
	ContentType string
	Style       string
	WordCount   string
	Content     string
}

// ArticleConversionPromptDefinitions returns a copy in the canonical portal
// display order.
func ArticleConversionPromptDefinitions() []ArticleConversionPromptDefinition {
	return append([]ArticleConversionPromptDefinition(nil), articleConversionPromptDefinitions...)
}

func ArticleConversionPromptCode(key string) (string, bool) {
	key = strings.TrimSpace(key)
	if IsCustomArticleConversionKey(key) {
		return articleConversionPromptPrefix + key, true
	}
	for _, def := range articleConversionPromptDefinitions {
		if def.Key == key {
			return def.Code, true
		}
	}
	return "", false
}

func ArticleConversionPromptKey(code string) (string, bool) {
	code = strings.TrimSpace(code)
	if strings.HasPrefix(code, articleConversionPromptPrefix) {
		key := strings.TrimPrefix(code, articleConversionPromptPrefix)
		if IsCustomArticleConversionKey(key) {
			return key, true
		}
	}
	for _, def := range articleConversionPromptDefinitions {
		if def.Code == code {
			return def.Key, true
		}
	}
	return "", false
}

// IsCustomArticleConversionKey accepts only server-generated, stable keys.
func IsCustomArticleConversionKey(key string) bool {
	if !strings.HasPrefix(key, articleConversionCustomKeyPrefix) || len(key) != len(articleConversionCustomKeyPrefix)+32 {
		return false
	}
	for _, c := range key[len(articleConversionCustomKeyPrefix):] {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func IsArticleConversionPromptCode(code string) bool {
	_, ok := ArticleConversionPromptKey(code)
	return ok
}

// InternalPromptCodes returns every platform-owned execution prompt that must
// stay out of ordinary prompt lists, marketplaces, copies and category counts.
func InternalPromptCodes() []string {
	codes := make([]string, 0, 1+len(articleConversionPromptDefinitions))
	codes = append(codes, ArticleRewritePromptCode)
	for _, def := range articleConversionPromptDefinitions {
		codes = append(codes, def.Code)
	}
	return codes
}

// IsInternalCode reports whether a prompt code is reserved for an internal
// execution contract and must not be exposed through normal prompt CRUD.
func IsInternalCode(code string) bool {
	code = strings.TrimSpace(code)
	return code == ArticleRewritePromptCode || strings.HasPrefix(code, articleConversionPromptPrefix)
}

// Template 提示词模板(对应 SQL 表 prompt_templates)。
//
// Variables 用 json.RawMessage 透传:占位符定义 [{name,default,desc}] 由前端编辑,
// 后端不解析、直接落库;生成 pipeline 取出后再做模板插值。
type Template struct {
	ID       int64  `gorm:"primaryKey" json:"id"`
	Origin   string `gorm:"-" json:"origin,omitempty"`                      // platform / agent / enterprise, portal display only
	SeqNo    int64  `gorm:"column:seq_no;not null;default:0" json:"seq_no"` // 每租户展示序号(装饰用;系统模板 tenant_id=0 不分配)
	TenantID int64  `gorm:"not null;default:0" json:"tenant_id"`
	// OwnerAgentID 0=平台;>0=中心代理自建模板(值=代理 orgs.id,迁移 0160)。仅在 tenant_id=0 上有意义:
	// 代理模板只进「该代理名下企业」的模板中心;联邦下发节点、GetByCode 均限平台模板(owner=0)。
	OwnerAgentID   int64           `gorm:"column:owner_agent_id;not null;default:0" json:"owner_agent_id"`
	Code           string          `gorm:"size:80;not null;default:''" json:"code"`
	Name           string          `gorm:"size:120;not null" json:"name"`
	Category       string          `gorm:"size:40;not null;default:''" json:"category"`
	ArticleType    string          `gorm:"size:40;not null;default:''" json:"article_type"`
	Industry       string          `gorm:"size:60;not null;default:''" json:"industry"`
	WordCountRange string          `gorm:"size:40;not null;default:''" json:"word_count_range"`
	Content        string          `gorm:"type:mediumtext;not null" json:"content"`
	Variables      json.RawMessage `gorm:"type:json" json:"variables,omitempty"`
	Description    string          `gorm:"size:500;not null;default:''" json:"description"`
	IsSystem       int8            `gorm:"not null;default:0" json:"is_system"`
	// SourceSystemID >0 表示该模板是从「模板中心」(系统模板 tenant_id=0)拉取的副本,值为来源系统模板 id;0=企业自建。
	SourceSystemID int64 `gorm:"not null;default:0" json:"source_system_id"`
	// ContentLocked 1=接口对企业/代理屏蔽 content;本地仍存 content 供生成使用。
	// 模板中心拉取副本(source_system_id>0)必须锁定,防止平台/代理模板正文被查看或复刻。
	// ContentEncrypted 与本字段正交:明文副本同样需要视图锁,密文副本还需走中心解密兼容链路。
	ContentLocked int8 `gorm:"not null;default:0" json:"content_locked"`
	// ContentEncrypted 1=Content 列是中心 master_key 加密的密文(防复刻升级):节点无中心 key 解不开,
	// 生成时把密文随 LLM 调用回中心解密+插值。与 ContentLocked 分离:前者是路由信号,后者是视图信号(迁移 0093)。
	ContentEncrypted int8           `gorm:"not null;default:0" json:"content_encrypted"`
	Enabled          int8           `gorm:"not null;default:1" json:"enabled"`
	Version          int            `gorm:"not null;default:1" json:"version"`
	CreatedBy        int64          `gorm:"not null;default:0" json:"created_by"`
	CreatedAt        time.Time      `json:"created_at"`
	UpdatedAt        time.Time      `json:"updated_at"`
	DeletedAt        gorm.DeletedAt `gorm:"index" json:"-"`
}

func (Template) TableName() string { return "prompt_templates" }

// IsContentProtected reports whether a template body is protected from API
// disclosure. SourceSystemID is also authoritative so historical pulled copies
// remain protected even if their ContentLocked flag has not been backfilled.
// Protection controls visibility only; it must never make a template
// unavailable to the server-side generation pipeline.
func IsContentProtected(t *Template) bool {
	return t != nil && (t.ContentLocked == 1 || t.SourceSystemID > 0)
}

// BeforeCreate 为新模板分配每租户展示序号 seq_no(系统模板 tenant_id=0 跳过,见 pkg/seqno)。
func (t *Template) BeforeCreate(tx *gorm.DB) error {
	return seqno.Assign(tx, &t.SeqNo, t.TenantID, seqno.EntityPromptTemplates)
}

// ListOpts 列表查询参数。
type ListOpts struct {
	TenantID *int64 // nil=不限(超管视图);非 nil 强制按租户过滤
	// OwnerAgentIn 非空时按 owner_agent_id IN (...) 过滤:
	//   [0]            平台模板(超管模板中心管理页 / 联邦导出)
	//   [agentID]      某代理的自建模板(代理模板中心管理页)
	//   [0, agentID]   企业模板中心 = 平台模板 + 本企业所属代理的模板
	OwnerAgentIn []int64
	Category     string
	Keyword      string
	Enabled      *int8
	ExcludeCodes []string
	Page         int
	PageSize     int
}

// Service 提示词域服务。
type Service struct {
	db *gorm.DB
	// nil on independent nodes, which retain their existing pull workflow.
	sharedPlatformAllowed func(tenantID int64) bool
}

func NewService(db *gorm.DB) *Service { return &Service{db: db} }

func (s *Service) SetSharedPlatformAllowed(fn func(int64) bool) { s.sharedPlatformAllowed = fn }

func (s *Service) IsCenter() bool { return s.sharedPlatformAllowed != nil }

// RemoveLegacyPlatformCopies runs only on the center. Existing references are
// intentionally left untouched and will fail validation until reconfigured.
func (s *Service) RemoveLegacyPlatformCopies() (int64, error) {
	if !s.IsCenter() {
		return 0, nil
	}
	var removed int64
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var platformIDs []int64
		if err := tx.Unscoped().Model(&Template{}).Where("tenant_id = 0 AND owner_agent_id = 0 AND source_system_id = 0").Pluck("id", &platformIDs).Error; err != nil {
			return err
		}
		if len(platformIDs) == 0 {
			return nil
		}
		var agentCopyIDs []int64
		if err := tx.Unscoped().Model(&Template{}).Where("tenant_id = 0 AND owner_agent_id > 0 AND source_system_id IN ?", platformIDs).Pluck("id", &agentCopyIDs).Error; err != nil {
			return err
		}
		sourceIDs := append(platformIDs, agentCopyIDs...)
		if res := tx.Unscoped().Where("tenant_id > 0 AND source_system_id IN ?", sourceIDs).Delete(&Template{}); res.Error != nil {
			return res.Error
		} else {
			removed += res.RowsAffected
		}
		if len(agentCopyIDs) > 0 {
			if res := tx.Unscoped().Where("id IN ?", agentCopyIDs).Delete(&Template{}); res.Error != nil {
				return res.Error
			} else {
				removed += res.RowsAffected
			}
		}
		return nil
	})
	return removed, err
}

func (s *Service) CanUseForTenant(t *Template, tenantID int64) bool {
	if t == nil || t.Enabled != 1 || IsInternalCode(t.Code) {
		return false
	}
	if t.TenantID == tenantID && tenantID > 0 {
		return true
	}
	if t.TenantID == 0 && t.OwnerAgentID == 0 {
		return s.sharedPlatformAllowed == nil || s.sharedPlatformAllowed(tenantID)
	}
	return false
}

// ListPortal presents platform originals and enterprise-owned rows in one list on
// the center. Nodes retain the existing enterprise-copy behavior.
func (s *Service) ListPortal(tenantID int64, opts ListOpts) ([]Template, int64, error) {
	if s.sharedPlatformAllowed == nil {
		opts.TenantID = &tenantID
		rows, total, err := s.List(opts)
		for i := range rows {
			rows[i].Origin = "enterprise"
		}
		return rows, total, err
	}
	q := s.db.Model(&Template{}).Where("code NOT IN ? AND code NOT LIKE ?", InternalPromptCodes(), articleConversionPromptPrefix+articleConversionCustomKeyPrefix+"%")
	if s.sharedPlatformAllowed(tenantID) {
		q = q.Where("tenant_id = ? OR (tenant_id = 0 AND owner_agent_id = 0 AND enabled = 1)", tenantID)
	} else {
		q = q.Where("tenant_id = ?", tenantID)
	}
	if opts.Category == UncategorizedKey {
		q = q.Where("category = ''")
	} else if opts.Category != "" {
		q = q.Where("category = ?", opts.Category)
	}
	if k := strings.TrimSpace(opts.Keyword); k != "" {
		like := "%" + k + "%"
		q = q.Where("name LIKE ? OR description LIKE ?", like, like)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	if opts.Page <= 0 {
		opts.Page = 1
	}
	if opts.PageSize <= 0 || opts.PageSize > 200 {
		opts.PageSize = 20
	}
	var rows []Template
	err := q.Order("CASE WHEN tenant_id = 0 THEN 0 ELSE 1 END, id DESC").Offset((opts.Page - 1) * opts.PageSize).Limit(opts.PageSize).Find(&rows).Error
	for i := range rows {
		rows[i].Origin = "enterprise"
		if rows[i].TenantID == 0 {
			rows[i].Origin = "platform"
		} else if rows[i].SourceSystemID > 0 {
			rows[i].Origin = "agent"
		}
	}
	return rows, total, err
}

// Create 新建。
func (s *Service) Create(t *Template) error {
	if IsInternalCode(t.Code) {
		return errors.New("reserved prompt code")
	}
	t.Name = strings.TrimSpace(t.Name)
	t.Content = strings.TrimSpace(t.Content)
	t.Category = strings.TrimSpace(t.Category)
	if t.Name == "" || t.Content == "" {
		return errors.New("name and content required")
	}
	if t.Version == 0 {
		t.Version = 1
	}
	if t.Enabled == 0 {
		t.Enabled = 1
	}
	return s.db.Create(t).Error
}

// Update 更新允许的字段;系统模板的 is_system / code 不可改。
func (s *Service) Update(t *Template) error {
	if t.ID == 0 {
		return errors.New("id required")
	}
	if err := s.rejectInternalPromptID(t.ID); err != nil {
		return err
	}
	// 注意:content_locked / source_system_id 故意不在下面的更新白名单内 —— 锁定态与来源标记由系统管理,
	// 不允许经业务更新改写。否则企业/代理可自行解锁拉取副本并读取平台模板正文；密文副本还会
	// 因正文被覆盖而破坏「回中心解密」兼容链路。改动此 map 前必须保留这一约束。
	updates := map[string]any{
		"name":             t.Name,
		"category":         strings.TrimSpace(t.Category),
		"article_type":     t.ArticleType,
		"industry":         t.Industry,
		"word_count_range": t.WordCountRange,
		"content":          t.Content,
		"variables":        t.Variables,
		"description":      t.Description,
		"enabled":          t.Enabled,
		"version":          gorm.Expr("version + 1"),
		"updated_at":       time.Now(),
	}
	return s.db.Model(&Template{}).Where("id = ?", t.ID).Updates(updates).Error
}

// SetEnabled 启停。
func (s *Service) SetEnabled(id int64, enabled int8) error {
	if err := s.rejectInternalPromptID(id); err != nil {
		return err
	}
	return s.db.Model(&Template{}).Where("id = ?", id).Updates(map[string]any{
		"enabled":    enabled,
		"updated_at": time.Now(),
	}).Error
}

func (s *Service) rejectInternalPromptID(id int64) error {
	if id <= 0 {
		return errors.New("id required")
	}
	var row struct {
		Code string
	}
	if err := s.db.Model(&Template{}).Select("code").Where("id = ?", id).Take(&row).Error; err != nil {
		return err
	}
	if IsInternalCode(row.Code) {
		return errors.New("reserved prompt must use dedicated management API")
	}
	return nil
}

// Delete 软删。系统模板不可删。
func (s *Service) Delete(id int64) error {
	var t Template
	if err := s.db.Select("id, is_system").First(&t, id).Error; err != nil {
		return err
	}
	if t.IsSystem == 1 {
		return errors.New("system template cannot be deleted")
	}
	return s.db.Delete(&Template{}, id).Error
}

// BulkDelete 批量软删。
//
// 双重保护:
//  1. is_system=1 的内置模板永远不允许删,前端误传 id 也会被过滤
//  2. tenantID>0 时叠加 tenant_id 过滤(企业用户),tenantID<=0 时允许超管删任意租户的
//
// 返回成功删除的条数(<= len(ids))。
func (s *Service) BulkDelete(tenantID int64, ids []int64) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	q := s.db.Where("id IN ? AND is_system = ?", ids, 0)
	if tenantID > 0 {
		q = q.Where("tenant_id = ?", tenantID)
	}
	res := q.Delete(&Template{})
	return res.RowsAffected, res.Error
}

// Get 单查。
func (s *Service) Get(id int64) (*Template, error) {
	var t Template
	if err := s.db.First(&t, id).Error; err != nil {
		return nil, err
	}
	return &t, nil
}

// GetByCode 通过 code 取平台系统模板(tenant_id=0 且 owner_agent_id=0;
// 代理自建模板不允许携带 code,这里叠加过滤作纵深防御)。
func (s *Service) GetByCode(code string) (*Template, error) {
	var t Template
	if err := s.db.Where("tenant_id = 0 AND owner_agent_id = 0 AND code = ?", code).First(&t).Error; err != nil {
		return nil, err
	}
	return &t, nil
}

// GetArticleRewritePrompt returns the singleton managed rewrite prompt,
// including disabled rows. Callers that execute generation must use
// GetActiveArticleRewritePrompt instead.
func (s *Service) GetArticleRewritePrompt() (*Template, error) {
	return s.GetByCode(ArticleRewritePromptCode)
}

// GetActiveArticleRewritePrompt returns the locally available managed prompt.
// On an independent node this is the last successfully synchronized copy.
func (s *Service) GetActiveArticleRewritePrompt() (*Template, error) {
	var t Template
	err := s.db.Where(
		"tenant_id = 0 AND owner_agent_id = 0 AND code = ? AND enabled = 1",
		ArticleRewritePromptCode,
	).First(&t).Error
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// ValidateArticleRewritePrompt validates the editable quality-policy portion.
// Runtime safety and output-format constraints are appended by generation code
// and are intentionally not editable here.
func ValidateArticleRewritePrompt(content string) error {
	content = strings.TrimSpace(content)
	if content == "" {
		return errors.New("提示词内容不能为空")
	}
	if utf8.RuneCountInString(content) > articleRewriteMaxRunes {
		return errors.New("提示词内容不能超过 20000 字符")
	}
	withoutDraft := strings.ReplaceAll(content, ArticleRewriteDraftVariable, "")
	if strings.Contains(withoutDraft, "{{") || strings.Contains(withoutDraft, "}}") {
		return errors.New("二次优化提示词仅支持 {{待优化初稿}} 变量")
	}
	return nil
}

// SaveArticleRewritePrompt updates the singleton platform prompt and publishes
// it immediately. Generic prompt CRUD rejects this reserved code.
func (s *Service) SaveArticleRewritePrompt(content string, enabled bool, userID int64) (*Template, error) {
	content = strings.TrimSpace(content)
	if err := ValidateArticleRewritePrompt(content); err != nil {
		return nil, err
	}
	enabledValue := int8(0)
	if enabled {
		enabledValue = 1
	}
	var saved Template
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var existing Template
		err := tx.Where(
			"tenant_id = 0 AND owner_agent_id = 0 AND code = ?",
			ArticleRewritePromptCode,
		).First(&existing).Error
		switch {
		case err == nil:
			if err := tx.Model(&Template{}).Where("id = ?", existing.ID).Updates(map[string]any{
				"content":    content,
				"enabled":    enabledValue,
				"version":    gorm.Expr("version + 1"),
				"updated_at": time.Now(),
			}).Error; err != nil {
				return err
			}
			return tx.First(&saved, existing.ID).Error
		case errors.Is(err, gorm.ErrRecordNotFound):
			saved = Template{
				TenantID:     0,
				OwnerAgentID: 0,
				Code:         ArticleRewritePromptCode,
				Name:         "文章二次优化提示词",
				Category:     "internal",
				Content:      content,
				Description:  "平台统一管理的文章二次优化质量策略",
				IsSystem:     1,
				Enabled:      enabledValue,
				Version:      1,
				CreatedBy:    userID,
			}
			return tx.Create(&saved).Error
		default:
			return err
		}
	})
	if err != nil {
		return nil, err
	}
	return &saved, nil
}

// ImportArticleRewritePrompt synchronizes the center-owned singleton into an
// independent node. Unlike normal marketplace imports, enabled and version are
// authoritative and therefore overwritten by the center.
func (s *Service) ImportArticleRewritePrompt(src Template) (*Template, error) {
	if src.Code != ArticleRewritePromptCode || src.ID <= 0 {
		return nil, errors.New("invalid article rewrite prompt")
	}
	if src.Enabled == 1 {
		if err := ValidateArticleRewritePrompt(src.Content); err != nil {
			return nil, err
		}
	}
	var saved Template
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var existing Template
		err := tx.Where(
			"tenant_id = 0 AND owner_agent_id = 0 AND code = ?",
			ArticleRewritePromptCode,
		).First(&existing).Error
		updates := map[string]any{
			"name":              src.Name,
			"category":          "internal",
			"content":           src.Content,
			"description":       src.Description,
			"is_system":         1,
			"source_system_id":  src.ID,
			"content_locked":    1,
			"content_encrypted": 0,
			"enabled":           src.Enabled,
			"version":           src.Version,
			"updated_at":        time.Now(),
		}
		switch {
		case err == nil:
			if err := tx.Model(&Template{}).Where("id = ?", existing.ID).Updates(updates).Error; err != nil {
				return err
			}
			return tx.First(&saved, existing.ID).Error
		case errors.Is(err, gorm.ErrRecordNotFound):
			saved = Template{
				TenantID:       0,
				OwnerAgentID:   0,
				Code:           ArticleRewritePromptCode,
				Name:           src.Name,
				Category:       "internal",
				Content:        src.Content,
				Description:    src.Description,
				IsSystem:       1,
				SourceSystemID: src.ID,
				ContentLocked:  1,
				Enabled:        src.Enabled,
				Version:        src.Version,
			}
			return tx.Create(&saved).Error
		default:
			return err
		}
	})
	if err != nil {
		return nil, err
	}
	return &saved, nil
}

// PrepareNodeArticleRewritePromptCache prevents the shared seed migration from
// being mistaken for a successfully synchronized node cache. Previously
// synchronized rows (source_system_id>0) remain available for offline use.
func (s *Service) PrepareNodeArticleRewritePromptCache() error {
	return s.db.Model(&Template{}).
		Where("tenant_id = 0 AND owner_agent_id = 0 AND code = ? AND source_system_id = 0", ArticleRewritePromptCode).
		Updates(map[string]any{
			"enabled":        0,
			"content_locked": 1,
			"updated_at":     time.Now(),
		}).Error
}

// ValidateArticleConversionPrompt validates the editable template body. The
// only supported placeholder is the runtime-controlled current year token;
// article content and enterprise data are always supplied in a separate user
// message and therefore cannot be interpolated here.
func ValidateArticleConversionPrompt(content string) error {
	content = strings.TrimSpace(content)
	if content == "" {
		return errors.New("提示词内容不能为空")
	}
	if utf8.RuneCountInString(content) > articleConversionPromptMaxRunes {
		return errors.New("提示词内容不能超过 20000 字符")
	}
	withoutYear := strings.ReplaceAll(content, "{{CURRENT_YEAR}}", "")
	if strings.Contains(withoutYear, "{{") || strings.Contains(withoutYear, "}}") {
		return errors.New("转换文案提示词仅支持 {{CURRENT_YEAR}} 变量")
	}
	return nil
}

// EnsureArticleConversionPrompts inserts the platform defaults once. Existing
// rows are deliberately left untouched so saved platform configuration remains
// authoritative across upgrades and restarts.
func (s *Service) EnsureArticleConversionPrompts(seeds []ArticleConversionPromptSeed) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		for _, seed := range seeds {
			code, ok := ArticleConversionPromptCode(seed.Key)
			if !ok {
				return errors.New("unknown article conversion prompt key: " + seed.Key)
			}
			content := strings.TrimSpace(seed.Content)
			if err := ValidateArticleConversionPrompt(content); err != nil {
				return err
			}
			var count int64
			if err := tx.Model(&Template{}).Where(
				"tenant_id = 0 AND owner_agent_id = 0 AND code = ?", code,
			).Count(&count).Error; err != nil {
				return err
			}
			if count > 0 {
				continue
			}
			row := Template{
				TenantID:       0,
				OwnerAgentID:   0,
				Code:           code,
				Name:           strings.TrimSpace(seed.Name),
				Category:       "internal",
				ArticleType:    strings.TrimSpace(seed.ContentType),
				WordCountRange: strings.TrimSpace(seed.WordCount),
				Content:        content,
				Description:    strings.TrimSpace(seed.Style),
				IsSystem:       1,
				Enabled:        1,
				Version:        1,
			}
			if err := tx.Create(&row).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

// GetArticleConversionPrompts returns all managed conversion prompts,
// including disabled rows, in canonical display order.
func (s *Service) GetArticleConversionPrompts() ([]Template, error) {
	rowsByCode := make(map[string]Template, len(articleConversionPromptDefinitions))
	var rows []Template
	if err := s.db.Where(
		"tenant_id = 0 AND owner_agent_id = 0 AND (code IN ? OR code LIKE ?)",
		InternalPromptCodes()[1:], articleConversionPromptPrefix+articleConversionCustomKeyPrefix+"%",
	).Order("id ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	for i := range rows {
		rowsByCode[rows[i].Code] = rows[i]
	}
	ordered := make([]Template, 0, len(articleConversionPromptDefinitions))
	for _, def := range articleConversionPromptDefinitions {
		if row, ok := rowsByCode[def.Code]; ok {
			ordered = append(ordered, row)
		}
	}
	for _, row := range rows {
		if key, ok := ArticleConversionPromptKey(row.Code); ok && IsCustomArticleConversionKey(key) {
			ordered = append(ordered, row)
		}
	}
	return ordered, nil
}

// GetArticleConversionPrompt returns one managed conversion prompt. When
// activeOnly is true, disabled rows are treated as unavailable.
func (s *Service) GetArticleConversionPrompt(key string, activeOnly bool) (*Template, error) {
	code, ok := ArticleConversionPromptCode(key)
	if !ok {
		return nil, gorm.ErrRecordNotFound
	}
	q := s.db.Where("tenant_id = 0 AND owner_agent_id = 0 AND code = ?", code)
	if activeOnly {
		q = q.Where("enabled = 1")
	}
	var row Template
	if err := q.First(&row).Error; err != nil {
		return nil, err
	}
	return &row, nil
}

// SaveArticleConversionPrompt immediately publishes a platform edit and bumps
// the selected template version. Generic prompt CRUD rejects these records.
func (s *Service) SaveArticleConversionPrompt(key, content string, enabled bool, userID int64) (*Template, error) {
	code, ok := ArticleConversionPromptCode(key)
	if !ok {
		return nil, errors.New("转换文案模板不存在")
	}
	content = strings.TrimSpace(content)
	if err := ValidateArticleConversionPrompt(content); err != nil {
		return nil, err
	}
	enabledValue := int8(0)
	if enabled {
		enabledValue = 1
	}
	var existing Template
	if err := s.db.Where(
		"tenant_id = 0 AND owner_agent_id = 0 AND code = ?", code,
	).First(&existing).Error; err != nil {
		return nil, err
	}
	if err := s.db.Model(&Template{}).Where("id = ?", existing.ID).Updates(map[string]any{
		"content":    content,
		"enabled":    enabledValue,
		"version":    gorm.Expr("version + 1"),
		"updated_at": time.Now(),
	}).Error; err != nil {
		return nil, err
	}
	var saved Template
	if err := s.db.First(&saved, existing.ID).Error; err != nil {
		return nil, err
	}
	return &saved, nil
}

// ArticleConversionCustomFields contains the editable metadata of a custom template.
type ArticleConversionCustomFields struct {
	Name        string `json:"name"`
	ContentType string `json:"content_type"`
	Style       string `json:"style"`
	WordCount   string `json:"word_count"`
	Content     string `json:"content"`
	Enabled     bool   `json:"enabled"`
}

func validateArticleConversionCustomFields(v *ArticleConversionCustomFields) error {
	v.Name = strings.TrimSpace(v.Name)
	v.ContentType = strings.TrimSpace(v.ContentType)
	v.Style = strings.TrimSpace(v.Style)
	v.WordCount = strings.TrimSpace(v.WordCount)
	v.Content = strings.TrimSpace(v.Content)
	for _, field := range []struct {
		value string
		name  string
		max   int
	}{
		{v.Name, "模板名称", 120}, {v.ContentType, "内容大类", 30},
		{v.Style, "写作风格", 500}, {v.WordCount, "建议字数", 40},
	} {
		if field.value == "" || utf8.RuneCountInString(field.value) > field.max {
			return fmt.Errorf("%s不能为空且不能超过%d字符", field.name, field.max)
		}
	}
	return ValidateArticleConversionPrompt(v.Content)
}

func (s *Service) CreateCustomArticleConversionPrompt(v ArticleConversionCustomFields, userID int64) (*Template, error) {
	if err := validateArticleConversionCustomFields(&v); err != nil {
		return nil, err
	}
	random := make([]byte, 16)
	if _, err := rand.Read(random); err != nil {
		return nil, err
	}
	key := articleConversionCustomKeyPrefix + hex.EncodeToString(random)
	code, _ := ArticleConversionPromptCode(key)
	enabled := int8(0)
	if v.Enabled {
		enabled = 1
	}
	row := Template{TenantID: 0, OwnerAgentID: 0, Code: code, Name: v.Name,
		Category: "internal", ArticleType: v.ContentType, Description: v.Style,
		WordCountRange: v.WordCount, Content: v.Content, IsSystem: 1,
		Enabled: enabled, Version: 1, CreatedBy: userID}
	if err := s.db.Create(&row).Error; err != nil {
		return nil, err
	}
	return &row, nil
}

func (s *Service) UpdateCustomArticleConversionPrompt(key string, v ArticleConversionCustomFields) (*Template, error) {
	if !IsCustomArticleConversionKey(key) {
		return nil, errors.New("只能修改自定义文案模板")
	}
	if err := validateArticleConversionCustomFields(&v); err != nil {
		return nil, err
	}
	code, _ := ArticleConversionPromptCode(key)
	enabled := int8(0)
	if v.Enabled {
		enabled = 1
	}
	result := s.db.Model(&Template{}).Where("tenant_id = 0 AND owner_agent_id = 0 AND code = ?", code).
		Updates(map[string]any{"name": v.Name, "article_type": v.ContentType,
			"description": v.Style, "word_count_range": v.WordCount, "content": v.Content,
			"enabled": enabled, "version": gorm.Expr("version + 1"), "updated_at": time.Now()})
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	return s.GetArticleConversionPrompt(key, false)
}

func (s *Service) DeleteCustomArticleConversionPrompt(key string) error {
	if !IsCustomArticleConversionKey(key) {
		return errors.New("只能删除自定义文案模板")
	}
	code, _ := ArticleConversionPromptCode(key)
	result := s.db.Where("tenant_id = 0 AND owner_agent_id = 0 AND code = ?", code).Delete(&Template{})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

// RemoveNodeArticleConversionPromptCache removes a deleted custom template after a successful sync.
func (s *Service) RemoveNodeArticleConversionPromptCache(key string) error {
	if !IsCustomArticleConversionKey(key) {
		return errors.New("invalid custom conversion key")
	}
	code, _ := ArticleConversionPromptCode(key)
	return s.db.Where("tenant_id = 0 AND owner_agent_id = 0 AND code = ? AND source_system_id > 0", code).
		Delete(&Template{}).Error
}

// ImportArticleConversionPrompt updates one node-local protected cache row.
// Enabled and version are authoritative from the center.
func (s *Service) ImportArticleConversionPrompt(src Template) (*Template, error) {
	if src.ID <= 0 || !IsArticleConversionPromptCode(src.Code) {
		return nil, errors.New("invalid article conversion prompt")
	}
	if src.Enabled == 1 {
		if err := ValidateArticleConversionPrompt(src.Content); err != nil {
			return nil, err
		}
	}
	var saved Template
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var existing Template
		err := tx.Where(
			"tenant_id = 0 AND owner_agent_id = 0 AND code = ?", src.Code,
		).First(&existing).Error
		updates := map[string]any{
			"name":              src.Name,
			"category":          "internal",
			"article_type":      src.ArticleType,
			"word_count_range":  src.WordCountRange,
			"content":           src.Content,
			"description":       src.Description,
			"is_system":         1,
			"source_system_id":  src.ID,
			"content_locked":    1,
			"content_encrypted": 0,
			"enabled":           src.Enabled,
			"version":           src.Version,
			"updated_at":        time.Now(),
		}
		switch {
		case err == nil:
			if err := tx.Model(&Template{}).Where("id = ?", existing.ID).Updates(updates).Error; err != nil {
				return err
			}
			return tx.First(&saved, existing.ID).Error
		case errors.Is(err, gorm.ErrRecordNotFound):
			saved = src
			saved.ID = 0
			saved.SeqNo = 0
			saved.TenantID = 0
			saved.OwnerAgentID = 0
			saved.Category = "internal"
			saved.IsSystem = 1
			saved.SourceSystemID = src.ID
			saved.ContentLocked = 1
			saved.ContentEncrypted = 0
			saved.CreatedAt = time.Time{}
			saved.UpdatedAt = time.Time{}
			saved.DeletedAt = gorm.DeletedAt{}
			return tx.Create(&saved).Error
		default:
			return err
		}
	})
	if err != nil {
		return nil, err
	}
	return &saved, nil
}

// PrepareNodeArticleConversionPromptCache disables build-time defaults until
// a licensed center sync has populated them. Previously synchronized rows stay
// available for offline use.
func (s *Service) PrepareNodeArticleConversionPromptCache() error {
	return s.db.Model(&Template{}).
		Where(
			"tenant_id = 0 AND owner_agent_id = 0 AND code IN ? AND source_system_id = 0",
			InternalPromptCodes()[1:],
		).
		Updates(map[string]any{
			"enabled":        0,
			"content_locked": 1,
			"updated_at":     time.Now(),
		}).Error
}

// CopyFailure 批量复制单条失败信息。
type CopyFailure struct {
	ID     int64  `json:"id"`
	Reason string `json:"reason"`
}

// CopyToTenant 将一个模板复制到目标租户(去掉系统标识 / code,锁定 tenant_id / created_by)。
//
// 用于"模板中心 → 企业模板列表"的拉取动作。约束:
//   - 仅允许复制 tenant_id=0 的模板中心模板,防止跨租户越权读取
//   - 归属护栏:src.owner_agent_id 必须是 0(平台)或 allowedAgentID(本企业所属代理),
//     否则别家代理的模板可被任意企业按 id 猜拉(串户)
//   - 仅允许复制 enabled=1 的模板,被停用的模板不再可拉取
//   - 复制后的副本 is_system=0,code 清空(避免与系统模板 code 撞车被业务层误判)
//   - 复制后版本号重置为 1
//
// 返回新建模板。
func (s *Service) CopyToTenant(srcID int64, tenantID int64, userID int64, allowedAgentID int64) (*Template, error) {
	if tenantID <= 0 {
		return nil, errors.New("tenant_id required")
	}
	src, err := s.Get(srcID)
	if err != nil {
		return nil, err
	}
	if src.TenantID != 0 {
		return nil, errors.New("only marketplace (system) templates can be copied")
	}
	if s.IsCenter() && src.OwnerAgentID == 0 {
		return nil, errors.New("平台公共提示词已自动共享,无需拉取")
	}
	if IsInternalCode(src.Code) {
		return nil, errors.New("internal prompt cannot be copied")
	}
	if src.OwnerAgentID != 0 && src.OwnerAgentID != allowedAgentID {
		return nil, errors.New("template not available to this organization")
	}
	if src.Enabled != 1 {
		return nil, errors.New("template is disabled and cannot be copied")
	}
	dst := &Template{
		TenantID:       tenantID,
		Code:           "",
		Name:           src.Name,
		Category:       src.Category,
		ArticleType:    src.ArticleType,
		Industry:       src.Industry,
		WordCountRange: src.WordCountRange,
		Content:        src.Content,
		Variables:      src.Variables,
		Description:    src.Description,
		IsSystem:       0,
		SourceSystemID: src.ID,
		// 防复刻:企业副本保留正文供文章生成,但 Portal 接口不下发正文,只能使用不能查看/改写。
		ContentLocked: 1,
		// 透传加密标记(加密已停用,新拉取恒 0):兼容存量——节点上未重拉的密文模板被客户拉取时,
		// 副本仍是密文,生成时照旧回中心解密。
		ContentEncrypted: src.ContentEncrypted,
		Enabled:          1,
		Version:          1,
		CreatedBy:        userID,
	}
	if err := s.db.Create(dst).Error; err != nil {
		return nil, err
	}
	return dst, nil
}

// CopyToAgent 把一个【平台系统模板】复制为某中心代理的副本 —— 代理模板中心的「拉取」
// 动作(对齐节点 ImportSystemTemplates,0160 补齐)。
//
// 副本形态:tenant_id=0 + owner_agent_id=代理id(仅进该代理名下企业的模板中心)、
// source_system_id=来源、is_system=0(代理可删)、code 清空。拉取副本固定 content_locked=1:
// 正文保留用于下游生成,但代理接口不下发,只能使用不能查看/改写。
//
// 幂等刷新:该代理已拉取过同源模板(未删)→ 只刷新正文/占位符/版本,保留代理改过的
// 名称/类型/行业/描述/上下架;返回 refreshed=true。
func (s *Service) CopyToAgent(srcID, agentID, userID int64) (*Template, bool, error) {
	if s.IsCenter() {
		return nil, false, errors.New("平台公共提示词已自动共享,无需拉取")
	}
	if agentID <= 0 {
		return nil, false, errors.New("agent required")
	}
	src, err := s.Get(srcID)
	if err != nil {
		return nil, false, err
	}
	if src.TenantID != 0 || src.OwnerAgentID != 0 {
		return nil, false, errors.New("仅平台模板可拉取")
	}
	if IsInternalCode(src.Code) {
		return nil, false, errors.New("internal prompt cannot be copied")
	}
	if src.Enabled != 1 {
		return nil, false, errors.New("该模板已停用,不可拉取")
	}
	var existing Template
	ferr := s.db.Where("tenant_id = 0 AND owner_agent_id = ? AND source_system_id = ?", agentID, src.ID).
		First(&existing).Error
	if ferr == nil {
		if err := s.db.Model(&Template{}).Where("id = ?", existing.ID).Updates(map[string]any{
			"content":           src.Content,
			"variables":         src.Variables,
			"content_encrypted": src.ContentEncrypted,
			// 再次拉取只刷新正文与版本,不得解锁上游副本。
			"content_locked": 1,
			"version":        gorm.Expr("version + 1"),
			"updated_at":     time.Now(),
		}).Error; err != nil {
			return nil, false, err
		}
		fresh, err := s.Get(existing.ID)
		return fresh, true, err
	}
	if !errors.Is(ferr, gorm.ErrRecordNotFound) {
		return nil, false, ferr
	}
	dst := &Template{
		TenantID:       0,
		OwnerAgentID:   agentID,
		Code:           "",
		Name:           src.Name,
		Category:       src.Category,
		ArticleType:    src.ArticleType,
		Industry:       src.Industry,
		WordCountRange: src.WordCountRange,
		Content:        src.Content,
		Variables:      src.Variables,
		Description:    src.Description,
		IsSystem:       0,
		SourceSystemID: src.ID,
		// 防复刻:代理上游副本只能使用,正文不经代理接口下发。
		ContentLocked: 1,
		// 透传加密标记(加密已停用,新拉取恒 0):兼容存量密文模板,生成时照旧解密链兜底。
		ContentEncrypted: src.ContentEncrypted,
		Enabled:          1,
		Version:          1,
		CreatedBy:        userID,
	}
	if err := s.db.Create(dst).Error; err != nil {
		return nil, false, err
	}
	return dst, false, nil
}

// CopyManyToTenant 批量复制模板中心模板,逐条独立事务(单条失败不影响其它)。
// allowedAgentID=目标企业所属代理(0=仅平台模板可拉),见 CopyToTenant 归属护栏。
// 返回成功复制的数量与失败明细(含原 ID + 失败原因)。
func (s *Service) CopyManyToTenant(srcIDs []int64, tenantID int64, userID int64, allowedAgentID int64) (int, []CopyFailure) {
	var failed []CopyFailure
	var ok int
	for _, id := range srcIDs {
		if _, err := s.CopyToTenant(id, tenantID, userID, allowedAgentID); err != nil {
			failed = append(failed, CopyFailure{ID: id, Reason: strings.TrimSpace(err.Error())})
			continue
		}
		ok++
	}
	return ok, failed
}

// ExportSystemTemplates 导出「模板中心」平台系统模板(tenant_id=0 且 enabled=1)的全量(含正文),
// 供独立部署节点拉取到本地。
//
// 约束:
//   - 只导出 owner_agent_id=0 的平台模板:中心代理自建模板(owner>0)只服务其名下中心企业,
//     绝不经联邦下发给所有节点(0160)。
//   - 只导出 content_locked=0 的自有系统模板。中心的 tenant_id=0 系统模板恒为 0,
//     这里叠加该过滤是纵深防御:即便将来某条系统模板被人为置锁,也绝不把已锁正文经联邦再次外发。
//   - 含正文:节点本地生成与「节点客户拉取」都需要正文；导入节点后固定 content_locked=1,
//     节点代理只能使用,不能通过管理接口查看或改写正文。
func (s *Service) ExportSystemTemplates() ([]Template, error) {
	var rows []Template
	err := s.db.
		Where("tenant_id = 0 AND owner_agent_id = 0 AND enabled = 1 AND content_locked = 0 AND code NOT IN ? AND code NOT LIKE ?", InternalPromptCodes(), articleConversionPromptPrefix+articleConversionCustomKeyPrefix+"%").
		Order("id ASC").
		Find(&rows).Error
	return rows, err
}

// ImportSystemTemplates 节点把中心系统模板 upsert 到本地「模板中心」(tenant_id=0)。
//
// 落本地标记:source_system_id=中心模板id、is_system=1。
//   - 正文落本地供生成 / 供节点客户拉取(CopyToTenant 要求 src.tenant_id=0),但固定
//     content_locked=1,节点代理只能使用不能查看；是否加密由 content_encrypted 独立表达。
//   - is_system=1:上游模板不可被节点运营者删除(只能停用),与中心系统模板语义一致。
//
// 幂等键 = (tenant_id=0, source_system_id)。已存在则刷新正文/元数据,但【保留本地 enabled】——
// 节点运营者的上下架选择是本地策略,不被中心覆盖;新拉取的默认 enabled=1。
// 返回成功 upsert 的条数。
//
// 幂等仅靠应用层 SELECT-then-INSERT(无 DB 唯一约束:不能裸加 UNIQUE(tenant_id,source_system_id),
// 因租户客户经 CopyToTenant 会合法共享同一 source_system_id)。本方法由节点超管手动低频触发(前端「拉取」
// 按钮 pulling 态防同页连点),并发拉取仅理论上可生重复行(内容与上游一致,再拉刷新)。
func (s *Service) ImportSystemTemplates(rows []Template) (int, error) {
	n := 0
	err := s.db.Transaction(func(tx *gorm.DB) error {
		for i := range rows {
			src := rows[i]
			if src.ID == 0 {
				continue // 无来源 id 无法作幂等键,跳过(中心导出恒带 id)
			}
			var ex Template
			e := tx.Where("tenant_id = 0 AND source_system_id = ?", src.ID).First(&ex).Error
			switch {
			case e == nil:
				// 刷新正文 + 元数据,保留本地 enabled / seq_no(运营者上下架与展示序号不被覆盖)。
				if e2 := tx.Model(&Template{}).Where("id = ?", ex.ID).Updates(map[string]any{
					"code":             src.Code,
					"name":             src.Name,
					"category":         src.Category,
					"article_type":     src.ArticleType,
					"industry":         src.Industry,
					"word_count_range": src.WordCountRange,
					"content":          src.Content,
					"variables":        src.Variables,
					"description":      src.Description,
					// 刷新上游正文时仍保持锁定,不能因源是明文而向节点代理暴露。
					"content_locked":    1,
					"content_encrypted": src.ContentEncrypted, // 跟随中心下发(加密已停用,恒 0;重拉即把存量密文刷成明文)
					"is_system":         1,
					// version 不在刷新时自增:拉取是「与上游对齐」而非用户编辑,空刷新不应虚增版本号。
					"updated_at": time.Now(),
				}).Error; e2 != nil {
					return e2
				}
			case errors.Is(e, gorm.ErrRecordNotFound):
				dst := &Template{
					TenantID:       0,
					Code:           src.Code,
					Name:           src.Name,
					Category:       src.Category,
					ArticleType:    src.ArticleType,
					Industry:       src.Industry,
					WordCountRange: src.WordCountRange,
					Content:        src.Content,
					Variables:      src.Variables,
					Description:    src.Description,
					IsSystem:       1,
					SourceSystemID: src.ID,
					// 节点导入的上游模板固定锁定正文。
					ContentLocked:    1,
					ContentEncrypted: src.ContentEncrypted, // 跟随中心下发(加密已停用,恒 0)
					Enabled:          1,
					Version:          1,
				}
				if e2 := tx.Create(dst).Error; e2 != nil {
					return e2
				}
			default:
				return e
			}
			n++
		}
		return nil
	})
	return n, err
}

// List 分页列表。
func (s *Service) List(opts ListOpts) ([]Template, int64, error) {
	// Internal execution prompts never participate in ordinary template lists,
	// regardless of which admin/agent/portal caller constructed ListOpts.
	q := s.db.Model(&Template{}).Where("code NOT IN ? AND code NOT LIKE ?", InternalPromptCodes(), articleConversionPromptPrefix+articleConversionCustomKeyPrefix+"%")
	if opts.TenantID != nil {
		q = q.Where("tenant_id = ?", *opts.TenantID)
	}
	if len(opts.OwnerAgentIn) > 0 {
		q = q.Where("owner_agent_id IN ?", opts.OwnerAgentIn)
	}
	// UncategorizedKey 哨兵 = 只看未分类;其余非空值按分类名精确过滤(0170)。
	if opts.Category == UncategorizedKey {
		q = q.Where("category = ''")
	} else if opts.Category != "" {
		q = q.Where("category = ?", opts.Category)
	}
	if opts.Enabled != nil {
		q = q.Where("enabled = ?", *opts.Enabled)
	}
	if len(opts.ExcludeCodes) > 0 {
		q = q.Where("code NOT IN ?", opts.ExcludeCodes)
	}
	if k := strings.TrimSpace(opts.Keyword); k != "" {
		like := "%" + k + "%"
		q = q.Where("name LIKE ? OR description LIKE ?", like, like)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	if opts.Page <= 0 {
		opts.Page = 1
	}
	if opts.PageSize <= 0 || opts.PageSize > 200 {
		opts.PageSize = 20
	}
	var rows []Template
	err := q.Order("id DESC").Offset((opts.Page - 1) * opts.PageSize).Limit(opts.PageSize).Find(&rows).Error
	return rows, total, err
}
