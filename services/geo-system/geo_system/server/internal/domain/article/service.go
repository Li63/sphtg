// Package article 管理文章。
//
// 状态:
//
//	approved  →  published
//
// 企业客户自管文章不再走"提审 → 通过"流程:新建即 approved,可直接编辑/发布。
// Submit/Approve/Reject/Revert 等三段式 API 保留(向后兼容),但 UI 不再触发。
//
// 历史 draft/reviewing/rejected 数据由 migration 0033 统一升级到 approved。
//
// 多租户:所有查询经 scoped(tenantID) 强制过滤。
package article

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/pkg/articletext"
	"github.com/yuanxujie/geo-system/internal/pkg/seqno"
)

// 状态枚举。
const (
	StatusDraft     = "draft"
	StatusReviewing = "reviewing"
	StatusApproved  = "approved"
	StatusRejected  = "rejected"
	StatusPublished = "published"
)

// 生成结果状态与文章发布状态分离：文章 status 只负责“能否发布/是否已发布”，
// generation_status 负责说明 AI 生成结果是否需要人工确认或被计费门禁拦截。
const (
	GenerationStatusNone        = ""
	GenerationStatusSucceeded   = "succeeded"
	GenerationStatusNeedsReview = "needs_review"
	GenerationStatusBillingHold = "billing_hold"
)

// Article 文章模型。
type Article struct {
	ID          int64 `gorm:"primaryKey" json:"id"`
	SeqNo       int64 `gorm:"column:seq_no;not null;default:0" json:"seq_no"` // 每租户展示序号(装饰用,业务仍用 id)
	TenantID    int64 `gorm:"not null" json:"tenant_id"`
	BatchTaskID int64 `gorm:"not null;default:0" json:"batch_task_id"`
	// KeywordGroupID 生成来源关键词矩阵 id(0=手动/非矩阵生成);AI 测评只参考对应矩阵生成的文章标题。
	KeywordGroupID int64 `gorm:"not null;default:0" json:"keyword_group_id"`
	// AutomationTemplateID 产出来源自动任务模板 id(0=非自动任务产出;迁移 0168)。
	// 供「自动任务模板 → 查看产物」按列反查,替代 review_note 自由文本的字符串匹配。
	AutomationTemplateID int64 `gorm:"not null;default:0" json:"automation_template_id"`
	// 站群生成内部恢复字段，全部禁止外发。StationGroupItemID 非零时由唯一索引保证一个 item 最多落一篇文章。
	StationGroupItemID          *int64          `gorm:"column:station_group_item_id" json:"-"`
	GenerationBillRefID         int64           `gorm:"column:generation_bill_ref_id;not null;default:0" json:"-"`
	GenerationAttempt           int             `gorm:"column:generation_attempt;not null;default:0" json:"-"`
	GenerationBilledSegments    int             `gorm:"column:generation_billed_segments;not null;default:0" json:"-"`
	GenerationAttemptedSegments int             `gorm:"column:generation_attempted_segments;not null;default:0" json:"-"`
	GenerationStatus            string          `gorm:"size:24;not null;default:''" json:"generation_status"`
	Title                       string          `gorm:"size:200;not null" json:"title"`
	Slug                        string          `gorm:"size:255;not null;default:''" json:"slug"` // 站点文章详情页路径,M5 起填充;租户内 uniq(空串不计)
	CategoryID                  int64           `gorm:"not null;default:0" json:"category_id"`    // 用户自定义分类;0=未分类
	Content                     string          `gorm:"type:mediumtext;not null" json:"content"`
	ContentMD                   string          `gorm:"type:mediumtext;not null" json:"content_md"`
	Summary                     string          `gorm:"size:500;not null;default:''" json:"summary"`
	CoverURL                    string          `gorm:"size:255;not null;default:''" json:"cover_url"`
	Keywords                    json.RawMessage `gorm:"type:json" json:"keywords,omitempty"`
	// 以下为内部技术细节(prompt/模型/provider/token),严禁外泄给任何端,故 json:"-"。
	// 对外来源展示标志改为落库字段 AIGenerated(迁移 0233:默认 0=手动,历史 AI 文章回填为 1)。
	PromptSnapshot  string `gorm:"type:mediumtext;not null" json:"-"`
	ProviderID      int64  `gorm:"not null;default:0" json:"-"`
	ModelSnapshot   string `gorm:"size:120;not null;default:''" json:"-"`
	TokenPrompt     int    `gorm:"not null;default:0" json:"-"`
	TokenCompletion int    `gorm:"not null;default:0" json:"-"`
	AIGenerated     bool   `gorm:"column:ai_generated;not null;default:0" json:"ai_generated"` // 落库:0=手动(默认),1=历史 AI 生成
	// VisibleWordCount 使用与生成验收相同的“正文可见字符”口径动态计算,不落库。
	VisibleWordCount int `gorm:"-" json:"visible_word_count"`
	// ShortVideoScriptStatus 是列表接口批量补充的派生状态,不落 articles 表。
	// none/generating/ready/failed 供 portal 操作按钮切换文案与加载态。
	ShortVideoScriptStatus string         `gorm:"-" json:"short_video_script_status"`
	ConversionTemplateKey  string         `gorm:"-" json:"conversion_template_key,omitempty"`
	ConversionContentType  string         `gorm:"-" json:"conversion_content_type,omitempty"`
	CanConfirmGeneration   bool           `gorm:"-" json:"can_confirm_generation"`
	Status                 string         `gorm:"size:20;not null;default:'draft'" json:"status"`
	ReviewedBy             int64          `gorm:"not null;default:0" json:"reviewed_by"`
	ReviewedAt             *time.Time     `json:"reviewed_at,omitempty"`
	ReviewNote             string         `gorm:"size:500;not null;default:''" json:"review_note"`
	GeneratedAt            *time.Time     `json:"generated_at,omitempty"`
	CreatedBy              int64          `gorm:"not null;default:0" json:"created_by"`
	CreatedAt              time.Time      `json:"created_at"`
	UpdatedAt              time.Time      `json:"updated_at"`
	DeletedAt              gorm.DeletedAt `gorm:"index" json:"-"`
}

func (Article) TableName() string { return "articles" }

// BeforeCreate 为新文章分配每租户展示序号 seq_no(并发安全,见 pkg/seqno)。
func (a *Article) BeforeCreate(tx *gorm.DB) error {
	return seqno.Assign(tx, &a.SeqNo, a.TenantID, seqno.EntityArticles)
}

// AfterFind 补充不落库的派生展示字段(可见字数与默认短视频脚本状态)。
// AIGenerated 已在迁移 0233 改为落库字段(默认 0=手动),此处不再按 ModelSnapshot 覆盖。
func (a *Article) AfterFind(*gorm.DB) error {
	a.VisibleWordCount = articletext.VisibleCount(firstNonEmptyContent(a.ContentMD, a.Content))
	if a.ShortVideoScriptStatus == "" {
		a.ShortVideoScriptStatus = "none"
	}
	return nil
}

// ListOpts 列表查询参数。
type ListOpts struct {
	TenantID                int64
	Status                  string
	GenerationStatus        string
	ExcludeGenerationStatus string
	BatchTaskID             int64 // 0=全部, >0=按批量任务过滤
	CategoryID              int64 // 0=不限,>0=按分类过滤,负值无效
	Keyword                 string
	Page                    int
	PageSize                int
}

// Service 文章域服务。
type Service struct {
	db *gorm.DB
}

func NewService(db *gorm.DB) *Service { return &Service{db: db} }

// scoped 强制 tenant_id 过滤。
func (s *Service) scoped(tenantID int64) *gorm.DB {
	return s.db.Where("tenant_id = ?", tenantID)
}

// CreateInput 新建文章入参(单篇创作 / 生成 pipeline 写入)。
type CreateInput struct {
	TenantID       int64
	BatchTaskID    int64
	KeywordGroupID int64 // 生成来源关键词矩阵 id(0=手动/非矩阵)
	// AutomationTemplateID 产出来源自动任务模板 id(0=非自动任务)。随 INSERT 原子写入:
	// 归属不再依赖生成后的补 UPDATE(旧流程 UPDATE 失败只告警,产物成为反查不到的孤儿)。
	AutomationTemplateID        int64
	CategoryID                  int64 // 用户自定义分类;0=未分类
	StationGroupItemID          int64
	GenerationBillRefID         int64
	GenerationAttempt           int
	GenerationBilledSegments    int
	GenerationAttemptedSegments int
	GenerationStatus            string
	Title                       string
	Content                     string
	ContentMD                   string
	Summary                     string
	CoverURL                    string
	Keywords                    json.RawMessage
	PromptSnapshot              string
	ProviderID                  int64
	ModelSnapshot               string
	TokenPrompt                 int
	TokenCompletion             int
	GeneratedAt                 *time.Time
	CreatedBy                   int64
	// InitialStatus 仅生成管线用于把疑似截断结果保存为 draft;空值保持企业自管默认 approved。
	InitialStatus string
	ReviewNote    string
}

// Create 新建。tenant_id 必填,默认 status=approved(企业自管,免提审)。
//
// reviewed_by/reviewed_at 同步填充为 created_by/now —— 便于审计追溯"谁建的就是谁过的"。
//
// Slug:创建后立即生成 — 用 id + 标题安全化拼接(MakeSlug)。先 Create 拿 id,再 Update slug,
// 保证 slug 唯一(命中唯一索引 uk_tenant_slug_alive)。
func (s *Service) Create(in CreateInput) (*Article, error) {
	if in.TenantID <= 0 {
		return nil, errors.New("tenant_id required")
	}
	in.Title = strings.TrimSpace(in.Title)
	if in.Title == "" {
		return nil, errors.New("title required")
	}
	now := time.Now()
	var stationGroupItemID *int64
	if in.StationGroupItemID > 0 {
		stationGroupItemID = &in.StationGroupItemID
	}
	status := in.InitialStatus
	if status != StatusDraft {
		status = StatusApproved
	}
	generationStatus := resolveGenerationStatus(in.GenerationStatus, in.ModelSnapshot, status)
	a := &Article{
		TenantID:                    in.TenantID,
		BatchTaskID:                 in.BatchTaskID,
		KeywordGroupID:              in.KeywordGroupID,
		AutomationTemplateID:        in.AutomationTemplateID,
		CategoryID:                  in.CategoryID,
		StationGroupItemID:          stationGroupItemID,
		GenerationBillRefID:         in.GenerationBillRefID,
		GenerationAttempt:           in.GenerationAttempt,
		GenerationBilledSegments:    in.GenerationBilledSegments,
		GenerationAttemptedSegments: in.GenerationAttemptedSegments,
		GenerationStatus:            generationStatus,
		Title:                       in.Title,
		Content:                     in.Content,
		ContentMD:                   in.ContentMD,
		Summary:                     in.Summary,
		CoverURL:                    in.CoverURL,
		Keywords:                    in.Keywords,
		PromptSnapshot:              in.PromptSnapshot,
		ProviderID:                  in.ProviderID,
		ModelSnapshot:               in.ModelSnapshot,
		TokenPrompt:                 in.TokenPrompt,
		TokenCompletion:             in.TokenCompletion,
		Status:                      status,
		ReviewNote:                  in.ReviewNote,
		GeneratedAt:                 in.GeneratedAt,
		CreatedBy:                   in.CreatedBy,
	}
	if status == StatusApproved {
		a.ReviewedBy = in.CreatedBy
		a.ReviewedAt = &now
	}
	a.VisibleWordCount = articletext.VisibleCount(firstNonEmptyContent(a.ContentMD, a.Content))
	if err := s.db.Create(a).Error; err != nil {
		return nil, err
	}
	// 立即生成 slug 并落库(若有冲突,加 -N 重试)
	a.Slug = MakeSlug(a.ID, in.Title)
	if err := s.db.Model(&Article{}).Where("id = ?", a.ID).Update("slug", a.Slug).Error; err != nil {
		// slug 失败不致命:留空,后续可通过 portal 手动重生成
		a.Slug = ""
	}
	return a, nil
}

func resolveGenerationStatus(explicit, modelSnapshot, articleStatus string) string {
	if explicit != GenerationStatusNone {
		return explicit
	}
	if modelSnapshot == "" {
		return GenerationStatusNone
	}
	if articleStatus == StatusDraft {
		return GenerationStatusNeedsReview
	}
	return GenerationStatusSucceeded
}

func firstNonEmptyContent(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

// MakeSlug 生成 URL-safe slug。
//
// 规则:
//   - 标题保留 ASCII 字母数字 + 中文,其他替换 "-"
//   - 截 28 字符以内(中文按 rune 计)
//   - 拼上 id base36 后缀避免重复:`<safe>-<id36>`
//   - 若标题完全无可用字符,只用 id base36
func MakeSlug(id int64, title string) string {
	suffix := strconv.FormatInt(id, 36)
	var b strings.Builder
	count := 0
	for _, r := range title {
		if count >= 28 {
			break
		}
		switch {
		case r >= 'a' && r <= 'z',
			r >= 'A' && r <= 'Z',
			r >= '0' && r <= '9':
			b.WriteRune(r)
			count++
		case r >= 0x4e00 && r <= 0x9fff: // CJK
			b.WriteRune(r)
			count++
		case r == ' ' || r == '-' || r == '_':
			if b.Len() > 0 && b.String()[b.Len()-1] != '-' {
				b.WriteByte('-')
				count++
			}
		}
	}
	safe := strings.Trim(strings.ToLower(b.String()), "-")
	if safe == "" {
		return suffix
	}
	return safe + "-" + suffix
}

// GetBySlug 按 (tenantID, slug) 取已发布的文章(站点 SSR 路径用)。
//
// 只接受 status=approved/published,避免 draft/rejected 被对外读到。
func (s *Service) GetBySlug(tenantID int64, slug string) (*Article, error) {
	slug = strings.TrimSpace(slug)
	if tenantID <= 0 || slug == "" {
		return nil, errors.New("tenant_id and slug required")
	}
	var a Article
	err := s.scoped(tenantID).
		Where("slug = ? AND status IN ?", slug, []string{StatusApproved, StatusPublished}).
		First(&a).Error
	if err != nil {
		return nil, err
	}
	return &a, nil
}

// CollectionFilter 描述文章集合的过滤条件。article_collections.filter JSON 反序列化到此。
type CollectionFilter struct {
	CategoryID     int64    `json:"category_id,omitempty"`
	ArticleType    string   `json:"article_type,omitempty"`
	KeywordGroupID int64    `json:"keyword_group_id,omitempty"`
	Tags           []string `json:"tags,omitempty"`
}

// ListPublic 按集合 filter + manual_ids 取已发布文章,支持 limit 与排序。
//
// sort:newest / oldest / manual
// 实现策略:先按 filter 拉,然后把 manual_ids 里"还没在结果中的"补到列表头部。
// limit 优先于 manualIDs(即 manual 也受 limit 限制)。
func (s *Service) ListPublic(tenantID int64, filter CollectionFilter, manualIDs []int64, sort string, limit int) ([]Article, error) {
	if tenantID <= 0 {
		return nil, errors.New("tenant_id required")
	}
	if limit <= 0 || limit > 50 {
		limit = 12
	}
	q := s.scoped(tenantID).Model(&Article{}).
		Where("status IN ?", []string{StatusApproved, StatusPublished}).
		Where("slug != ''")
	// 优先按用户自定义分类筛(精确匹配)
	if filter.CategoryID > 0 {
		q = q.Where("category_id = ?", filter.CategoryID)
	}
	if filter.ArticleType != "" {
		// articles 表暂未独立存 article_type;用 title/summary 模糊匹配兜底。
		like := "%" + filter.ArticleType + "%"
		q = q.Where("title LIKE ? OR summary LIKE ?", like, like)
	}
	switch sort {
	case "oldest":
		q = q.Order("created_at ASC")
	default:
		q = q.Order("created_at DESC")
	}
	var rows []Article
	if err := q.Limit(limit).Find(&rows).Error; err != nil {
		return nil, err
	}

	// manual 置顶:把 manualIDs 里不在结果中的取出来贴前面
	if len(manualIDs) > 0 {
		existing := make(map[int64]bool, len(rows))
		for _, r := range rows {
			existing[r.ID] = true
		}
		var toFetch []int64
		for _, id := range manualIDs {
			if !existing[id] {
				toFetch = append(toFetch, id)
			}
		}
		if len(toFetch) > 0 {
			var extras []Article
			if err := s.scoped(tenantID).Where("id IN ? AND status IN ? AND slug != ''",
				toFetch, []string{StatusApproved, StatusPublished}).Find(&extras).Error; err == nil {
				rows = append(extras, rows...)
				if len(rows) > limit {
					rows = rows[:limit]
				}
			}
		}
	}
	return rows, nil
}

// Get 单查(强 tenant 隔离)。
func (s *Service) Get(tenantID, id int64) (*Article, error) {
	var a Article
	if err := s.scoped(tenantID).First(&a, id).Error; err != nil {
		return nil, err
	}
	return &a, nil
}

// TitlesByIDs 批量取 title。租户隔离;不存在的 id 不会出现在返回 map 里。
//
// 用于"分发记录列表"这类需要把 article_id 展示成标题的场景,避免 N+1 查询。
func (s *Service) TitlesByIDs(tenantID int64, ids []int64) (map[int64]string, error) {
	if tenantID <= 0 || len(ids) == 0 {
		return map[int64]string{}, nil
	}
	type row struct {
		ID    int64
		Title string
	}
	var rows []row
	if err := s.scoped(tenantID).Model(&Article{}).
		Select("id, title").Where("id IN ?", ids).Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make(map[int64]string, len(rows))
	for _, r := range rows {
		out[r.ID] = r.Title
	}
	return out, nil
}

// AdminTitlesByIDs 跨租户批量取 title(超管审核列表用)。
//
// 媒体广场审核列表横跨多个企业,无法用 TitlesByIDs 的单租户口径取标题。这里不加租户过滤,
// 仅供 super_admin 审核场景调用(调用方已在 admin 路由组内,角色已收口)。不存在的 id 不出现在返回 map。
func (s *Service) AdminTitlesByIDs(ids []int64) (map[int64]string, error) {
	if len(ids) == 0 {
		return map[int64]string{}, nil
	}
	type row struct {
		ID    int64
		Title string
	}
	var rows []row
	if err := s.db.Model(&Article{}).
		Select("id, title").Where("id IN ?", ids).Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make(map[int64]string, len(rows))
	for _, r := range rows {
		out[r.ID] = r.Title
	}
	return out, nil
}

// RandomTitles 随机取本企业「由指定关键词矩阵生成」的已 approved/published 文章标题。
//
// 用途:AI 测评提问生成时,把企业真实发过的文章标题作为"真实用户关注话题"样本注入 prompt。
// 按需求限制:**只参考 groupIDs 对应矩阵生成的文章**(keyword_group_id IN groupIDs);
// groupIDs 为空(无所选矩阵)时直接返回空,不参考任何标题。
//
// 仅取已对外可见状态 + 非空标题,租户隔离。limit<=0 或过大时夹到 [1,200]。
// 注意:ORDER BY RAND() 在文章量极大时是全表排序,当前业务量级可接受;若日后单租户文章数
// 达到数十万级再改为"count → 随机 offset 分页"取样。
func (s *Service) RandomTitles(tenantID int64, groupIDs []int64, limit int) ([]string, error) {
	if tenantID <= 0 {
		return nil, errors.New("tenant_id required")
	}
	if len(groupIDs) == 0 {
		return []string{}, nil
	}
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	var titles []string
	if err := s.scoped(tenantID).Model(&Article{}).
		Where("keyword_group_id IN ?", groupIDs).
		Where("status IN ?", []string{StatusApproved, StatusPublished}).
		Where("title <> ''").
		Order("RAND()").
		Limit(limit).
		Pluck("title", &titles).Error; err != nil {
		return nil, err
	}
	return titles, nil
}

func applyListFilters(q *gorm.DB, opts ListOpts) *gorm.DB {
	if st := strings.TrimSpace(opts.Status); st != "" {
		q = q.Where("status = ?", st)
	}
	if gs := strings.TrimSpace(opts.GenerationStatus); gs != "" {
		q = q.Where("generation_status = ?", gs)
	}
	if ex := strings.TrimSpace(opts.ExcludeGenerationStatus); ex != "" {
		q = q.Where("generation_status <> ?", ex)
	}
	if opts.BatchTaskID > 0 {
		q = q.Where("batch_task_id = ?", opts.BatchTaskID)
	}
	if opts.CategoryID > 0 {
		q = q.Where("category_id = ?", opts.CategoryID)
	}
	if k := strings.TrimSpace(opts.Keyword); k != "" {
		like := "%" + k + "%"
		q = q.Where("title LIKE ?", like)
	}
	return q
}

// List 分页列表。
func (s *Service) List(opts ListOpts) ([]Article, int64, error) {
	if opts.TenantID <= 0 {
		return nil, 0, errors.New("tenant_id required")
	}
	q := applyListFilters(s.scoped(opts.TenantID).Model(&Article{}), opts)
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
	var rows []Article
	err := q.Order("id DESC").Offset((opts.Page - 1) * opts.PageSize).Limit(opts.PageSize).Find(&rows).Error
	return rows, total, err
}

// FailedArticleCountsByBatchTaskIDs 统计每个批次实际保留下来的失败文章。
// batch_tasks.failed 还包含“生成前即失败、没有文章可看”的 job，不能直接拿来决定查看入口。
func (s *Service) FailedArticleCountsByBatchTaskIDs(tenantID int64, batchTaskIDs []int64) (map[int64]int64, error) {
	out := make(map[int64]int64)
	if tenantID <= 0 || len(batchTaskIDs) == 0 {
		return out, nil
	}
	type row struct {
		BatchTaskID int64
		Count       int64
	}
	var rows []row
	err := s.scoped(tenantID).Model(&Article{}).
		Select("batch_task_id, COUNT(*) AS count").
		Where("batch_task_id IN ?", batchTaskIDs).
		Where("status = ?", StatusDraft).
		Where("generation_status IN ?", []string{GenerationStatusNeedsReview, GenerationStatusBillingHold}).
		Group("batch_task_id").
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		out[r.BatchTaskID] = r.Count
	}
	return out, nil
}

// ─── 超管(跨租户)只读 + 删除 ────────────────────────────────────────────
//
// 警告:Admin* 方法不会做 tenant 隔离,只允许从 adminG 中间件下的 handler 调用。

// AdminListOpts 跨租户列表过滤。
type AdminListOpts struct {
	TenantID      int64  // 0 = 不过滤
	AgentTenantID int64  // >0 时只列该代理名下企业(parent_agent_id=agent),超管代审用
	DirectOnly    bool   // true 时只列超管直属客户(parent_agent_id=0)
	Status        string // ""=全部
	CategoryID    int64
	Keyword       string
	Page          int
	PageSize      int
}

// AdminListItem 用于超管列表的精简视图:不带 content / content_md,
// 避免 admin 列表把数百 KB 的正文拉到内存里。
type AdminListItem struct {
	ID          int64     `json:"id"`
	TenantID    int64     `json:"tenant_id"`
	BatchTaskID int64     `json:"batch_task_id"`
	CategoryID  int64     `json:"category_id"`
	Title       string    `json:"title"`
	Summary     string    `json:"summary"`
	CoverURL    string    `json:"cover_url"`
	Status      string    `json:"status"`
	ReviewNote  string    `json:"review_note"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// AdminList 跨租户分页列出文章(超管全局管理用)。
//
// Select 限定列,不返回 content/content_md/keywords 大字段。
func (s *Service) AdminList(opts AdminListOpts) ([]AdminListItem, int64, error) {
	q := s.db.Model(&Article{})
	if opts.TenantID > 0 {
		q = q.Where("tenant_id = ?", opts.TenantID)
	}
	if opts.AgentTenantID > 0 {
		sub := s.db.Table("organizations").Select("id").
			Where("parent_agent_id = ? AND org_type = ? AND deleted_at IS NULL", opts.AgentTenantID, "enterprise")
		q = q.Where("tenant_id IN (?)", sub)
	} else if opts.DirectOnly {
		sub := s.db.Table("organizations").Select("id").
			Where("parent_agent_id = 0 AND org_type = ? AND deleted_at IS NULL", "enterprise")
		q = q.Where("tenant_id IN (?)", sub)
	}
	if opts.Status != "" {
		q = q.Where("status = ?", opts.Status)
	}
	if opts.CategoryID > 0 {
		q = q.Where("category_id = ?", opts.CategoryID)
	}
	if k := strings.TrimSpace(opts.Keyword); k != "" {
		q = q.Where("title LIKE ?", "%"+k+"%")
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	if opts.Page <= 0 {
		opts.Page = 1
	}
	if opts.PageSize <= 0 || opts.PageSize > 200 {
		opts.PageSize = 30
	}
	var rows []AdminListItem
	if err := q.Select(
		"id, tenant_id, batch_task_id, category_id, title, summary, cover_url, status, review_note, created_at, updated_at",
	).Order("id DESC").
		Offset((opts.Page - 1) * opts.PageSize).Limit(opts.PageSize).
		Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

// AdminGet 单查(不带 tenant 隔离)。
func (s *Service) AdminGet(id int64) (*Article, error) {
	if id <= 0 {
		return nil, errors.New("id required")
	}
	var a Article
	if err := s.db.First(&a, id).Error; err != nil {
		return nil, err
	}
	return &a, nil
}

// AdminDelete 物理删除(跨租户)。
// 仅供超管「全部文章」管理页使用。
func (s *Service) AdminDelete(id int64) error {
	if id <= 0 {
		return errors.New("id required")
	}
	return s.db.Delete(&Article{}, id).Error
}

// UpdateContent 改文章标题/正文/摘要,并可选地在同一条 UPDATE 里一并落库分类。任何状态都允许编辑 —
// 之前限制 draft/rejected 实践中过严:企业经常发布后想小改一两句话,
// 强行要"撤回再发"对用户体验是灾难。已发布的文章改完仍保持 published 状态,
// 站点 SSR 缓存随 updated_at 失效,访客刷新就能看到最新版。
//
// categoryID 为指针:nil = 不动分类;传值(含 0 = 移出分类/未分类)= 在同一条 UPDATE 里设置。
// 【为什么分类要合并进同一条 SQL】以前"先 UpdateContent 再单独 SetCategory"是两条 UPDATE:
// articles.updated_at 是秒精度 TIMESTAMP,两条 UPDATE 相隔微秒会落到同一秒;若用户没改分类
// (提交值 == 库里现值),第二条 UPDATE 既没改 category_id 又没改 updated_at(同一秒),MySQL
// 返回 RowsAffected=0 → 被误判成 "article not found",于是出现"有分类的文章必须先清空分类才能保存"。
// 合并成一条 UPDATE 后正常编辑一定改动某列(内容或 updated_at 相对库里旧值变化),RowsAffected≥1。
// 【残留 caveat】仍有一种同秒无变化的窄场景:提交值与库里逐字节相同、且落在与上次写入同一秒
// (如用户双击保存、后台配图 worker 刚写完紧接着用户原样保存),MySQL 改变行数=0 但行确实存在。
// 因此 RowsAffected==0 不能直接判 not found —— 用 rowExists 二次确认,行在就当成功的无变化保存。
func (s *Service) UpdateContent(tenantID, id int64, title, contentMD, content, summary string, categoryID *int64) error {
	fields := map[string]any{
		"title":      title,
		"content_md": contentMD,
		"content":    content,
		"summary":    summary,
		"updated_at": time.Now(),
	}
	if categoryID != nil {
		fields["category_id"] = *categoryID
	}
	res := s.scoped(tenantID).Model(&Article{}).Where("id = ?", id).Updates(fields)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return s.notFoundUnlessExists(tenantID, id)
	}
	return nil
}

// notFoundUnlessExists 供 RowsAffected==0 时二次判定用:UPDATE 改变行数为 0 既可能是
// "行不存在(或不属于本租户)",也可能是"行存在但所有列值未变化"。articles.updated_at 是秒精度,
// 同一秒内对同一行重复写入完全相同的值即命中后者(双击保存、worker 同秒写入等)。
// 不能仅凭 RowsAffected==0 判 not found,否则会对存在的行误报。行确不存在才返回 article not found,
// 否则返回 nil(视作成功的无变化保存)。
func (s *Service) notFoundUnlessExists(tenantID, id int64) error {
	var cnt int64
	if err := s.scoped(tenantID).Model(&Article{}).Where("id = ?", id).Count(&cnt).Error; err != nil {
		return err
	}
	if cnt == 0 {
		return errors.New("article not found")
	}
	return nil
}

// SetSummary 单独更新摘要,不触碰正文。
//
// 摘要就地编辑【绝不能】走 UpdateContent 整篇回写 content_md:后台 inline:// 插图
// worker 用 SQL REPLACE 原子替换占位符(见 ReplaceInlinePlaceholder 的 lost-update 警示),
// 前端把内存里的陈旧正文整篇回传会在 HTTP 层复刻同一竞态,覆盖已替换的真实图 URL。
func (s *Service) SetSummary(tenantID, id int64, summary string) error {
	if tenantID <= 0 || id <= 0 {
		return errors.New("tenant_id and id required")
	}
	res := s.scoped(tenantID).Model(&Article{}).Where("id = ?", id).Updates(map[string]any{
		"summary":    summary,
		"updated_at": time.Now(),
	})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		// 同秒原样重复保存(如双击)会 RowsAffected=0 但行存在;二次确认存在性,避免误报。
		return s.notFoundUnlessExists(tenantID, id)
	}
	return nil
}

// SetCover 单独更新封面图 URL。
//
// 与 UpdateContent 不同,SetCover 不限制状态(已发布的文章也允许换封面),
// 因为封面是展示资产,与正文审核无关,业务上需要可单独替换。
func (s *Service) SetCover(tenantID, id int64, coverURL string) error {
	if tenantID <= 0 || id <= 0 {
		return errors.New("tenant_id and id required")
	}
	res := s.scoped(tenantID).Model(&Article{}).Where("id = ?", id).Updates(map[string]any{
		"cover_url":  coverURL,
		"updated_at": time.Now(),
	})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		// 同秒原样重复保存(如双击)会 RowsAffected=0 但行存在;二次确认存在性,避免误报。
		return s.notFoundUnlessExists(tenantID, id)
	}
	return nil
}

// 说明:单篇分类调整已并入 UpdateContent(编辑弹窗保存时随正文一条 UPDATE 落库,
// 见该方法注释里的秒精度 updated_at 竞态);列表页"移动到分类"走下面的 BulkSetCategory。

// BulkSetCategory 批量把多篇文章移动到某分类(categoryID=0=移出分类)。返回实际更新条数。
//
// 只按 (tenant_id, id IN ids) 更新 —— 跨租户 id 自然被 scoped 过滤,不会误改他人文章。
func (s *Service) BulkSetCategory(tenantID, categoryID int64, ids []int64) (int64, error) {
	if tenantID <= 0 {
		return 0, errors.New("tenant_id required")
	}
	if len(ids) == 0 {
		return 0, errors.New("ids required")
	}
	res := s.scoped(tenantID).Model(&Article{}).Where("id IN ?", ids).Updates(map[string]any{
		"category_id": categoryID,
		"updated_at":  time.Now(),
	})
	if res.Error != nil {
		return 0, res.Error
	}
	return res.RowsAffected, nil
}

// MarkApproved 把文章直接标 approved,跳过 draft→reviewing→approved 三段式。
// 仅自动任务执行器使用:任务模板已通过审核,其产出文章无需再人工审核。
// automationTemplateID>0 时一并落「产出来源模板」结构化关联(与审核标记同一条 UPDATE,不丢半截)。
func (s *Service) MarkApproved(tenantID, id, byUser int64, note string, automationTemplateID int64) error {
	if tenantID <= 0 || id <= 0 {
		return errors.New("tenant_id and id required")
	}
	now := time.Now()
	fields := map[string]any{
		"status":      StatusApproved,
		"reviewed_by": byUser,
		"reviewed_at": now,
		"review_note": note,
		"updated_at":  now,
	}
	if automationTemplateID > 0 {
		fields["automation_template_id"] = automationTemplateID
	}
	res := s.scoped(tenantID).Model(&Article{}).Where("id = ?", id).Updates(fields)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return errors.New("article not found")
	}
	return nil
}

// MarkBillingHold 把文章打回 draft 并留痕(review_note),用于「生成扣费失败」的遏制:
// Create 默认即 approved(企业自管免提审),扣费失败若不主动回收,没付钱的稿子就是可发布产物。
// draft 状态不会被任何自动/手动发布链路选中;客户补足算力后可在文章列表人工恢复。best-effort:
// 回收失败调用方只记日志(此时渠道意图未写,自动链路仍不会外发)。
func (s *Service) MarkBillingHold(tenantID, id int64, note string) error {
	if tenantID <= 0 || id <= 0 {
		return errors.New("tenant_id and id required")
	}
	return s.scoped(tenantID).Model(&Article{}).Where("id = ?", id).Updates(map[string]any{
		"status":            StatusDraft,
		"generation_status": GenerationStatusBillingHold,
		"review_note":       note,
		"updated_at":        time.Now(),
	}).Error
}

// UpdateCover 异步生图完成后只写 cover_url,不动正文与状态机。
// 软删/不存在则静默忽略,不影响调用方。
func (s *Service) UpdateCover(tenantID, id int64, coverURL string) error {
	if coverURL == "" {
		return nil
	}
	return s.scoped(tenantID).Model(&Article{}).Where("id = ?", id).Updates(map[string]any{
		"cover_url":  coverURL,
		"updated_at": time.Now(),
	}).Error
}

// InlinePlaceholderPrefix AI 生成文章里"待替换插图"的 URL 前缀。
//
// 协议:LLM 在合适位置输出 markdown 图片 ![描述](inline://N),N 从 1 开始递增。
// 生成结束后由 generation 域为每个 N 提交一个 imagejob.SceneArticleInline 任务,
// worker 跑完后用 ReplaceInlinePlaceholder 把 inline://N 替换为本地 result_url。
//
// 选这个 scheme 是为了让 markdown 渲染层立刻就有可识别的 img 占位(浏览器渲染成
// broken image 提示"图片生成中"),无需引入第二张数据库表来记 marker→position 映射。
const InlinePlaceholderPrefix = "inline://"

// inlinePlaceholderRe 匹配 markdown 图片 + inline://N。
//
// 同时兼容 ![](inline://N) 和 ![描述](inline://N) 两种 alt 写法。
var inlinePlaceholderRe = regexp.MustCompile(`!\[([^\]]*)\]\(inline://(\d+)\)`)

func inlinePlaceholderLiterals(content, seq string) []string {
	if content == "" || seq == "" {
		return nil
	}
	matches := inlinePlaceholderRe.FindAllStringSubmatch(content, -1)
	out := make([]string, 0, len(matches))
	seen := make(map[string]bool, len(matches))
	for _, match := range matches {
		if len(match) < 3 || match[2] != seq || seen[match[0]] {
			continue
		}
		seen[match[0]] = true
		out = append(out, match[0])
	}
	return out
}

// ExtractInlinePlaceholders 扫描内容,返回 [(seq, alt)] 顺序列表。
//
// caller 用结果为每个 seq 提交一个 imagejob,prompt_raw=alt(或 fallback 到 title)。
// 同一个 seq 多次出现只返回首次。
func ExtractInlinePlaceholders(content string) []InlinePlaceholder {
	matches := inlinePlaceholderRe.FindAllStringSubmatch(content, -1)
	seen := map[string]bool{}
	out := make([]InlinePlaceholder, 0, len(matches))
	for _, m := range matches {
		seq := m[2]
		if seen[seq] {
			continue
		}
		seen[seq] = true
		out = append(out, InlinePlaceholder{Seq: seq, Alt: strings.TrimSpace(m[1])})
	}
	return out
}

// InlinePlaceholder 单条插图占位符。
type InlinePlaceholder struct {
	Seq string // "1" / "2" / ...
	Alt string // alt 文本(LLM 写的描述)
}

// ReplaceInlinePlaceholder 把 ![alt](inline://N) 在 content/content_md 里替换成
// ![alt](newURL)。N 不存在时不报错(可能已被先前任务替换过)。
//
// imagejob worker 在文章插图任务跑完时调用。
//
// 并发约束:同一篇文章可能同时有 4-8 个 inline 任务在跑,完成顺序不可预期。
// 这里用 SQL REPLACE() 函数原地替换 — 不能用 "SELECT → 内存修改 → UPDATE",
// 否则两个 worker 并发跑会出现 lost update(后写入的把先写入的覆盖)。
//
// newURL 含 "(" / ")" 会破坏后续 markdown 渲染;来源是 articlecover.LocalizeRemoteImage
// 返回的 /uploads/... 路径,正常不会出现这两个字符 — 这里仍做防御性 reject。
func (s *Service) ReplaceInlinePlaceholder(tenantID, id int64, seq, newURL string) error {
	if tenantID <= 0 || id <= 0 || seq == "" || newURL == "" {
		return errors.New("tenant_id/id/seq/newURL required")
	}
	if strings.ContainsAny(newURL, "()") {
		return fmt.Errorf("newURL contains '(' or ')' which breaks markdown image syntax: %s", newURL)
	}
	from := "(inline://" + seq + ")"
	to := "(" + newURL + ")"
	res := s.scoped(tenantID).Model(&Article{}).Where("id = ?", id).Updates(map[string]any{
		"content":    gorm.Expr("REPLACE(content, ?, ?)", from, to),
		"content_md": gorm.Expr("REPLACE(content_md, ?, ?)", from, to),
		"updated_at": time.Now(),
	})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		// 文章不存在或被软删;调用方不需要重试,静默成功
		return nil
	}
	return nil
}

// RemoveInlinePlaceholder 把整段 ![alt](inline://N) 从 content/content_md 里删掉。
//
// 用途:LLM 在文章里产出超过单篇上限的占位符 — 这部分多余占位符不会被提交生图,
// 但留在正文里前端会渲染成"AI 正在生成插图"占位卡且永远转圈,体验灾难。
// 提交 jobs 前由 caller 主动清理。
//
// 同样用 SQL REPLACE() 原地操作,避免并发 lost update。
func (s *Service) RemoveInlinePlaceholder(tenantID, id int64, seq string) error {
	if tenantID <= 0 || id <= 0 || seq == "" {
		return errors.New("tenant_id/id/seq required")
	}
	// content/content_md 可能保存了不同形态或不同 alt，必须分别提取并清理；
	// 每次仍用 SQL REPLACE 原地更新，避免多个图片任务完成顺序不同造成 lost update。
	var a Article
	if err := s.scoped(tenantID).Select("id, content, content_md").First(&a, id).Error; err != nil {
		return err
	}
	remove := func(column string, literals []string) error {
		for _, full := range literals {
			if err := s.scoped(tenantID).Model(&Article{}).Where("id = ?", id).Updates(map[string]any{
				column:       gorm.Expr("REPLACE("+column+", ?, ?)", full, ""),
				"updated_at": time.Now(),
			}).Error; err != nil {
				return err
			}
		}
		return nil
	}
	if err := remove("content", inlinePlaceholderLiterals(a.Content, seq)); err != nil {
		return err
	}
	if err := remove("content_md", inlinePlaceholderLiterals(a.ContentMD, seq)); err != nil {
		return err
	}
	return nil
}

// RemoveAllInlinePlaceholders strips every unresolved inline:// marker from an
// article. Callers use it when the image subsystem is unavailable or the
// article pipeline exits before image tasks can be submitted.
func (s *Service) RemoveAllInlinePlaceholders(tenantID, id int64) error {
	if tenantID <= 0 || id <= 0 {
		return errors.New("tenant_id/id required")
	}
	a, err := s.Get(tenantID, id)
	if err != nil || a == nil {
		return err
	}
	// content/content_md 通常是同一份 Markdown，但旧数据或并发编辑可能使
	// 两列出现不同占位符。取并集才能保证收尸后没有任何 inline://N 残留。
	seqs := make(map[string]struct{})
	for _, source := range []string{a.Content, a.ContentMD} {
		for _, ph := range ExtractInlinePlaceholders(source) {
			seqs[ph.Seq] = struct{}{}
		}
	}
	for seq := range seqs {
		if err := s.RemoveInlinePlaceholder(tenantID, id, seq); err != nil {
			return err
		}
	}
	return nil
}

// PrepareInlineImageSlots 给已有文章按段落均匀插入 N 个 inline 占位符,
// 返回新生成的占位符序号 + alt 列表。caller 负责把这些 seq 提交给 imagejob.SceneArticleInline
// (与 generation 自动插图链路完全一致)。
//
// 设计:
//   - 复用 content_md 里的双换行作段落边界;LLM 写出的文章基本都符合
//   - alt 用 "<文章标题> · 段落 N" 拼出,既给 LLM 留信息又避免重复
//   - 已有 seq 顺延:重复触发不冲突,前端可"再来一次"
//   - 总数受 caller 限制(本文件不再 cap),传 0 默认 4
//   - 失败/段落不够时返回部分占位符,不阻塞调用方
func (s *Service) PrepareInlineImageSlots(tenantID, id int64, count int) ([]InlinePlaceholder, error) {
	if tenantID <= 0 || id <= 0 {
		return nil, errors.New("tenant_id/id required")
	}
	if count <= 0 {
		count = 4
	}
	if count > 8 {
		count = 8
	}
	var a Article
	if err := s.scoped(tenantID).First(&a, id).Error; err != nil {
		return nil, err
	}
	source := a.ContentMD
	if source == "" {
		source = a.Content
	}
	if strings.TrimSpace(source) == "" {
		return nil, errors.New("文章正文为空,无法配图")
	}

	// 已存在的最大 seq → 新占位符从 max+1 开始递增,避免与历史占位符冲突
	existing := ExtractInlinePlaceholders(source)
	maxSeq := 0
	for _, p := range existing {
		if n, err := strconv.Atoi(p.Seq); err == nil && n > maxSeq {
			maxSeq = n
		}
	}

	paragraphs := splitParagraphs(source)
	insertPoints := pickInsertPoints(len(paragraphs), count)
	if len(insertPoints) == 0 {
		return nil, errors.New("段落不足,无法插入配图")
	}

	title := strings.TrimSpace(a.Title)
	if title == "" {
		title = "文章插图"
	}

	placeholders := make([]InlinePlaceholder, 0, len(insertPoints))
	// 倒序插入,避免影响前面的下标
	for i := len(insertPoints) - 1; i >= 0; i-- {
		idx := insertPoints[i]
		seqNum := maxSeq + i + 1
		seq := strconv.Itoa(seqNum)
		alt := fmt.Sprintf("%s 配图 %d", title, seqNum)
		placeholders = append([]InlinePlaceholder{{Seq: seq, Alt: alt}}, placeholders...)
		marker := "![" + alt + "](" + InlinePlaceholderPrefix + seq + ")"
		paragraphs = append(paragraphs[:idx+1], append([]string{marker}, paragraphs[idx+1:]...)...)
	}
	newContent := strings.Join(paragraphs, "\n\n")

	if err := s.scoped(tenantID).Model(&Article{}).Where("id = ?", id).Updates(map[string]any{
		"content":    newContent,
		"content_md": newContent,
		"updated_at": time.Now(),
	}).Error; err != nil {
		return nil, err
	}
	return placeholders, nil
}

// splitParagraphs 按双换行(段落)分隔 markdown,空段落剔除。
// 标题/列表/代码块等也被视为段落级 unit,简化处理。
func splitParagraphs(content string) []string {
	parts := strings.Split(content, "\n\n")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		out = append(out, strings.TrimRight(p, "\n"))
	}
	return out
}

// pickInsertPoints 在 paragraphs(长度 n)里挑 count 个均匀位置插入图,
// 返回 paragraphs 索引(在该 idx 之后插入)。
//
// 策略:跳过第 0 段(常是 title/lead),均匀分布到剩余段落里,
// 避免在最末一段后(文章结尾)插入。
func pickInsertPoints(n, count int) []int {
	if n <= 1 || count <= 0 {
		return nil
	}
	// 可用区间 [1, n-2](从第二段后到倒数第二段后)
	start, end := 1, n-2
	if end < start {
		// 段落太少 → 全文只在唯一可插的位置插一张
		return []int{start}
	}
	span := end - start + 1
	count = min(count, span)
	step := float64(span) / float64(count+1)
	out := make([]int, 0, count)
	for i := 1; i <= count; i++ {
		idx := start + int(step*float64(i))
		idx = max(idx, start)
		idx = min(idx, end)
		// 防重复(理论上 step 计算后不会,但浮点取整可能撞)
		if len(out) > 0 && out[len(out)-1] == idx {
			continue
		}
		out = append(out, idx)
	}
	return out
}

// Submit 提交审核:draft → reviewing。
func (s *Service) Submit(tenantID, id, byUser int64) error {
	return s.transition(tenantID, id, []string{StatusDraft}, StatusReviewing, byUser, "")
}

// Approve org_admin 通过审核:reviewing → approved。
func (s *Service) Approve(tenantID, id, byUser int64, note string) error {
	return s.transition(tenantID, id, []string{StatusReviewing}, StatusApproved, byUser, note)
}

// Reject org_admin 退回:reviewing → rejected。
func (s *Service) Reject(tenantID, id, byUser int64, note string) error {
	return s.transition(tenantID, id, []string{StatusReviewing}, StatusRejected, byUser, note)
}

// Revert org_user 把 rejected 回到 draft 继续改。
func (s *Service) Revert(tenantID, id, byUser int64) error {
	return s.transition(tenantID, id, []string{StatusRejected}, StatusDraft, byUser, "")
}

// MarkPublished 由 publish 域调用,任意已 approved 状态 → published。
func (s *Service) MarkPublished(tenantID, id int64) error {
	return s.scoped(tenantID).Model(&Article{}).
		Where("id = ? AND status = ?", id, StatusApproved).
		Updates(map[string]any{
			"status":     StatusPublished,
			"updated_at": time.Now(),
		}).Error
}

// RevertPublished 把文章从 published 收敛回 approved(仅当前为 published 时;幂等)。
// 供发布域在「让文章变 published 的那条记录被退稿/退款冲销、且该文章已无任何其它成功发布记录」时调用,
// 避免「记录已失败退款、文章徽标却长期停留已发布」。是否「无其它成功记录」由调用方判定,本方法只翻状态。
func (s *Service) RevertPublished(tenantID, id int64) error {
	return s.scoped(tenantID).Model(&Article{}).
		Where("id = ? AND status = ?", id, StatusPublished).
		Updates(map[string]any{
			"status":     StatusApproved,
			"updated_at": time.Now(),
		}).Error
}

func (s *Service) transition(tenantID, id int64, from []string, to string, byUser int64, note string) error {
	q := s.scoped(tenantID).Model(&Article{}).
		Where("id = ? AND status IN ?", id, from)
	// 兼容状态机接口不能绕过生成质量/计费门禁。needs_review 只能走人工确认接口，
	// billing_hold 必须重新生成并完成结算；二者都不得 submit→approve 偷渡成可发布。
	if to == StatusReviewing || to == StatusApproved {
		q = q.Where("generation_status NOT IN ?", []string{GenerationStatusNeedsReview, GenerationStatusBillingHold})
	}
	res := q.
		Updates(map[string]any{
			"status":      to,
			"reviewed_by": byUser,
			"reviewed_at": time.Now(),
			"review_note": note,
			"updated_at":  time.Now(),
		})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return errors.New("invalid state transition or not found")
	}
	return nil
}

// Delete 软删。
//
// 之前限制只允许 draft / rejected 状态删除,实践中过严:企业完全可能想清理早期发的低质量文章,
// 软删除已发布文章不会撤回外部平台已投放的内容(那部分需平台侧另作回收),站内只是隐藏列表项。
// 改为任意状态可删,前端针对已发布做二次确认提示即可。
func (s *Service) Delete(tenantID, id int64) error {
	return s.scoped(tenantID).Delete(&Article{}, id).Error
}

// BulkDelete 批量软删,返回成功删除的条数。tenant_id 过滤强制生效,不可越租户操作。
func (s *Service) BulkDelete(tenantID int64, ids []int64) (int64, error) {
	if tenantID <= 0 {
		return 0, errors.New("tenant_id required")
	}
	if len(ids) == 0 {
		return 0, nil
	}
	res := s.scoped(tenantID).Where("id IN ?", ids).Delete(&Article{})
	return res.RowsAffected, res.Error
}
