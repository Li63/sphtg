// Package knowledge 管理企业知识库。
//
// 强制约束:
//   - 所有 SQL 操作必须带 tenant_id 过滤(由 service 层 scope 保证,handler 也再校验一次)
//   - tenant_id <= 0 永远拒绝(注释里写了"不允许 0")
//   - chromem 向量按 tenant 隔离(每 tenant 独立 collection,见 infra/vector.Store)
//
// 写入流程(创建/更新 item):
//  1. 事务里 INSERT/UPDATE knowledge_items,标记 embedding_status=processing
//  2. 同事务删旧 chunks SQL 行
//  3. 应用层切片(chunker v2,段落感知)
//  4. **一次 batch** 调 embedding.Service.Embed 拿全部向量
//  5. 调 vector.Store.AddChunks 把 (id, content, embedding, metadata) 落盘 chromem
//  6. 成功:INSERT knowledge_chunks SQL 行 + 更新 item.embedding_status=ready+chunk_count
//  7. 失败:item.embedding_status=failed,embedding_error 写错误,chunks 表保持空
//
// 检索流程(SearchOptions):
//  1. 一次 embed(query, 加上 title-aware 前置词)
//  2. chromem Query 取候选(默认 topK*candidateMultiplier,可被 reranker 用)
//  3. 同时走 metadata where 过滤(如 visibility=site_public)
//  4. 上层按需做相似度阈值 / 同 item 去重 / 顶 topK 截断
package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"go.uber.org/zap"
	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/domain/embedding"
	"github.com/yuanxujie/geo-system/internal/infra/vector"
	"github.com/yuanxujie/geo-system/internal/pkg/seqno"
)

// Item knowledge_items 模型。
type Item struct {
	ID          int64  `gorm:"primaryKey" json:"id"`
	SeqNo       int64  `gorm:"column:seq_no;not null;default:0" json:"seq_no"` // 每租户展示序号(装饰用,业务仍用 id)
	TenantID    int64  `gorm:"not null" json:"tenant_id"`
	Title       string `gorm:"size:200;not null" json:"title"`
	Content     string `gorm:"type:mediumtext;not null" json:"content"`
	ContentType string `gorm:"size:20;not null;default:'markdown'" json:"content_type"`
	Source      string `gorm:"size:200;not null;default:''" json:"source"`
	// SourceType 来源类型(需求5):manual=手动录入 / file=文档上传 / web=网页导入 / template=内置模板。
	SourceType string `gorm:"column:source_type;size:16;not null;default:'manual'" json:"source_type"`
	// CategoryID 知识库分类:0=默认分类(虚拟桶);>0 关联 knowledge_categories.id。
	CategoryID      int64           `gorm:"not null;default:0" json:"category_id"`
	Tags            json.RawMessage `gorm:"type:json" json:"tags,omitempty"`
	ChunkCount      int             `gorm:"not null;default:0" json:"chunk_count"`
	EmbeddingStatus string          `gorm:"size:20;not null;default:'pending'" json:"embedding_status"`
	EmbeddingError  string          `gorm:"size:500;not null;default:''" json:"embedding_error"`
	EmbeddedAt      *time.Time      `json:"embedded_at,omitempty"`
	CreatedBy       int64           `gorm:"not null;default:0" json:"created_by"`
	CreatedAt       time.Time       `json:"created_at"`
	UpdatedAt       time.Time       `json:"updated_at"`
	DeletedAt       gorm.DeletedAt  `gorm:"index" json:"-"`
	// Visibility 不落 knowledge_items 表,由 List 时按 chunks 聚合填充。
	// 取值 "site_public" / "internal_only";chunks 为空时回退 "internal_only"。
	Visibility string `gorm:"-" json:"visibility,omitempty"`
}

func (Item) TableName() string { return "knowledge_items" }

// BeforeCreate 为新条目分配每租户展示序号 seq_no(并发安全,见 pkg/seqno)。
func (i *Item) BeforeCreate(tx *gorm.DB) error {
	return seqno.Assign(tx, &i.SeqNo, i.TenantID, seqno.EntityKnowledgeItems)
}

// ChunkRow knowledge_chunks 模型。
type ChunkRow struct {
	ID         int64     `gorm:"primaryKey" json:"id"`
	TenantID   int64     `gorm:"not null" json:"tenant_id"`
	ItemID     int64     `gorm:"not null" json:"item_id"`
	ChunkIndex int       `gorm:"not null" json:"chunk_index"`
	Content    string    `gorm:"type:text;not null" json:"content"`
	Visibility string    `gorm:"size:20;not null;default:'internal_only'" json:"visibility"`
	TokenCount int       `gorm:"not null;default:0" json:"token_count"`
	VectorRef  string    `gorm:"size:80;not null;default:''" json:"vector_ref"`
	CreatedAt  time.Time `json:"created_at"`
}

func (ChunkRow) TableName() string { return "knowledge_chunks" }

// Visibility 常量(M11 起):AI 客服只检索 VisibilitySitePublic。
const (
	VisibilityInternal   = "internal_only"
	VisibilitySitePublic = "site_public"
)

const (
	StatusPending    = "pending"
	StatusProcessing = "processing"
	StatusReady      = "ready"
	StatusFailed     = "failed"
)

// ListOpts 列表查询。TenantID 必填(handler 层把 caller 的 tenant 注入)。
// CategoryID 用指针区分「不限分类(nil)」与「筛选默认分类 category_id=0(&0)」。
// SortBy/SortOrder 控制排序:SortBy 必须命中白名单(见 orderClause),否则连同缺省一律回退 id DESC。
type ListOpts struct {
	TenantID   int64
	Keyword    string
	Status     string
	CategoryID *int64
	SortBy     string // 排序字段:title / seq_no / chunk_count / created_at / updated_at / id;其它一律忽略
	SortOrder  string // 排序方向:asc / desc(大小写不敏感);缺省按升序,但仅在 SortBy 命中白名单时生效
	Page       int
	PageSize   int
}

// allowedSortColumns 白名单:外部排序字段 → 真实 DB 列名。
// 用白名单杜绝把用户输入直接拼进 ORDER BY 造成 SQL 注入(GORM 的 Order 接受原始字符串)。
// 注:title 在 List 里走应用层「自然序」(见 pageByNaturalTitle),不经 orderClause;
// 仍保留在白名单中作为兜底(自然序路径若被移除,DB 字典序仍可用)。
var allowedSortColumns = map[string]string{
	"title":       "title",
	"seq_no":      "seq_no",
	"chunk_count": "chunk_count",
	"created_at":  "created_at",
	"updated_at":  "updated_at",
	"id":          "id",
}

// orderClause 把 (sortBy, sortOrder) 解析成安全的 ORDER BY 子句。
//
//   - sortBy 不在白名单 → 回退 "id DESC"(保持历史默认:最新优先)
//   - sortOrder 仅识别 desc(大小写不敏感),其余视为升序
//   - 非 id 列追加 ", id DESC" 作为稳定次序,避免同值行在翻页间抖动(如同名标题)
func orderClause(sortBy, sortOrder string) string {
	col, ok := allowedSortColumns[strings.TrimSpace(sortBy)]
	if !ok {
		return "id DESC"
	}
	dir := "ASC"
	if strings.EqualFold(strings.TrimSpace(sortOrder), "desc") {
		dir = "DESC"
	}
	if col == "id" {
		return "id " + dir
	}
	return col + " " + dir + ", id DESC"
}

// Reranker 可选的二次重排接口。
//
// Search 默认不重排;若注入 reranker,候选数自动放大到 TopK*CandidateMultiplier 后
// 再交给它重排,最终取 TopK。
type Reranker interface {
	Rerank(ctx context.Context, query string, hits []SearchHit) ([]SearchHit, error)
}

// Service 知识库域服务。
type Service struct {
	db       *gorm.DB
	vec      *vector.Store
	embed    *embedding.Service
	log      *zap.Logger
	chunk    ChunkOptions
	reranker Reranker
	// fetcher 浏览器渲染抓取 / PDF-OCR 兜底(需求5):由 app.go 注入 pybrowser.Client;nil=只用 Go 原生解析。
	fetcher DocFetcher
}

// DocFetcher 文档强解析回落(需求5):网页渲染抓取(SPA/公众号)+ PDF 扫描件 OCR。
// 由 pybrowser.Client 实现,经 SetDocFetcher 注入(setter 避免 domain→infra 循环依赖)。
type DocFetcher interface {
	IngestFetchURL(ctx context.Context, url, proxyURL string) (title, content string, err error)
	IngestParsePDF(ctx context.Context, pdf []byte) (content string, ocrUsed bool, err error)
}

// SetDocFetcher 注入渲染/OCR 兜底器(需求5)。
func (s *Service) SetDocFetcher(f DocFetcher) { s.fetcher = f }

// NewService 构造知识库 service。log 可为 nil,内部用 zap.NewNop 兜底。
// embed 可为 nil:此时 Service 不会做 batch 预计算,落回 chromem 内部逐条 embed 路径。
// 生产环境强烈建议传入 embed,以启用 batch 化。
func NewService(db *gorm.DB, vec *vector.Store, embed *embedding.Service, log *zap.Logger) *Service {
	if log == nil {
		log = zap.NewNop()
	}
	return &Service{
		db:    db,
		vec:   vec,
		embed: embed,
		log:   log,
		chunk: ChunkOptions{MaxChars: 1000, Overlap: 200},
	}
}

// SetReranker 注入重排器(可热切换)。传 nil 关闭重排。
func (s *Service) SetReranker(r Reranker) { s.reranker = r }

// scoped 强制 tenant_id 过滤的 GORM session。所有查询经此入口。
func (s *Service) scoped(tenantID int64) *gorm.DB {
	return s.db.Where("tenant_id = ?", tenantID)
}

// CreateInput 新建 item 的入参。
type CreateInput struct {
	TenantID    int64
	Title       string
	Content     string
	ContentType string
	Source      string
	SourceType  string // manual / file / web / template;空=manual
	CategoryID  int64  // 知识库分类;0=默认分类
	Tags        json.RawMessage
	CreatedBy   int64
}

// Create 新建 item 并同步切片入向量。
//
// 同步执行:对中小型知识(几 KB ~ 几十 KB)能在数秒内完成,UX 上前端 loading 即可。
// 大文档(>100KB)将来可改异步,见 TODO。
func (s *Service) Create(ctx context.Context, in CreateInput) (*Item, error) {
	if in.TenantID <= 0 {
		return nil, errors.New("tenant_id must be > 0 for knowledge")
	}
	in.Title = strings.TrimSpace(in.Title)
	in.Content = strings.TrimSpace(in.Content)
	if in.Title == "" || in.Content == "" {
		return nil, errors.New("title and content required")
	}
	if in.ContentType == "" {
		in.ContentType = "markdown"
	}

	if in.SourceType == "" {
		in.SourceType = "manual"
	}
	item := &Item{
		TenantID:        in.TenantID,
		Title:           in.Title,
		Content:         in.Content,
		ContentType:     in.ContentType,
		Source:          in.Source,
		SourceType:      in.SourceType,
		CategoryID:      in.CategoryID,
		Tags:            in.Tags,
		EmbeddingStatus: StatusProcessing,
		CreatedBy:       in.CreatedBy,
	}
	if err := s.db.Create(item).Error; err != nil {
		return nil, err
	}

	if err := s.embedAndPersist(ctx, item); err != nil {
		s.markFailed(item.ID, err)
		return item, fmt.Errorf("embed: %w", err)
	}
	return item, nil
}

// UpdateInput 编辑 item。CategoryID 用指针:nil=不改分类,非 nil=改到该分类(0=默认分类)。
type UpdateInput struct {
	ID          int64
	TenantID    int64
	Title       string
	Content     string
	ContentType string
	Source      string
	CategoryID  *int64
	Tags        json.RawMessage
}

// Update 更新并重新 embed。
//
// 流程:
//  1. SQL UPDATE knowledge_items + 重置 embedding_status=processing
//  2. SQL DELETE knowledge_chunks WHERE item_id
//  3. chromem DeleteByItem(tenantID, itemID)
//  4. 切片 + batch embed + AddChunks(预计算向量)
//  5. SQL INSERT knowledge_chunks + 更新 status=ready
//
// 任一失败标 failed,留 error 给运维看。已删除的旧向量不回滚(否则需要事务跨越 chromem,太重)。
func (s *Service) Update(ctx context.Context, in UpdateInput) (*Item, error) {
	if in.ID <= 0 || in.TenantID <= 0 {
		return nil, errors.New("id and tenant_id required")
	}
	in.Title = strings.TrimSpace(in.Title)
	in.Content = strings.TrimSpace(in.Content)
	if in.Title == "" || in.Content == "" {
		return nil, errors.New("title and content required")
	}

	// 防越权:必须按 tenant_id 查到才更新
	var item Item
	if err := s.scoped(in.TenantID).First(&item, in.ID).Error; err != nil {
		return nil, err
	}

	updates := map[string]any{
		"title":            in.Title,
		"content":          in.Content,
		"content_type":     in.ContentType,
		"source":           in.Source,
		"tags":             in.Tags,
		"embedding_status": StatusProcessing,
		"embedding_error":  "",
		"chunk_count":      0,
		"updated_at":       time.Now(),
	}
	if in.CategoryID != nil {
		updates["category_id"] = *in.CategoryID
	}
	if err := s.scoped(in.TenantID).Model(&Item{}).Where("id = ?", in.ID).Updates(updates).Error; err != nil {
		return nil, err
	}

	if err := s.scoped(in.TenantID).Where("item_id = ?", in.ID).Delete(&ChunkRow{}).Error; err != nil {
		return nil, fmt.Errorf("delete old chunks: %w", err)
	}
	if err := s.vec.DeleteByItem(ctx, in.TenantID, in.ID); err != nil {
		s.log.Warn("knowledge.update: delete old vectors failed (continuing)",
			zap.Int64("tenant_id", in.TenantID),
			zap.Int64("item_id", in.ID),
			zap.Error(err))
	}

	item.Title = in.Title
	item.Content = in.Content
	item.ContentType = in.ContentType
	item.Source = in.Source

	if err := s.embedAndPersist(ctx, &item); err != nil {
		s.markFailed(item.ID, err)
		return &item, fmt.Errorf("embed: %w", err)
	}
	return &item, nil
}

// embedAndPersist 切片 + 向量入库 + SQL chunks 写入 + 标 ready。
//
// 关键优化:
//   - 每片的 EmbedText = "[Title]\n\n[Content]",让标题语境进入向量空间(召回提升)
//   - 一次 batch 调 embedding.Service.Embed(N 段一发),省 N-1 次 HTTP RTT
//   - chromem 收到预计算向量后跳过内部 embed fn
func (s *Service) embedAndPersist(ctx context.Context, item *Item) error {
	chunks := Split(item.Content, item.ContentType, s.chunk)
	if len(chunks) == 0 {
		// 内容全空白被 trim 掉。标 ready,chunk_count=0。
		return s.scoped(item.TenantID).Model(&Item{}).Where("id = ?", item.ID).Updates(map[string]any{
			"embedding_status": StatusReady,
			"chunk_count":      0,
			"embedded_at":      time.Now(),
			"updated_at":       time.Now(),
		}).Error
	}

	embedTexts := make([]string, len(chunks))
	titlePrefix := strings.TrimSpace(item.Title)
	for i, ck := range chunks {
		body := ck.EmbedText
		if body == "" {
			body = ck.Content
		}
		if titlePrefix != "" {
			embedTexts[i] = titlePrefix + "\n\n" + body
		} else {
			embedTexts[i] = body
		}
	}

	// 一次 batch 调 /v1/embeddings,把 N 次 HTTP 压成 1 次。
	// embed 为 nil 时(仅历史构造路径)落回 chromem 内部逐条 embed。
	var precomputed [][]float32
	if s.embed != nil {
		vecs, err := s.embed.Embed(ctx, item.TenantID, embedTexts)
		if err != nil {
			return fmt.Errorf("batch embed: %w", err)
		}
		precomputed = vecs
		// 维度护栏:首条 embed 成功后写入元数据;非首次则校验。
		if len(precomputed) > 0 && len(precomputed[0]) > 0 {
			dim := len(precomputed[0])
			providerBase, model := s.embed.ProviderSignature(item.TenantID)
			if err := s.assertVectorDim(item.TenantID, providerBase, model, dim); err != nil {
				return err
			}
		}
	}

	vChunks := make([]vector.Chunk, 0, len(chunks))
	for i, ck := range chunks {
		var vec []float32
		if i < len(precomputed) {
			vec = precomputed[i]
		}
		vChunks = append(vChunks, vector.Chunk{
			ID:        fmt.Sprintf("kb-%d-%d", item.ID, ck.Index),
			Content:   ck.Content,
			EmbedText: embedTexts[i],
			Embedding: vec,
			Metadata: map[string]string{
				"item_id":     fmt.Sprintf("%d", item.ID),
				"chunk_index": fmt.Sprintf("%d", ck.Index),
				"visibility":  VisibilityInternal,
			},
		})
	}
	if err := s.vec.AddChunks(ctx, item.TenantID, vChunks); err != nil {
		return err
	}

	rows := make([]ChunkRow, 0, len(chunks))
	for _, ck := range chunks {
		rows = append(rows, ChunkRow{
			TenantID:   item.TenantID,
			ItemID:     item.ID,
			ChunkIndex: ck.Index,
			Content:    ck.Content,
			TokenCount: ck.TokenEst,
			VectorRef:  fmt.Sprintf("kb-%d-%d", item.ID, ck.Index),
		})
	}
	if err := s.db.CreateInBatches(rows, 200).Error; err != nil {
		if rbErr := s.vec.DeleteByItem(ctx, item.TenantID, item.ID); rbErr != nil {
			s.log.Warn("knowledge.embed: rollback vectors failed",
				zap.Int64("tenant_id", item.TenantID),
				zap.Int64("item_id", item.ID),
				zap.Error(rbErr))
		}
		return fmt.Errorf("insert chunks: %w", err)
	}

	now := time.Now()
	return s.scoped(item.TenantID).Model(&Item{}).Where("id = ?", item.ID).Updates(map[string]any{
		"embedding_status": StatusReady,
		"chunk_count":      len(chunks),
		"embedded_at":      now,
		"embedding_error":  "",
		"updated_at":       now,
	}).Error
}

// markFailed 标失败并记录错误。
func (s *Service) markFailed(itemID int64, err error) {
	msg := err.Error()
	if len(msg) > 500 {
		msg = msg[:500]
	}
	s.db.Model(&Item{}).Where("id = ?", itemID).Updates(map[string]any{
		"embedding_status": StatusFailed,
		"embedding_error":  msg,
		"updated_at":       time.Now(),
	})
}

// Get 单查(强 tenant 隔离)。
func (s *Service) Get(tenantID, id int64) (*Item, error) {
	var it Item
	if err := s.scoped(tenantID).First(&it, id).Error; err != nil {
		return nil, err
	}
	return &it, nil
}

// CountItems 当前租户已上传的知识库条目总数(不分状态)。
//
// 给 portal AI 辅助"上下文准备度"徽章用 — 知道用户有没有素材可用,
// 没有就提示"先去知识库上传业务说明 / FAQ"。
// 用 context 是为了让上层超时时能取消 DB 查询。
func (s *Service) CountItems(ctx context.Context, tenantID int64) (int, error) {
	if tenantID <= 0 {
		return 0, errors.New("tenant_id required")
	}
	var n int64
	if err := s.scoped(tenantID).Model(&Item{}).WithContext(ctx).Count(&n).Error; err != nil {
		return 0, err
	}
	return int(n), nil
}

// List 分页列表。
//
// 排序:
//   - 数值/日期列(seq_no/chunk_count/created_at/updated_at/id)走 DB ORDER BY + LIMIT,高效。
//   - title 列走「自然序」(应用层):DB 字典序会把「10、」排在「2-1、」之前,违反人类直觉;
//     改为按「数字段比数值、其余比码点」比较(见 naturalCompare)。知识条目按租户量级小且经人工
//     整理,故先取轻量 (id,title) 全量自然排序再切页(不把 content 读进内存),分页后再补全字段。
func (s *Service) List(opts ListOpts) ([]Item, int64, error) {
	if opts.TenantID <= 0 {
		return nil, 0, errors.New("tenant_id required")
	}
	var total int64
	if err := s.listFilterQuery(opts).Count(&total).Error; err != nil {
		return nil, 0, err
	}
	if opts.Page <= 0 {
		opts.Page = 1
	}
	if opts.PageSize <= 0 || opts.PageSize > 200 {
		opts.PageSize = 20
	}
	var rows []Item
	var err error
	if strings.TrimSpace(opts.SortBy) == "title" {
		rows, err = s.pageByNaturalTitle(opts)
	} else {
		err = s.listFilterQuery(opts).
			Order(orderClause(opts.SortBy, opts.SortOrder)).
			Offset((opts.Page - 1) * opts.PageSize).
			Limit(opts.PageSize).
			Find(&rows).Error
	}
	if err != nil {
		return nil, 0, err
	}
	if len(rows) > 0 {
		ids := make([]int64, 0, len(rows))
		for _, r := range rows {
			ids = append(ids, r.ID)
		}
		// 聚合每个 item 的可见性:只要存在任意一个 site_public chunk 就视为已开。
		// SetItemVisibility 是整体切换,正常情况下同一 item 的 chunks visibility 一致;
		// 若历史数据出现混合状态,也以"已开"为准,与开关 UI 语义一致。
		type aggRow struct {
			ItemID    int64
			HasPublic int
		}
		var aggs []aggRow
		if err := s.db.Model(&ChunkRow{}).
			Select("item_id, MAX(CASE WHEN visibility = ? THEN 1 ELSE 0 END) AS has_public", VisibilitySitePublic).
			Where("tenant_id = ? AND item_id IN ?", opts.TenantID, ids).
			Group("item_id").
			Scan(&aggs).Error; err == nil {
			m := make(map[int64]bool, len(aggs))
			for _, a := range aggs {
				m[a.ItemID] = a.HasPublic > 0
			}
			for i := range rows {
				if m[rows[i].ID] {
					rows[i].Visibility = VisibilitySitePublic
				} else {
					rows[i].Visibility = VisibilityInternal
				}
			}
		} else {
			s.log.Warn("knowledge.list: aggregate visibility failed (fallback internal_only)",
				zap.Int64("tenant_id", opts.TenantID),
				zap.Error(err))
			for i := range rows {
				rows[i].Visibility = VisibilityInternal
			}
		}
	}
	return rows, total, nil
}

// listFilterQuery 按 opts 的过滤条件(keyword/status/category)构造一个独立查询 session。
// 每次调用都从 scoped(tenant) 起新链,便于在 Count / 自然排序两阶段安全复用同一组过滤条件
// (复用同一个已 Count 过的 *gorm.DB 会把条件带串,故这里每次新建)。
func (s *Service) listFilterQuery(opts ListOpts) *gorm.DB {
	q := s.scoped(opts.TenantID).Model(&Item{})
	if k := strings.TrimSpace(opts.Keyword); k != "" {
		like := "%" + k + "%"
		q = q.Where("title LIKE ? OR source LIKE ?", like, like)
	}
	if opts.Status != "" {
		q = q.Where("embedding_status = ?", opts.Status)
	}
	if opts.CategoryID != nil {
		q = q.Where("category_id = ?", *opts.CategoryID)
	}
	return q
}

// pageByNaturalTitle 取「标题自然序」的某一页。
//
// 两阶段:① 轻量取全部 (id,title) 自然排序、切出本页 id;② 按本页 id 补全 Item 字段并保序。
// 这样既能做 DB 无法表达的自然序,又不必把全部 content 读进内存。越界页返回空切片。
func (s *Service) pageByNaturalTitle(opts ListOpts) ([]Item, error) {
	type idTitle struct {
		ID    int64
		Title string
	}
	var pairs []idTitle
	if err := s.listFilterQuery(opts).Select("id", "title").Find(&pairs).Error; err != nil {
		return nil, err
	}
	desc := strings.EqualFold(strings.TrimSpace(opts.SortOrder), "desc")
	sort.SliceStable(pairs, func(i, j int) bool {
		c := naturalCompare(pairs[i].Title, pairs[j].Title)
		if c == 0 {
			// 同名标题按 id 稳定排序,避免翻页抖动。
			if desc {
				return pairs[i].ID > pairs[j].ID
			}
			return pairs[i].ID < pairs[j].ID
		}
		if desc {
			return c > 0
		}
		return c < 0
	})

	start := (opts.Page - 1) * opts.PageSize
	if start < 0 || start >= len(pairs) {
		return nil, nil
	}
	end := min(start+opts.PageSize, len(pairs))
	pageIDs := make([]int64, 0, end-start)
	for _, p := range pairs[start:end] {
		pageIDs = append(pageIDs, p.ID)
	}

	var items []Item
	if err := s.scoped(opts.TenantID).Where("id IN ?", pageIDs).Find(&items).Error; err != nil {
		return nil, err
	}
	byID := make(map[int64]Item, len(items))
	for _, it := range items {
		byID[it.ID] = it
	}
	ordered := make([]Item, 0, len(pageIDs))
	for _, id := range pageIDs {
		if it, ok := byID[id]; ok {
			ordered = append(ordered, it)
		}
	}
	return ordered, nil
}

// naturalCompare 自然序比较两个字符串:把串拆成「数字段」与「非数字段」交替的块,
// 数字段按数值比较(忽略前导零、用长度+逐位避免大数溢出),非数字段按 Unicode 码点比较。
// 返回 <0 / 0 / >0。用途:知识库标题「1、2-1、2-2、10、11」按人类直觉排序,
// 而非字典序的「1、10、11、2-1」。仅识别 ASCII 数字(全角数字按普通字符处理)。
func naturalCompare(a, b string) int {
	ar, br := []rune(a), []rune(b)
	i, j := 0, 0
	for i < len(ar) && j < len(br) {
		aDigit, bDigit := isASCIIDigit(ar[i]), isASCIIDigit(br[j])
		switch {
		case aDigit && bDigit:
			ie := i
			for ie < len(ar) && isASCIIDigit(ar[ie]) {
				ie++
			}
			je := j
			for je < len(br) && isASCIIDigit(br[je]) {
				je++
			}
			if c := compareNumericRunes(ar[i:ie], br[j:je]); c != 0 {
				return c
			}
			i, j = ie, je
		case aDigit != bDigit:
			// 一侧数字一侧非数字:数字段优先(排在前)。
			if aDigit {
				return -1
			}
			return 1
		default:
			if ar[i] != br[j] {
				if ar[i] < br[j] {
					return -1
				}
				return 1
			}
			i++
			j++
		}
	}
	// 公共前缀相同:短串在前。
	switch {
	case i < len(ar):
		return 1
	case j < len(br):
		return -1
	default:
		return 0
	}
}

func isASCIIDigit(r rune) bool { return r >= '0' && r <= '9' }

// compareNumericRunes 比较两段纯数字 rune(忽略前导零)。
func compareNumericRunes(a, b []rune) int {
	a, b = trimLeadingZeroRunes(a), trimLeadingZeroRunes(b)
	if len(a) != len(b) {
		if len(a) < len(b) {
			return -1
		}
		return 1
	}
	for k := range a {
		if a[k] != b[k] {
			if a[k] < b[k] {
				return -1
			}
			return 1
		}
	}
	return 0
}

// trimLeadingZeroRunes 去掉前导零;全零(如 "000")保留最后一个零。
func trimLeadingZeroRunes(a []rune) []rune {
	k := 0
	for k < len(a)-1 && a[k] == '0' {
		k++
	}
	return a[k:]
}

// FilterPublicChunks 给定 (item_id, chunk_index) 对的列表,返回哪些是 site_public 可对外引用。
//
// 历史用途:AI 客服检索后做严格过滤,把 internal_only 的剔掉。
// v2 起 chromem metadata 已带 visibility,主路径直接走 SearchOptions.WhereVisibility;
// 本函数保留为兜底——历史数据 metadata 缺失时也能拦截。
func (s *Service) FilterPublicChunks(tenantID int64, itemIDs []int64, chunkIndexes []int) (map[int64]map[int]bool, error) {
	if tenantID <= 0 || len(itemIDs) == 0 || len(itemIDs) != len(chunkIndexes) {
		return nil, nil
	}
	itemSet := make(map[int64]bool, len(itemIDs))
	for _, id := range itemIDs {
		itemSet[id] = true
	}
	uniqIDs := make([]int64, 0, len(itemSet))
	for id := range itemSet {
		uniqIDs = append(uniqIDs, id)
	}
	var rows []ChunkRow
	err := s.db.Select("item_id, chunk_index").
		Where("tenant_id = ? AND visibility = ? AND item_id IN ?",
			tenantID, VisibilitySitePublic, uniqIDs).
		Find(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make(map[int64]map[int]bool, len(uniqIDs))
	for _, r := range rows {
		m := out[r.ItemID]
		if m == nil {
			m = map[int]bool{}
			out[r.ItemID] = m
		}
		m[r.ChunkIndex] = true
	}
	return out, nil
}

// SetItemVisibility 把指定 item 下所有 chunks 的 visibility 一次性改成 v。
//
// 双写:
//  1. SQL knowledge_chunks.visibility (主表,审计/兜底)
//  2. chromem metadata.visibility (检索时直接 where 过滤)
//
// chromem 同步失败仅记 warn,不阻断 SQL,因为:
//   - SQL FilterPublicChunks 仍能兜底,不会错放 internal 资料;
//   - chromem 同步可由运维触发"重新 embed"修复。
func (s *Service) SetItemVisibility(ctx context.Context, tenantID, itemID int64, v string) error {
	if tenantID <= 0 || itemID <= 0 {
		return errors.New("tenant_id and item id required")
	}
	if v != VisibilityInternal && v != VisibilitySitePublic {
		return errors.New("invalid visibility")
	}
	var it Item
	if err := s.scoped(tenantID).First(&it, itemID).Error; err != nil {
		return err
	}
	if err := s.db.Model(&ChunkRow{}).
		Where("tenant_id = ? AND item_id = ?", tenantID, itemID).
		Update("visibility", v).Error; err != nil {
		return err
	}
	// 同步 chromem metadata。
	var rows []ChunkRow
	if err := s.db.Select("chunk_index").
		Where("tenant_id = ? AND item_id = ?", tenantID, itemID).
		Find(&rows).Error; err != nil {
		s.log.Warn("knowledge.visibility: list chunks failed (chromem not synced)",
			zap.Int64("tenant_id", tenantID),
			zap.Int64("item_id", itemID),
			zap.Error(err))
		return nil
	}
	ids := make([]string, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, fmt.Sprintf("kb-%d-%d", itemID, r.ChunkIndex))
	}
	if err := s.vec.UpdateMetadataByID(ctx, tenantID, ids, func(md map[string]string) {
		md["visibility"] = v
	}); err != nil {
		s.log.Warn("knowledge.visibility: update chromem metadata failed (sql still updated)",
			zap.Int64("tenant_id", tenantID),
			zap.Int64("item_id", itemID),
			zap.Error(err))
	}
	return nil
}

// BulkDelete 批量软删 item + 硬删对应 chunks。tenant_id 强制过滤。
// 返回成功删除的 item 条数。chunks 删除失败不阻塞,只记日志,因为 item 删除已落库。
func (s *Service) BulkDelete(ctx context.Context, tenantID int64, ids []int64) (int64, error) {
	if tenantID <= 0 {
		return 0, errors.New("tenant_id required")
	}
	if len(ids) == 0 {
		return 0, nil
	}
	res := s.scoped(tenantID).Where("id IN ?", ids).Delete(&Item{})
	if res.Error != nil {
		return 0, res.Error
	}
	_ = s.db.Where("tenant_id = ? AND item_id IN ?", tenantID, ids).Delete(&ChunkRow{}).Error
	for _, id := range ids {
		if err := s.vec.DeleteByItem(ctx, tenantID, id); err != nil {
			s.log.Warn("knowledge.bulkDelete: delete vectors failed (item already soft-deleted)",
				zap.Int64("tenant_id", tenantID),
				zap.Int64("item_id", id),
				zap.Error(err))
		}
	}
	return res.RowsAffected, nil
}

// SetCategory 批量把若干知识条目移动到目标分类(category_id=0=默认分类)。
// 只改 category_id,不触发重新 embed(分类是归档元数据,与向量内容无关)。
// 返回成功移动的条数。
func (s *Service) SetCategory(tenantID int64, ids []int64, categoryID int64) (int64, error) {
	if tenantID <= 0 {
		return 0, errors.New("tenant_id required")
	}
	if len(ids) == 0 {
		return 0, nil
	}
	res := s.scoped(tenantID).Model(&Item{}).Where("id IN ?", ids).
		Update("category_id", categoryID)
	return res.RowsAffected, res.Error
}

func (s *Service) Delete(ctx context.Context, tenantID, id int64) error {
	var it Item
	if err := s.scoped(tenantID).First(&it, id).Error; err != nil {
		return err
	}
	if err := s.scoped(tenantID).Delete(&Item{}, id).Error; err != nil {
		return err
	}
	if err := s.scoped(tenantID).Where("item_id = ?", id).Delete(&ChunkRow{}).Error; err != nil {
		return err
	}
	if err := s.vec.DeleteByItem(ctx, tenantID, id); err != nil {
		return fmt.Errorf("vector delete: %w", err)
	}
	return nil
}

// SearchHit RAG 检索结果。
type SearchHit struct {
	ItemID     int64   `json:"item_id"`
	ChunkIndex int     `json:"chunk_index"`
	Content    string  `json:"content"`
	Similarity float32 `json:"similarity"`
	ItemTitle  string  `json:"item_title,omitempty"`
}

// SearchOptions 检索参数。
//
// 用法:
//
//	hits, err := svc.SearchWithOptions(ctx, tenantID, query, knowledge.SearchOptions{
//	    TopK: 5,
//	    MinScore: 0.30,           // AI 客服建议 0.30,文章生成 0.20,Portal 0
//	    DedupByItem: true,        // 同一 item 最多取 1~MaxPerItem 个 chunk
//	    MaxPerItem: 2,
//	    WhereVisibility: knowledge.VisibilitySitePublic, // 留空不过滤
//	    CandidateMultiplier: 3,   // chromem 取 TopK*3 候选,再过滤/重排
//	})
type SearchOptions struct {
	TopK                int
	MinScore            float32
	DedupByItem         bool
	MaxPerItem          int    // DedupByItem 为 true 时生效;<=0 视为 1
	WhereVisibility     string // "" / "site_public" / "internal_only"
	CandidateMultiplier int    // <=1 视为 1
	// ContainsKeyword 走 chromem $contains,实现简易 hybrid:
	// 命中文档中必须包含该子串(精确匹配)。空则不限。
	ContainsKeyword string
	// ItemIDs 仅检索这些 knowledge_items 的 chunk(「手动选择知识库」)。空=不限(检索全部)。
	// chromem 的 Where 只支持精确匹配、无 $in 集合操作,故走「放大候选 + 命中后按 item 集合后置过滤」。
	// 为避免大库下「全局 top-candK 候选里恰好没有选中 item 的 chunk」导致漏召回(甚至静默降级为无知识库),
	// SearchWithOptions 在 ItemIDs 非空时会把候选数抬到全库 chunk 总量,让选中范围内的所有 chunk 都参与排序,
	// 从而保证「只用这几个知识库」语义无损召回。
	ItemIDs []int64
}

func (o SearchOptions) withDefaults() SearchOptions {
	if o.TopK <= 0 {
		o.TopK = 5
	}
	if o.MaxPerItem <= 0 {
		o.MaxPerItem = 1
	}
	if o.CandidateMultiplier <= 1 {
		o.CandidateMultiplier = 1
	}
	return o
}

// Search 在指定 tenant 的知识库里检索 topK 相似 chunk(向后兼容老调用方)。
//
// 物理隔离:vector.Store.Query 走 tenant 自己的 collection,不可能跨租户。
// 应用层防御:返回的 metadata.tenant_id 必须与入参一致(否则拒绝,记日志)。
func (s *Service) Search(ctx context.Context, tenantID int64, query string, topK int) ([]SearchHit, error) {
	return s.SearchWithOptions(ctx, tenantID, query, SearchOptions{TopK: topK})
}

// SearchWithOptions 是检索主入口,新代码统一走它。
func (s *Service) SearchWithOptions(ctx context.Context, tenantID int64, query string, opts SearchOptions) ([]SearchHit, error) {
	if tenantID <= 0 {
		return nil, errors.New("tenant_id required")
	}
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, errors.New("query text required")
	}
	opts = opts.withDefaults()

	// 一次 embed query。embed 为 nil 时让 chromem fallback。
	var queryVec []float32
	if s.embed != nil {
		vecs, err := s.embed.Embed(ctx, tenantID, []string{query})
		if err != nil {
			return nil, err
		}
		if len(vecs) > 0 {
			queryVec = vecs[0]
		}
	}

	// 「手动选择知识库」:构造选中 item 集合(过滤掉非法 id;若净空则视为不限)。
	var itemIDSet map[int64]bool
	if len(opts.ItemIDs) > 0 {
		set := make(map[int64]bool, len(opts.ItemIDs))
		for _, id := range opts.ItemIDs {
			if id > 0 {
				set[id] = true
			}
		}
		if len(set) > 0 {
			itemIDSet = set
		}
	}

	candK := max(opts.TopK*opts.CandidateMultiplier, opts.TopK)
	if itemIDSet != nil {
		// 手动选库:item 过滤靠候选返回后的后置筛选(chromem 无 $in),而 chromem 是在【全库】算相似度后取 top-candK。
		// 若 candK < 全库 chunk 数,选中 item 里相似度全局排名靠后的 chunk 会进不了候选池 → 后置过滤后漏召回、
		// 甚至 hits 为空静默降级为「无知识库生成」。故把 candK 抬到全库总量(Store 内部仍会按集合大小 clamp,
		// 空库会提前返回),让选中范围内所有 chunk 都参与排序,保证「只用这几个库」语义无损。
		if total, cerr := s.vec.CollectionCount(tenantID); cerr == nil && total > candK {
			candK = total
		}
	}

	vecOpts := vector.QueryOptions{
		TopK:            candK,
		QueryEmbedding:  queryVec,
		QueryTextBackup: query,
	}
	if opts.WhereVisibility != "" {
		vecOpts.Where = map[string]string{"visibility": opts.WhereVisibility}
	}
	if opts.ContainsKeyword != "" {
		vecOpts.WhereDocument = map[string]string{"$contains": opts.ContainsKeyword}
	}

	results, err := s.vec.QueryWithOptions(ctx, tenantID, vecOpts)
	if err != nil {
		// 维度异常直接透传:handler 会据此返回结构化 dim_mismatch 提示,
		// 前端可以引导用户去"重建向量库"。
		return nil, err
	}

	hits := make([]SearchHit, 0, len(results))
	itemIDs := make([]int64, 0, len(results))
	for _, r := range results {
		// 二次防御:metadata.tenant_id 必须与入参一致。
		if r.Metadata["tenant_id"] != fmt.Sprintf("%d", tenantID) {
			return nil, fmt.Errorf("tenant isolation violated: vector belongs to %q, requested %d",
				r.Metadata["tenant_id"], tenantID)
		}
		if r.Similarity < opts.MinScore {
			continue
		}
		var itemID int64
		_, _ = fmt.Sscanf(r.Metadata["item_id"], "%d", &itemID)
		// 手动选择知识库:只保留命中「选中 item 集合」的 chunk(chromem 无 $in,这里后置精确过滤)。
		if itemIDSet != nil && !itemIDSet[itemID] {
			continue
		}
		var chunkIndex int
		_, _ = fmt.Sscanf(r.Metadata["chunk_index"], "%d", &chunkIndex)
		hits = append(hits, SearchHit{
			ItemID:     itemID,
			ChunkIndex: chunkIndex,
			Content:    r.Content,
			Similarity: r.Similarity,
		})
		itemIDs = append(itemIDs, itemID)
	}

	// 可选 reranker(注入式)。在去重/截断前执行,因为 rerank 后的顺序才有意义。
	if s.reranker != nil && len(hits) > 0 {
		reranked, rerr := s.reranker.Rerank(ctx, query, hits)
		if rerr == nil {
			hits = reranked
		} else {
			s.log.Warn("knowledge.search: reranker failed (continuing with vector order)",
				zap.Int64("tenant_id", tenantID),
				zap.Error(rerr))
		}
	}

	if opts.DedupByItem {
		hits = dedupHitsByItem(hits, opts.MaxPerItem)
	}
	if len(hits) > opts.TopK {
		hits = hits[:opts.TopK]
	}

	// 补 item title(给前端展示)。批查 + 内存合并。
	itemIDs = itemIDs[:0]
	for _, h := range hits {
		itemIDs = append(itemIDs, h.ItemID)
	}
	if len(itemIDs) > 0 {
		var items []Item
		if err := s.scoped(tenantID).Where("id IN ?", itemIDs).Find(&items).Error; err == nil {
			titleMap := make(map[int64]string, len(items))
			for _, it := range items {
				titleMap[it.ID] = it.Title
			}
			for i := range hits {
				hits[i].ItemTitle = titleMap[hits[i].ItemID]
			}
		}
	}
	return hits, nil
}

// dedupHitsByItem 同 item 最多保留 maxPerItem 片(分数最高的优先)。
// 输入 hits 应已按 similarity 降序;不假设,这里也兜底排一次。
func dedupHitsByItem(hits []SearchHit, maxPerItem int) []SearchHit {
	if len(hits) == 0 {
		return hits
	}
	if maxPerItem <= 0 {
		maxPerItem = 1
	}
	sorted := make([]SearchHit, len(hits))
	copy(sorted, hits)
	sort.SliceStable(sorted, func(i, j int) bool {
		return sorted[i].Similarity > sorted[j].Similarity
	})
	count := make(map[int64]int, len(sorted))
	out := make([]SearchHit, 0, len(sorted))
	for _, h := range sorted {
		if count[h.ItemID] >= maxPerItem {
			continue
		}
		count[h.ItemID]++
		out = append(out, h)
	}
	return out
}
