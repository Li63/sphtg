// service.go 自动评测任务模板的 CRUD + 审核 + cron due 查询。
package template

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/robfig/cron/v3"
	"gorm.io/gorm"
)

// ErrNotFound 模板不存在。
var ErrNotFound = errors.New("metric/template: not found")

// Service GORM 服务。
type Service struct {
	db     *gorm.DB
	parser cron.Parser
	clock  func() time.Time
}

// NewService 构造。
func NewService(db *gorm.DB) *Service {
	return &Service{
		db: db,
		// 5 段标准 cron(分 时 日 月 周),不接受秒级和扩展语法,与 automation 域保持一致
		parser: cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow),
		clock:  time.Now,
	}
}

// SaveInput Portal 端创建/编辑入参。
type SaveInput struct {
	ID                 int64
	TenantID           int64
	UserID             int64
	Name               string
	Description        string
	BrandName          string
	BrandAliases       []string
	ProductDescription string
	BrandDescription   string
	Region             string
	SourceURL          string
	ConversionGoalID   int64
	ExtraParams        map[string]string
	Platforms          []string
	QuestionCount      int
	KnowledgeBaseIDs   []int64
	KeywordGroupIDs    []int64
	KeywordStrategy    string
	KeywordPickCount   int
	QuestionMode       string // 出题模式(0106):ai(默认)/direct(直接用拓词当提问)
	EvalKind           string // 测评类型(0113):unbranded(可见度,默认)/branded(口碑品牌词)
	ScheduleCron       string
}

// Save **每个 tenant 只允许一条**——按 tenant_id upsert。
//
// 业务语义:自动评测是企业级"持续监测"配置,不是"多套不同任务跑"。
// 实现:
//   - 该 tenant 已有 row → 视为更新(无论传入 ID 是多少,以 tenant_id 主导)
//   - 该 tenant 没有 row → 新建
//
// 改任何业务字段 都会重置 review_status=pending + enabled=0,防止"先审核后悄悄改"。
func (s *Service) Save(ctx context.Context, in SaveInput) (*Template, error) {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return nil, errors.New("名称必填")
	}
	in.ScheduleCron = strings.TrimSpace(in.ScheduleCron)
	if _, err := s.parser.Parse(in.ScheduleCron); err != nil {
		return nil, errors.New("cron 表达式非法: " + err.Error())
	}
	if len(in.Platforms) == 0 {
		return nil, errors.New("至少选 1 个平台")
	}
	if in.QuestionCount <= 0 {
		in.QuestionCount = 5
	}
	// 铁律4:口碑(branded)测评必须带品牌名,否则出题缺主体、口碑退化(与可见度禁品牌名对称)。
	// 在模板层就拦,避免落库一个 branded 但无品牌名、派发时才出问题的自动评测配置。
	if normalizeEvalKind(in.EvalKind) == "branded" && strings.TrimSpace(in.BrandName) == "" {
		return nil, errors.New("口碑测评必须填写品牌名")
	}

	// 查 tenant 是否已有 row
	var existing Template
	err := s.db.WithContext(ctx).Where("tenant_id = ?", in.TenantID).First(&existing).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	tenantHasRow := err == nil

	t := &Template{
		TenantID:           in.TenantID,
		Name:               in.Name,
		Description:        strings.TrimSpace(in.Description),
		BrandName:          strings.TrimSpace(in.BrandName),
		BrandAliases:       jsonOrNil(in.BrandAliases),
		ProductDescription: strings.TrimSpace(in.ProductDescription),
		BrandDescription:   strings.TrimSpace(in.BrandDescription),
		Region:             strings.TrimSpace(in.Region),
		SourceURL:          strings.TrimSpace(in.SourceURL),
		ConversionGoalID:   in.ConversionGoalID,
		ExtraParams:        jsonOrNil(in.ExtraParams),
		Platforms:          strings.Join(in.Platforms, ","),
		QuestionCount:      in.QuestionCount,
		KnowledgeBaseIDs:   jsonOrNil(in.KnowledgeBaseIDs),
		KeywordGroupIDs:    jsonOrNil(in.KeywordGroupIDs),
		KeywordStrategy:    normalizeKeywordStrategy(in.KeywordStrategy),
		KeywordPickCount:   clampPickCount(in.KeywordPickCount),
		QuestionMode:       normalizeQuestionMode(in.QuestionMode),
		EvalKind:           normalizeEvalKind(in.EvalKind),
		ScheduleCron:       in.ScheduleCron,
		ReviewStatus:       ReviewPending,
		ReviewNote:         "",
		Enabled:            0,
		CreatedBy:          in.UserID,
	}
	if next, err := s.parser.Parse(in.ScheduleCron); err == nil {
		nt := next.Next(time.Now())
		t.NextRunAt = &nt
	}

	if tenantHasRow {
		// upsert:复用已有 ID + 保留 CreatedBy/CreatedAt/LastRunAt
		t.ID = existing.ID
		t.CreatedBy = existing.CreatedBy
		t.CreatedAt = existing.CreatedAt
		t.LastRunAt = existing.LastRunAt
		// 保留轮流(rotate)游标:Save 是全字段 upsert,不保留会把游标重置为 0,
		// 导致用户每次编辑配置后「轮流」从头开始、反复用同一批矩阵(游标用 % 取模,任意值都安全)。
		t.KeywordRotateCursor = existing.KeywordRotateCursor
		return t, s.db.WithContext(ctx).Save(t).Error
	}
	return t, s.db.WithContext(ctx).Create(t).Error
}

// MyConfig 当前 tenant 的自动评测配置,无则返回 nil(不是 error)。
//
// portal 端"我的自动评测"页面打开时调它:有 → 编辑模式;无 → 新建模式。
func (s *Service) MyConfig(ctx context.Context, tenantID int64) (*Template, error) {
	var t Template
	err := s.db.WithContext(ctx).Where("tenant_id = ?", tenantID).First(&t).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// SetEnabled 启停。要求 review_status=approved 才能启。
func (s *Service) SetEnabled(ctx context.Context, tenantID, id int64, enabled bool) error {
	var t Template
	if err := s.db.WithContext(ctx).Where("id = ? AND tenant_id = ?", id, tenantID).First(&t).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrNotFound
		}
		return err
	}
	if enabled && t.ReviewStatus != ReviewApproved {
		return errors.New("模板尚未通过超管审核,无法启用")
	}
	v := int8(0)
	if enabled {
		v = 1
	}
	return s.db.WithContext(ctx).Model(&Template{}).Where("id = ?", id).Update("enabled", v).Error
}

// AdminReview 超管审核动作。approved=true → approved,否则 rejected。
func (s *Service) AdminReview(ctx context.Context, id, reviewerID int64, approved bool, note string) error {
	status := ReviewRejected
	if approved {
		status = ReviewApproved
	}
	now := time.Now()
	patch := map[string]any{
		"review_status": status,
		"review_note":   note,
		"reviewed_by":   reviewerID,
		"reviewed_at":   now,
	}
	// rejected 时同步关 enabled,防止之前已启用现在被拒还在跑
	if !approved {
		patch["enabled"] = 0
	}
	return s.db.WithContext(ctx).Model(&Template{}).Where("id = ?", id).Updates(patch).Error
}

// AdminBulkReview 批量审核(超管)。把 ids 里仍 pending 的模板统一 approved/rejected,
// rejected 时同步关 enabled;只动 pending 的,返回实际更新条数。
func (s *Service) AdminBulkReview(ctx context.Context, ids []int64, reviewerID int64, approved bool, note string) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	status := ReviewRejected
	if approved {
		status = ReviewApproved
	}
	now := time.Now()
	patch := map[string]any{
		"review_status": status,
		"review_note":   note,
		"reviewed_by":   reviewerID,
		"reviewed_at":   now,
	}
	if !approved {
		patch["enabled"] = 0
	}
	res := s.db.WithContext(ctx).Model(&Template{}).
		Where("id IN ? AND review_status = ?", ids, ReviewPending).
		Updates(patch)
	return res.RowsAffected, res.Error
}

// PortalList 企业端列表。
func (s *Service) PortalList(ctx context.Context, tenantID int64) ([]*Template, error) {
	var rows []*Template
	err := s.db.WithContext(ctx).
		Where("tenant_id = ?", tenantID).
		Order("id DESC").
		Find(&rows).Error
	return rows, err
}

// AdminList 超管列表(可按 review_status 过滤,默认显示待审 + 全部)。
//
// agentTenantID>0 → 只看该代理名下企业(超管代审);directOnly → 只看超管直属客户(parent_agent_id=0);
// 两者皆零值 → 全部。agentTenantID 优先于 directOnly。
func (s *Service) AdminList(ctx context.Context, reviewStatus string, agentTenantID int64, directOnly bool) ([]*Template, error) {
	q := s.db.WithContext(ctx).Model(&Template{})
	if reviewStatus != "" {
		q = q.Where("review_status = ?", reviewStatus)
	}
	if agentTenantID > 0 {
		sub := s.db.Table("organizations").Select("id").
			Where("parent_agent_id = ? AND org_type = ? AND deleted_at IS NULL", agentTenantID, "enterprise")
		q = q.Where("tenant_id IN (?)", sub)
	} else if directOnly {
		sub := s.db.Table("organizations").Select("id").
			Where("parent_agent_id = 0 AND org_type = ? AND deleted_at IS NULL", "enterprise")
		q = q.Where("tenant_id IN (?)", sub)
	}
	var rows []*Template
	err := q.Order("id DESC").Find(&rows).Error
	return rows, err
}

// Get 详情(portal scope)。
func (s *Service) Get(ctx context.Context, tenantID, id int64) (*Template, error) {
	var t Template
	err := s.db.WithContext(ctx).Where("id = ? AND tenant_id = ?", id, tenantID).First(&t).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	return &t, err
}

// Delete 软删。
func (s *Service) Delete(ctx context.Context, tenantID, id int64) error {
	return s.db.WithContext(ctx).Where("id = ? AND tenant_id = ?", id, tenantID).Delete(&Template{}).Error
}

// DueTemplates 列出该到运行时间的 approved+enabled 模板。
//
// scheduler 每分钟轮询调一次。
func (s *Service) DueTemplates(ctx context.Context, limit int) ([]*Template, error) {
	if limit <= 0 {
		limit = 50
	}
	var rows []*Template
	// 仅调度「AI 测评已开通」企业的模板:子查询过滤 organizations.metric_enabled=1。
	enabledTenants := s.db.Table("organizations").Select("id").
		Where("metric_enabled = 1 AND deleted_at IS NULL")
	err := s.db.WithContext(ctx).
		Where("review_status = ? AND enabled = 1", ReviewApproved).
		Where("next_run_at IS NOT NULL AND next_run_at <= ?", time.Now()).
		Where("tenant_id IN (?)", enabledTenants).
		Order("next_run_at ASC").
		Limit(limit).
		Find(&rows).Error
	return rows, err
}

// MarkRan 标记模板已派发,更新 last_run_at + 计算 next_run_at。
func (s *Service) MarkRan(ctx context.Context, id int64) error {
	var t Template
	if err := s.db.WithContext(ctx).First(&t, id).Error; err != nil {
		return err
	}
	now := time.Now()
	patch := map[string]any{
		"last_run_at": now,
	}
	if sched, err := s.parser.Parse(t.ScheduleCron); err == nil {
		nt := sched.Next(now)
		patch["next_run_at"] = nt
	}
	return s.db.WithContext(ctx).Model(&Template{}).Where("id = ?", id).Updates(patch).Error
}

// jsonOrNil marshal,nil/空切片返回 nil 让 GORM 写 NULL。
func jsonOrNil(v any) []byte {
	if v == nil {
		return nil
	}
	switch x := v.(type) {
	case []string:
		if len(x) == 0 {
			return nil
		}
	case map[string]string:
		if len(x) == 0 {
			return nil
		}
	case []int64:
		if len(x) == 0 {
			return nil
		}
	}
	b, err := jsonMarshal(v)
	if err != nil || string(b) == "null" {
		return nil
	}
	return b
}

// 单独抽出来避免 import cycle 之类的扯淡。
func jsonMarshal(v any) ([]byte, error) {
	return jsonMarshalImpl(v)
}

// normalizeKeywordStrategy 规整选词策略;非法/空 → "all"。
// (本包不 import metric 包以免循环依赖,故这里用裸字符串而非 metric.KeywordStrategy* 常量。)
func normalizeKeywordStrategy(s string) string {
	switch strings.TrimSpace(s) {
	case "random":
		return "random"
	case "rotate":
		return "rotate"
	default:
		return "all"
	}
}

// normalizeQuestionMode 规整出题模式;非法/空 → "ai"(默认走 LLM 改写)。
// (本包不 import metric 包以免循环依赖,故用裸字符串而非 metric.QuestionMode* 常量。)
func normalizeQuestionMode(s string) string {
	if strings.TrimSpace(s) == "direct" {
		return "direct"
	}
	return "ai"
}

// normalizeEvalKind 规整测评类型;非法/空 → "unbranded"(可见度,默认)。
// (本包不 import metric 包以免循环依赖,故用裸字符串而非 metric.EvalKind* 常量。)
func normalizeEvalKind(s string) string {
	if strings.ToLower(strings.TrimSpace(s)) == "branded" {
		return "branded"
	}
	return "unbranded"
}

// clampPickCount 把随机/轮流的 N 夹到 [0,3]。
func clampPickCount(n int) int {
	if n < 0 {
		return 0
	}
	if n > 3 {
		return 3
	}
	return n
}

// AdvanceRotateCursor 轮流(rotate)派发后把游标更新为 newCursor。
// 仅更新单列,不触发审核重置 / next_run_at 变化。
func (s *Service) AdvanceRotateCursor(ctx context.Context, id int64, newCursor int) error {
	return s.db.WithContext(ctx).Model(&Template{}).Where("id = ?", id).
		Update("keyword_rotate_cursor", newCursor).Error
}
