// Package automation · 文章生成 + 发布的自动任务模板。
//
// 流程:
//  1. 企业管理员创建模板,review_status = pending
//  2. 超管审核(approved 后才能 enable)
//  3. enabled = 1 的模板可被调度执行(由 scheduler 或人工触发);
//     模板触发后,基于模板生成的文章与发布,因模板已审核通过,
//     默认 review_status = auto_approved(无需逐次审核)
package automation

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/robfig/cron/v3"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/yuanxujie/geo-system/internal/domain/article"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
	"github.com/yuanxujie/geo-system/internal/pkg/seqno"
)

// cronParser 校验自动任务 cron 表达式(标准 5 段:分 时 日 月 周),与测评模板同口径。
// 加这道校验前,文章自动任务 Save 从不校验 cron → 旧版多时段构造器拼出的乱码串
// (如 "0 9 * * *10 * * *11...")可被持久化,但 robfig 调度器解析失败后静默不执行。
var cronParser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)

const (
	ReviewPending  = "pending"
	ReviewApproved = "approved"
	ReviewRejected = "rejected"

	PublishModeManual = "manual"
	PublishModeAuto   = "auto"
)

// Template 自动任务模板。
type Template struct {
	ID             int64  `gorm:"primaryKey" json:"id"`
	SeqNo          int64  `gorm:"column:seq_no;not null;default:0" json:"seq_no"` // 每租户展示序号(装饰用,业务仍用 id)
	TenantID       int64  `gorm:"not null" json:"tenant_id"`
	Name           string `gorm:"size:200;not null" json:"name"`
	Description    string `gorm:"size:500;not null;default:''" json:"description"`
	KeywordGroupID int64  `gorm:"not null;default:0" json:"keyword_group_id"`
	// KeywordGroupIDs 关键词矩阵多选 ID 列表(JSON 数组)。
	// 与 KeywordGroupID 并存:数组非空时 executor 按 KeywordGroupStrategy 挑一组;
	// 数组空时回退到 KeywordGroupID 兼容老数据。
	KeywordGroupIDs json.RawMessage `gorm:"type:json" json:"keyword_group_ids,omitempty"`
	// KeywordGroupStrategy 多选矩阵的挑选策略:random / round_robin / first
	KeywordGroupStrategy string          `gorm:"size:20;not null;default:'random'" json:"keyword_group_strategy"`
	KeywordTargetIDs     json.RawMessage `gorm:"type:json" json:"keyword_target_ids,omitempty"`
	PromptTemplateIDs    json.RawMessage `gorm:"type:json" json:"prompt_template_ids,omitempty"`
	PromptStrategy       string          `gorm:"size:20;not null;default:'random'" json:"prompt_strategy"`
	ConversionGoalIDs    json.RawMessage `gorm:"type:json" json:"conversion_goal_ids,omitempty"`
	ProviderID           int64           `gorm:"not null;default:0" json:"provider_id"`
	ModelSnapshot        string          `gorm:"size:120;not null;default:''" json:"model_snapshot"`
	TargetPlatforms      json.RawMessage `gorm:"type:json" json:"target_platforms,omitempty"`
	PlatformStrategy     string          `gorm:"size:20;not null;default:'round_robin'" json:"platform_strategy"`
	TargetAccountIDs     json.RawMessage `gorm:"type:json" json:"target_account_ids,omitempty"`
	PublishMode          string          `gorm:"size:20;not null;default:'manual'" json:"publish_mode"`
	ScheduleCron         string          `gorm:"size:80;not null;default:''" json:"schedule_cron"`
	// AutoCover 触发自动 AI 配图。0=关闭,1=开启;默认关闭(避免老模板悄悄消耗生图额度)。
	// 文章生成成功后由 executor 提交 imagejob 任务,后台 worker 跑完回写 article.cover_url。
	AutoCover int8 `gorm:"not null;default:0" json:"auto_cover"`
	// AutoInlineImages 触发"文章正文里自动插入配图"。0=关闭,1=开启;默认关闭。
	// 开启后 generation 会在 user prompt 末尾追加占位符规则,LLM 输出
	// `![描述](inline://N)`,executor 完成后扫描占位符提交 imagejob.SceneArticleInline,
	// worker 跑完后会把 inline://N 替换成本地生成图 URL。
	AutoInlineImages int8 `gorm:"not null;default:0" json:"auto_inline_images"`
	// 配图来源(封面/正文插图各自独立),与单篇/批量生成对齐(迁移 0086;封面默认值 0114 改为 gallery):
	//   CoverImageSource  封面默认 "gallery"(从图库分类随机选已有图片,省生图额度、免每次手动切);
	//   InlineImageSource 正文插图默认 "ai"(AI 生图);两者均可改选另一种。
	//   *GalleryCategoryID 图库分类 id(0=默认分类),仅 source=gallery 生效。
	CoverImageSource        string `gorm:"size:20;not null;default:'gallery'" json:"cover_image_source"`
	CoverGalleryCategoryID  int64  `gorm:"not null;default:0" json:"cover_gallery_category_id"`
	InlineImageSource       string `gorm:"size:20;not null;default:'ai'" json:"inline_image_source"`
	InlineGalleryCategoryID int64  `gorm:"not null;default:0" json:"inline_gallery_category_id"`
	// 以下三项与单篇/批量生成对齐:自动任务定时跑无法交互配置,故把生成选项持久化到模板上(迁移 0071)。
	//   KnowledgeItemIDs   — 手动选择的知识库 item id(JSON 数组);NULL/空=自动检索全部知识库。
	//   IncludeContactInfo — 是否带联系方式;0=不带(抑制企业资料/转化目标/知识库泄露的联系方式),1=带。默认 0。
	//   WordCountRange     — 生成字数范围(如 1500-2000);空=用 generation.DefaultWordCountRange。
	KnowledgeItemIDs   json.RawMessage `gorm:"type:json" json:"knowledge_item_ids,omitempty"`
	IncludeContactInfo int8            `gorm:"not null;default:0" json:"include_contact_info"`
	WordCountRange     string          `gorm:"size:40;not null;default:''" json:"word_count_range"`
	// GenerateSummary 是否 AI 生成摘要(可选功能,迁移 0099);0=不生成(默认,摘要为空、无机械兜底),1=生成。
	GenerateSummary int8 `gorm:"not null;default:0" json:"generate_summary"`
	// SensitiveTemplateIDs 所选「敏感话术模板」id 列表(JSON 数组,迁移 0156);NULL/空=不启用。
	// executor 每次运行现解析现展开词表(而非固化词表),模板词条后续编辑对既有自动任务即时生效。
	SensitiveTemplateIDs json.RawMessage `gorm:"type:json" json:"sensitive_template_ids,omitempty"`
	// AnalyzeTargetCustomer 生成前对所选矩阵的「面向客户」做一次二次分析(每次运行一次,产文站位更贴细分行业)。
	// 0=关闭(默认),1=开启。与单篇/批量的同名开关对齐。
	AnalyzeTargetCustomer int8 `gorm:"not null;default:0" json:"analyze_target_customer"`
	// 标题处理三开关(与单篇/批量手动生成同口径;迁移 0121 加品牌词、0129 加时间标签/二次优化):
	//   TitleAddTimeLabel 时间标签:标题前加「YYYY年M月」。默认开。
	//   TitleOptimize     二次优化:LLM 把拓词改写为更具传播力的标题。默认开。
	//   IncludeBrandInTitle 品牌词:标题自然嵌入企业品牌名。默认关(0,等于存量行为)。
	// 执行器在生成前据此把拓词改写为成稿标题,改写后标题被下游 enforceTitleHeading 锁成正文 H1。
	//
	// ⚠ 这两个「默认开」字段【刻意不写 gorm `default:1` 标签】:GORM 对带非零 default 标签的字段在值为
	// 零值(0)时会把该列【排除】出 INSERT、交 DB 默认填充 —— 会让用户在【新建】时显式关闭(传 0)被静默
	// 回填成开(1)、违背意图且每次运行白跑一次 LLM。改由 ① 迁移 0129 的 DB 列 DEFAULT 1 兜存量行/裸 INSERT,
	// ② handler 的 int8PtrDefault(req,1) 为新建提供默认开;如此显式 0 也能正常写入(无 default 标签时 GORM
	// 包含零值列)。IncludeBrandInTitle 默认 0=零值,不踩此坑,保留其 default:0 标签无妨。
	TitleAddTimeLabel   int8 `gorm:"not null" json:"title_add_time_label"`
	TitleOptimize       int8 `gorm:"not null" json:"title_optimize"`
	IncludeBrandInTitle int8 `gorm:"not null;default:0" json:"include_brand_in_title"`
	// MediaSquare 媒体广场渠道配置(JSON);为空表示不启用。
	// 结构见 meiti.AutomationExtra:{enabled, media_kind, resource_ids[], filter?, publish_form, publish_type, account_rule}。
	// executor 在文章 approved 后会按配置创建若干 publish_records(pending 待审核)。
	MediaSquare json.RawMessage `gorm:"column:media_square;type:json" json:"media_square,omitempty"`
	// Selfmedia 自媒体通道配置(JSON,迁移 0103);为空表示不启用。
	// 结构见 selfmedia.ChannelConfig:{enabled, account_ids[]}。executor 在文章 approved 后
	// 按账号派发 publish_records(免审核、免计费),实际发文由 selfmedia 对账循环执行
	// (其配图门禁会等封面/插图生成完再发)。
	Selfmedia json.RawMessage `gorm:"column:selfmedia;type:json" json:"selfmedia,omitempty"`
	// CustomSites 自定义站点通道配置(JSON,迁移 0169);为空表示不启用。
	// 结构见 customsite.ChannelConfig:{enabled, site_ids[]}。executor 在文章 approved 后
	// 按站点派发 publish_records(免审核、免计费),实际 HTTP 直发由 customsite 对账循环执行。
	CustomSites json.RawMessage `gorm:"column:custom_sites;type:json" json:"custom_sites,omitempty"`
	// MediaRotateCursor 外发媒体「轮流(rotate)」游标,每次派发后前移。不进 Save 的 Update map,
	// 故编辑模板不会重置它;仅 executor 经 SetMediaRotateCursor 推进。
	MediaRotateCursor int        `gorm:"not null;default:0" json:"media_rotate_cursor"`
	ReviewStatus      string     `gorm:"size:20;not null;default:'pending'" json:"review_status"`
	ReviewNote        string     `gorm:"size:500;not null;default:''" json:"review_note"`
	ReviewedBy        int64      `gorm:"not null;default:0" json:"reviewed_by"`
	ReviewedAt        *time.Time `json:"reviewed_at,omitempty"`
	Enabled           int8       `gorm:"not null;default:0" json:"enabled"`
	LastRunAt         *time.Time `json:"last_run_at,omitempty"`
	// 运行游标与失败可见性(迁移 0178):
	//   RunSeq        认领执行时事务内 +1,是词/矩阵/提示词/转化目标轮换的持久游标
	//                 (根治 last_run_at 分钟取模在整除间隔下轮换卡死);
	//   LastAttemptAt 最近一次认领时间(无论成败;last_run_at 保留「最近成功」老语义);
	//   LastError     最近一次失败原因(成功后清空),门户直读。
	RunSeq        int64          `gorm:"not null;default:0" json:"run_seq"`
	LastAttemptAt *time.Time     `json:"last_attempt_at,omitempty"`
	LastSuccessAt *time.Time     `json:"last_success_at,omitempty"`
	LastError     string         `gorm:"size:500;not null;default:''" json:"last_error"`
	CreatedBy     int64          `gorm:"not null;default:0" json:"created_by"`
	CreatedAt     time.Time      `json:"created_at"`
	UpdatedAt     time.Time      `json:"updated_at"`
	DeletedAt     gorm.DeletedAt `gorm:"index" json:"-"`
}

func (Template) TableName() string { return "automation_templates" }

// BeforeCreate 为新自动任务模板分配每租户展示序号 seq_no(并发安全,见 pkg/seqno)。
func (t *Template) BeforeCreate(tx *gorm.DB) error {
	return seqno.Assign(tx, &t.SeqNo, t.TenantID, seqno.EntityAutomationTemplates)
}

// Service 自动任务域服务。
type Service struct {
	db                    *gorm.DB
	centerSharedPrompts   bool
	platformPromptAllowed func(int64) bool
}

func NewService(db *gorm.DB) *Service { return &Service{db: db} }

func (s *Service) SetPlatformPromptAllowed(center bool, fn func(int64) bool) {
	s.centerSharedPrompts = center
	s.platformPromptAllowed = fn
}

func (s *Service) scoped(tenantID int64) *gorm.DB {
	return s.db.Where("tenant_id = ?", tenantID)
}

// List portal 端列出本租户模板。
func (s *Service) List(tenantID int64, page, pageSize int) ([]Template, int64, error) {
	if tenantID <= 0 {
		return nil, 0, errors.New("tenant_id required")
	}
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 || pageSize > 200 {
		pageSize = 30
	}
	q := s.scoped(tenantID).Model(&Template{})
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []Template
	if err := q.Order("id DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

// AdminList 超管端跨租户列表(用于审核中心)。
//
// agentTenantID>0 → 只看该代理名下企业(超管代审);directOnly → 只看超管直属客户(parent_agent_id=0);
// 两者皆零值 → 全部。agentTenantID 优先于 directOnly。
func (s *Service) AdminList(reviewStatus string, tenantID, agentTenantID int64, directOnly bool, page, pageSize int) ([]Template, int64, error) {
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 || pageSize > 200 {
		pageSize = 30
	}
	q := s.db.Model(&Template{})
	if reviewStatus != "" {
		q = q.Where("review_status = ?", reviewStatus)
	}
	if tenantID > 0 {
		q = q.Where("tenant_id = ?", tenantID)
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
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []Template
	if err := q.Order("id DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

// AdminListByAgent 代理端审核列表:只列本代理名下企业(parent_agent_id=agent)的模板。
func (s *Service) AdminListByAgent(agentTenantID int64, reviewStatus string, page, pageSize int) ([]Template, int64, error) {
	if agentTenantID <= 0 {
		return nil, 0, errors.New("agent required")
	}
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 || pageSize > 200 {
		pageSize = 30
	}
	sub := s.db.Table("organizations").Select("id").
		Where("parent_agent_id = ? AND org_type = ? AND deleted_at IS NULL", agentTenantID, "enterprise")
	q := s.db.Model(&Template{}).Where("tenant_id IN (?)", sub)
	if reviewStatus != "" {
		q = q.Where("review_status = ?", reviewStatus)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []Template
	if err := q.Order("id DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

// AdminGet 不带租户范围按 id 取(供归属校验:取 tenant_id 后判断 parent_agent_id)。
func (s *Service) AdminGet(id int64) (*Template, error) {
	var t Template
	if err := s.db.First(&t, id).Error; err != nil {
		return nil, err
	}
	return &t, nil
}

// CountPendingByAgent 本代理名下企业的待审模板数(待办/通知用)。
func (s *Service) CountPendingByAgent(agentTenantID int64) (int64, error) {
	if agentTenantID <= 0 {
		return 0, nil
	}
	sub := s.db.Table("organizations").Select("id").
		Where("parent_agent_id = ? AND org_type = ?", agentTenantID, "enterprise")
	var n int64
	err := s.db.Model(&Template{}).Where("tenant_id IN (?) AND review_status = ?", sub, ReviewPending).Count(&n).Error
	return n, err
}

// BulkReviewByAgent 批量审核,但仅作用于本代理名下企业的 pending 模板(子查询兜底越权)。
func (s *Service) BulkReviewByAgent(agentTenantID int64, ids []int64, reviewerID int64, decision, note string) (int64, error) {
	if agentTenantID <= 0 || reviewerID <= 0 {
		return 0, errors.New("agent and reviewer required")
	}
	if decision != ReviewApproved && decision != ReviewRejected {
		return 0, errors.New("decision must be approved/rejected")
	}
	if len(ids) == 0 {
		return 0, nil
	}
	// 批准前逐个校验引用(与超管 BulkReview 同口径):任一失效整批拒绝。
	if decision == ReviewApproved {
		for _, id := range ids {
			t, err := s.AdminGet(id)
			if err != nil {
				return 0, fmt.Errorf("模板 #%d 读取失败:%w", id, err)
			}
			if err := s.ValidateReferences(t); err != nil {
				return 0, fmt.Errorf("模板 #%d 引用校验未通过,整批未批准:%w", id, err)
			}
		}
	}
	now := time.Now()
	sub := s.db.Table("organizations").Select("id").
		Where("parent_agent_id = ? AND org_type = ?", agentTenantID, "enterprise")
	res := s.db.Model(&Template{}).
		Where("id IN ? AND review_status = ? AND tenant_id IN (?)", ids, ReviewPending, sub).
		Updates(map[string]any{
			"review_status": decision,
			"review_note":   note,
			"reviewed_by":   reviewerID,
			"reviewed_at":   now,
			"updated_at":    now,
		})
	return res.RowsAffected, res.Error
}

// Save 新建/更新(企业管理员)。每次更新都把 review_status 重置为 pending。
//
// 多矩阵兼容:
//   - 入参 KeywordGroupIDs 非空时,自动把数组第一个元素回填到 KeywordGroupID,
//     这样老的 executor 单矩阵分支仍能工作(向后兼容)。
//   - 入参 KeywordGroupIDs 为空但 KeywordGroupID 非零时,把 ID 包成单元素数组,
//     新 executor 走多矩阵分支也能命中正确的矩阵。
func (s *Service) Save(t *Template) error {
	t.Name = strings.TrimSpace(t.Name)
	if t.Name == "" {
		return errors.New("name required")
	}
	// cron 校验:空=仅手动触发(放行);非空必须是合法 5 段 cron,否则拒绝入库
	// (前端可视化调度产出的就是标准 5 段;乱码/非法表达式在此被挡住,不再静默存进库后永不执行)。
	t.ScheduleCron = strings.TrimSpace(t.ScheduleCron)
	if t.ScheduleCron != "" {
		if _, err := cronParser.Parse(t.ScheduleCron); err != nil {
			return errors.New("调度表达式(cron)不合法,请用上方「调度方式」可视化设置,或填写标准 5 段 cron")
		}
	}
	if err := s.normalizeKeywordGroups(t); err != nil {
		return err
	}
	// 引用资源严格校验:矩阵/提示词/知识条目/敏感模板/转化目标的存在性+租户归属+启用状态。
	// 保存时就把「配置了但执行期才发现失效」的坑挡在门外(错误点名到具体 id)。
	if err := s.ValidateReferences(t); err != nil {
		return err
	}
	// UI 已不再暴露 publish_mode 选项,统一锁成 auto;老接口若传 manual 也会被覆盖
	t.PublishMode = PublishModeAuto
	// 「自动任务审核」开关:企业需审核(默认)时保存即置 pending 等超管审核;
	// 企业免审时保存即自动通过(approved),企业可直接启用,无需平台逐次审核。
	if s.automationReviewRequired(t.TenantID) {
		t.ReviewStatus = ReviewPending
		t.ReviewedAt = nil
		t.ReviewNote = ""
		t.ReviewedBy = 0
	} else {
		now := time.Now()
		t.ReviewStatus = ReviewApproved
		t.ReviewedAt = &now
		t.ReviewNote = "企业已关闭自动任务审核,保存即自动通过"
		t.ReviewedBy = 0
	}
	t.Enabled = 0
	t.UpdatedAt = time.Now()
	if t.ID == 0 {
		t.CreatedAt = time.Now()
		return s.db.Create(t).Error
	}
	return s.scoped(t.TenantID).Model(&Template{}).Where("id = ?", t.ID).Updates(map[string]any{
		"name":                   t.Name,
		"description":            t.Description,
		"keyword_group_id":       t.KeywordGroupID,
		"keyword_group_ids":      t.KeywordGroupIDs,
		"keyword_group_strategy": t.KeywordGroupStrategy,
		"keyword_target_ids":     t.KeywordTargetIDs,
		"prompt_template_ids":    t.PromptTemplateIDs,
		"prompt_strategy":        t.PromptStrategy,
		"conversion_goal_ids":    t.ConversionGoalIDs,
		// provider_id / model_snapshot 刻意不在 Update map 内:对外响应已脱敏(不回传),
		// 若放入更新会被前端缺字段清零;它们仅在 Create 时写入,编辑保持原值(门户无模型选择器,通常为空)。
		"target_platforms":           t.TargetPlatforms,
		"platform_strategy":          t.PlatformStrategy,
		"target_account_ids":         t.TargetAccountIDs,
		"publish_mode":               t.PublishMode,
		"schedule_cron":              t.ScheduleCron,
		"auto_cover":                 t.AutoCover,
		"auto_inline_images":         t.AutoInlineImages,
		"cover_image_source":         t.CoverImageSource,
		"cover_gallery_category_id":  t.CoverGalleryCategoryID,
		"inline_image_source":        t.InlineImageSource,
		"inline_gallery_category_id": t.InlineGalleryCategoryID,
		"knowledge_item_ids":         t.KnowledgeItemIDs,
		"include_contact_info":       t.IncludeContactInfo,
		"generate_summary":           t.GenerateSummary,
		"sensitive_template_ids":     t.SensitiveTemplateIDs,
		"word_count_range":           t.WordCountRange,
		"analyze_target_customer":    t.AnalyzeTargetCustomer,
		"title_add_time_label":       t.TitleAddTimeLabel,
		"title_optimize":             t.TitleOptimize,
		"include_brand_in_title":     t.IncludeBrandInTitle,
		"media_square":               t.MediaSquare,
		"selfmedia":                  t.Selfmedia,
		"custom_sites":               t.CustomSites,
		"review_status":              t.ReviewStatus,
		"reviewed_at":                t.ReviewedAt,
		"review_note":                t.ReviewNote,
		"reviewed_by":                t.ReviewedBy,
		"enabled":                    0,
		"updated_at":                 t.UpdatedAt,
	}).Error
}

// SetMediaRotateCursor 推进外发媒体「轮流」游标(executor 每次派发后调)。
// 仅更新单列,不触发审核重置 / next_run_at 变化;不在 Save 的 Update map 里,故编辑模板不会重置它。
func (s *Service) SetMediaRotateCursor(tenantID, id int64, cursor int) error {
	return s.scoped(tenantID).Model(&Template{}).Where("id = ?", id).
		Update("media_rotate_cursor", cursor).Error
}

// automationReviewRequired 读企业「自动任务审核」开关。
// 查询失败 / 企业不存在(ErrNoRows 时 required 保持 1)一律从严返回 true(需审核),避免误放行。
func (s *Service) automationReviewRequired(tenantID int64) bool {
	required := int8(1)
	row := s.db.Raw("SELECT automation_review_required FROM organizations WHERE id = ?", tenantID).Row()
	_ = row.Scan(&required) // 无记录返回 ErrNoRows 且不改动 required,从严保留 1
	return required != 0
}

// normalizeKeywordGroups 在 Save 之前同步 KeywordGroupID / KeywordGroupIDs,
// 保证两个字段语义对齐,executor 走任意一条分支都能正确取值。
func (s *Service) normalizeKeywordGroups(t *Template) error {
	if t.KeywordGroupStrategy == "" {
		t.KeywordGroupStrategy = "random"
	}
	var ids []int64
	if len(t.KeywordGroupIDs) > 0 {
		if err := json.Unmarshal(t.KeywordGroupIDs, &ids); err != nil {
			return errors.New("keyword_group_ids 解析失败")
		}
		// 去掉非法 ID,保持数组紧凑
		cleaned := ids[:0]
		seen := map[int64]struct{}{}
		for _, v := range ids {
			if v <= 0 {
				continue
			}
			if _, ok := seen[v]; ok {
				continue
			}
			seen[v] = struct{}{}
			cleaned = append(cleaned, v)
		}
		ids = cleaned
	}
	if len(ids) == 0 && t.KeywordGroupID > 0 {
		ids = []int64{t.KeywordGroupID}
	}
	if len(ids) > 0 {
		if t.KeywordGroupID == 0 {
			t.KeywordGroupID = ids[0]
		}
		buf, err := json.Marshal(ids)
		if err != nil {
			return err
		}
		t.KeywordGroupIDs = buf
	}
	return nil
}

// Review 超管审核。
//
// 批准前重新校验引用资源:保存到审核之间配置可能已坏(资源被删/停用/换租户),
// 批准一个引用失效的模板等于批准一个夜里静默空转的任务。校验失败拒绝批准并回传原因。
func (s *Service) Review(id, reviewerID int64, decision, note string) error {
	if id <= 0 || reviewerID <= 0 {
		return errors.New("id and reviewer required")
	}
	if decision != ReviewApproved && decision != ReviewRejected {
		return errors.New("decision must be approved/rejected")
	}
	if decision == ReviewApproved {
		t, err := s.AdminGet(id)
		if err != nil {
			return err
		}
		if err := s.ValidateReferences(t); err != nil {
			return fmt.Errorf("模板引用校验未通过,不能批准:%w", err)
		}
	}
	now := time.Now()
	return s.db.Model(&Template{}).Where("id = ?", id).Updates(map[string]any{
		"review_status": decision,
		"review_note":   note,
		"reviewed_by":   reviewerID,
		"reviewed_at":   now,
		"updated_at":    now,
	}).Error
}

// BulkReview 批量审核(超管)。一次性把 ids 里仍处于 pending 的模板置为 decision。
// 只动 pending 的(WHERE review_status=pending),避免误覆盖已审结的;返回实际更新条数。
// 批量批准同样逐个校验引用:任一失效即整批拒绝(全有或全无,错误点名坏模板),
// 避免"批量过了一半"这种审计上说不清的状态。
func (s *Service) BulkReview(ids []int64, reviewerID int64, decision, note string) (int64, error) {
	if reviewerID <= 0 {
		return 0, errors.New("reviewer required")
	}
	if decision != ReviewApproved && decision != ReviewRejected {
		return 0, errors.New("decision must be approved/rejected")
	}
	if len(ids) == 0 {
		return 0, nil
	}
	if decision == ReviewApproved {
		for _, id := range ids {
			t, err := s.AdminGet(id)
			if err != nil {
				return 0, fmt.Errorf("模板 #%d 读取失败:%w", id, err)
			}
			if err := s.ValidateReferences(t); err != nil {
				return 0, fmt.Errorf("模板 #%d 引用校验未通过,整批未批准:%w", id, err)
			}
		}
	}
	now := time.Now()
	res := s.db.Model(&Template{}).
		Where("id IN ? AND review_status = ?", ids, ReviewPending).
		Updates(map[string]any{
			"review_status": decision,
			"review_note":   note,
			"reviewed_by":   reviewerID,
			"reviewed_at":   now,
			"updated_at":    now,
		})
	return res.RowsAffected, res.Error
}

// SetEnabled 启停。只能在 approved 状态下 enable。
//
// 免审企业(automation_review_required=0)无需在此特判:其模板在 Save 时已置 approved,
// 天然通过这里的校验。刻意不放宽"pending 也可启用",否则会与调度侧
// ListEnabledApproved(只取 review_status=approved)冲突,造成"已启用却永不被调度"的静默态。
func (s *Service) SetEnabled(tenantID, id int64, enabled int8) error {
	if enabled == 1 {
		var t Template
		if err := s.scoped(tenantID).First(&t, id).Error; err != nil {
			return err
		}
		if t.ReviewStatus != ReviewApproved {
			return errors.New("仅审核通过的模板可启用")
		}
	}
	return s.scoped(tenantID).Model(&Template{}).Where("id = ?", id).Updates(map[string]any{
		"enabled":    enabled,
		"updated_at": time.Now(),
	}).Error
}

type BulkSkipItem struct {
	ID     int64  `json:"id"`
	Reason string `json:"reason"`
}

type BulkSetEnabledResult struct {
	Updated      int            `json:"updated"`
	Skipped      int            `json:"skipped"`
	SkippedItems []BulkSkipItem `json:"skipped_items"`
}

func (s *Service) BulkSetEnabled(tenantID int64, ids []int64, enabled int8) (*BulkSetEnabledResult, error) {
	if tenantID <= 0 {
		return nil, errors.New("tenant_id required")
	}
	if enabled != 0 && enabled != 1 {
		return nil, errors.New("enabled 必须为 0 或 1")
	}
	result := &BulkSetEnabledResult{SkippedItems: []BulkSkipItem{}}
	byID := make(map[int64]*Template, len(ids))
	unique := make([]int64, 0, len(ids))
	for _, id := range ids {
		if _, seen := byID[id]; id <= 0 || seen {
			continue
		}
		byID[id] = nil
		unique = append(unique, id)
	}
	if len(unique) == 0 {
		return result, nil
	}
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var templates []*Template
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id", "review_status").
			Where("tenant_id = ? AND id IN ?", tenantID, unique).Find(&templates).Error; err != nil {
			return err
		}
		for _, template := range templates {
			byID[template.ID] = template
		}
		eligible := make([]int64, 0, len(templates))
		for _, id := range unique {
			template := byID[id]
			switch {
			case template == nil:
				result.SkippedItems = append(result.SkippedItems, BulkSkipItem{ID: id, Reason: "模板不存在"})
			case enabled == 1 && template.ReviewStatus != ReviewApproved:
				result.SkippedItems = append(result.SkippedItems, BulkSkipItem{ID: id, Reason: "仅审核通过的模板可启用"})
			default:
				eligible = append(eligible, id)
			}
		}
		result.Skipped = len(result.SkippedItems)
		result.Updated = len(eligible)
		if len(eligible) == 0 {
			return nil
		}
		return tx.Model(&Template{}).Where("tenant_id = ? AND id IN ?", tenantID, eligible).
			Updates(map[string]any{"enabled": enabled, "updated_at": time.Now()}).Error
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// BulkDelete 批量软删,返回成功删除的条数。
func (s *Service) BulkDelete(tenantID int64, ids []int64) (int64, error) {
	if tenantID <= 0 {
		return 0, errors.New("tenant_id required")
	}
	if len(ids) == 0 {
		return 0, nil
	}
	res := s.scoped(tenantID).Where("id IN ?", ids).Delete(&Template{})
	return res.RowsAffected, res.Error
}

// Delete 软删。
func (s *Service) Delete(tenantID, id int64) error {
	return s.scoped(tenantID).Delete(&Template{}, id).Error
}

// Get 单查。
func (s *Service) Get(tenantID, id int64) (*Template, error) {
	var t Template
	if err := s.scoped(tenantID).First(&t, id).Error; err != nil {
		return nil, err
	}
	return &t, nil
}

// MarkRun 由 executor 在跑完一次后写入 last_run_at。
func (s *Service) MarkRun(tenantID, id int64) error {
	now := time.Now()
	return s.scoped(tenantID).Model(&Template{}).Where("id = ?", id).Updates(map[string]any{
		"last_run_at": now,
		"updated_at":  now,
	}).Error
}

// ArtifactRow 「查看产物」列表行:模板产出的一篇文章 + 该文在 publish_records 的渠道汇总。
// 每次执行产出 1 篇文章,故按生成时间倒序的产物列表同时就是模板的执行历史时间线。
type ArtifactRow struct {
	ID        int64     `json:"id"`
	SeqNo     int64     `json:"seq_no"`
	Title     string    `json:"title"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
	// 发布记录汇总按 article_id 全算(含对该文的手动补发);total-success-failed 的差值即进行中。
	PublishTotal   int64            `json:"publish_total"`
	PublishSuccess int64            `json:"publish_success"`
	PublishFailed  int64            `json:"publish_failed"`
	PublishIntents []ArtifactIntent `json:"publish_intents"`
}

// ArtifactIntent 只暴露渠道派发状态与原因，不返回模板配置快照等敏感信息。
type ArtifactIntent struct {
	ArticleID int64  `json:"-"`
	Channel   string `json:"channel"`
	Status    string `json:"status"`
	LastError string `json:"last_error"`
}

// Artifacts 反查模板产物:本租户 articles.automation_template_id 命中的文章分页列表(迁移 0168)。
// 只读联查 article/publish 的 GORM 模型,不产生跨域写入;正文 mediumtext 不出库。
func (s *Service) Artifacts(tenantID, tplID int64, page, pageSize int) ([]ArtifactRow, int64, error) {
	if tenantID <= 0 || tplID <= 0 {
		return nil, 0, errors.New("tenant_id and template id required")
	}
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 || pageSize > 100 {
		pageSize = 20
	}
	where := "tenant_id = ? AND automation_template_id = ?"
	var total int64
	if err := s.db.Model(&article.Article{}).Where(where, tenantID, tplID).Count(&total).Error; err != nil {
		return nil, 0, err
	}
	rows := make([]ArtifactRow, 0, pageSize)
	if err := s.db.Model(&article.Article{}).Where(where, tenantID, tplID).
		Select("id, seq_no, title, status, created_at").
		Order("id DESC").Offset((page - 1) * pageSize).Limit(pageSize).
		Scan(&rows).Error; err != nil {
		return nil, 0, err
	}
	if len(rows) == 0 {
		return rows, total, nil
	}
	ids := make([]int64, len(rows))
	byID := make(map[int64]int, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
		byID[r.ID] = i
	}
	var stats []struct {
		ArticleID int64
		Total     int64
		Success   int64
		Failed    int64
	}
	if err := s.db.Model(&publish.Record{}).
		Select("article_id, COUNT(*) AS total, SUM(status = ?) AS success, SUM(status = ?) AS failed",
			publish.StatusSuccess, publish.StatusFailed).
		Where("tenant_id = ? AND article_id IN ?", tenantID, ids).
		Group("article_id").Scan(&stats).Error; err != nil {
		return nil, 0, err
	}
	for _, st := range stats {
		if i, ok := byID[st.ArticleID]; ok {
			rows[i].PublishTotal = st.Total
			rows[i].PublishSuccess = st.Success
			rows[i].PublishFailed = st.Failed
		}
	}
	var intents []ArtifactIntent
	if err := s.db.Model(&PublishIntent{}).
		Select("article_id, channel, status, last_error").
		Where("tenant_id = ? AND article_id IN ?", tenantID, ids).
		Order("id ASC").Scan(&intents).Error; err != nil {
		return nil, 0, err
	}
	for _, intent := range intents {
		if i, ok := byID[intent.ArticleID]; ok {
			// 旧 worker 把 created=0/skipped=N 误记为 done。只在产物视图
			// 校正展示语义，不改历史意图与发布记录，也不触发补派。
			if intent.Status == IntentDone && strings.HasPrefix(intent.LastError, "created=0 ") {
				intent.Status = IntentSkipped
				intent.LastError = "历史派发未创建发布记录（旧版本未保存逐账号原因）：" + intent.LastError
			}
			rows[i].PublishIntents = append(rows[i].PublishIntents, intent)
		}
	}
	return rows, total, nil
}

// ListEnabledApproved 扫所有"已审核通过 + 启用 + 有 cron"的模板,给 scheduler 注册。
//
// 跨租户:scheduler 是平台级跑批,这里不带 tenant 过滤;但联表企业生命周期预过滤 ——
// 停用(status!=1)/软删/已迁出节点/非企业/服务已过期的租户,其模板不进调度表
// (后台链路不经过 HTTP TenantGate,此处是对等门禁;认领执行后 executor 还会二次校验)。
func (s *Service) ListEnabledApproved() ([]Template, error) {
	var rows []Template
	if err := s.db.Where(
		"review_status = ? AND enabled = 1 AND schedule_cron <> ''",
		ReviewApproved,
	).Where(
		`tenant_id IN (SELECT id FROM organizations
			WHERE deleted_at IS NULL AND status = 1 AND org_type = 'enterprise'
			  AND migration_status <> 'migrated'
			  AND (service_expires_at IS NULL OR service_expires_at > NOW()))`,
	).Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// EnsureRunnableTenant 后台执行前的企业生命周期二次校验(与 HTTP TenantGate 同口径):
// 企业须存在、未删、启用、org_type=enterprise、未迁出、服务未过期。
// 调度扫描(ListEnabledApproved)已预过滤;这里在【认领后、副作用(LLM/计费/外发)前】再查一次,
// 拦住「扫描到执行之间企业被停用/到期」的窗口。
func (s *Service) EnsureRunnableTenant(tenantID int64) error {
	var row struct {
		Status          int8
		OrgType         string
		MigrationStatus string
		ServiceExpires  *time.Time `gorm:"column:service_expires_at"`
	}
	err := s.db.Table("organizations").
		Select("status", "org_type", "migration_status", "service_expires_at").
		Where("id = ? AND deleted_at IS NULL", tenantID).
		Take(&row).Error
	if err != nil {
		return fmt.Errorf("企业不存在或已删除")
	}
	switch {
	case row.OrgType != "enterprise":
		return fmt.Errorf("非企业租户不可运行自动任务")
	case row.Status != 1:
		return fmt.Errorf("企业已停用")
	case row.MigrationStatus == "migrated":
		return fmt.Errorf("企业已迁出至独立节点")
	case row.ServiceExpires != nil && time.Now().After(*row.ServiceExpires):
		return fmt.Errorf("企业服务已到期")
	}
	return nil
}
