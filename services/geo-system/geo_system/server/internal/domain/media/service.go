// Package media · 企业图库(仅图片),支持本地上传、外链登记与 AI 生成入库。
//
// 设计:
//   - 强制 kind=image。非图片在 handler 层就拒绝
//   - 文件存放路径:storage/uploads/<tenant_id>/<yyyymm>/<random>.<ext>
//   - 数据库表名沿用 media_items(避免破坏性迁移);对外业务称"图库"
package media

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"time"

	"gorm.io/gorm"
)

const (
	// KindImage 唯一允许的种类。
	KindImage = "image"

	SourceUpload      = "upload"
	SourceAIGenerated = "ai_generated"
	SourceImport      = "import"
)

// IsImageMIME 判断 MIME 是否为图片(用于 handler 层拒绝非图片)。
func IsImageMIME(mime string) bool {
	return strings.HasPrefix(strings.ToLower(mime), "image/")
}

// IsImageExt 按扩展名识别图片(MIME 不可用时兜底)。
func IsImageExt(ext string) bool {
	switch strings.ToLower(ext) {
	case ".jpg", ".jpeg", ".png", ".gif", ".webp", ".bmp", ".svg", ".ico", ".avif", ".heic":
		return true
	}
	return false
}

// Item 图库条目(底层表 media_items)。Kind 字段固定 'image'。
type Item struct {
	ID        int64  `gorm:"primaryKey" json:"id"`
	TenantID  int64  `gorm:"not null" json:"tenant_id"`
	Kind      string `gorm:"size:20;not null;default:'image'" json:"kind"`
	Name      string `gorm:"size:200;not null" json:"name"`
	URL       string `gorm:"size:500;not null" json:"url"`
	ThumbURL  string `gorm:"size:500;not null;default:''" json:"thumb_url"`
	MIME      string `gorm:"size:80;not null;default:''" json:"mime"`
	SizeBytes uint64 `gorm:"not null;default:0" json:"size_bytes"`
	Source    string `gorm:"size:40;not null;default:'upload'" json:"source"`
	// CategoryID 图库分类:0=默认分类(虚拟桶);>0 关联 image_categories.id。
	CategoryID int64  `gorm:"not null;default:0" json:"category_id"`
	Prompt     string `gorm:"type:mediumtext" json:"prompt,omitempty"`
	// Description 图片标注/描述(多模态模型自动生成,可人工二次修改/重标注),用于按标注智能选图(0117)。
	Description string `gorm:"type:text;not null;default:''" json:"description"`
	// AnnotationStatus 标注状态:none=未标注 / pending=标注中 / done=已标注 / failed=失败。
	AnnotationStatus string          `gorm:"size:20;not null;default:'none'" json:"annotation_status"`
	Tags             json.RawMessage `gorm:"type:json" json:"tags,omitempty"`
	Extra            json.RawMessage `gorm:"type:json" json:"extra,omitempty"`
	CreatedBy        int64           `gorm:"not null;default:0" json:"created_by"`
	CreatedAt        time.Time       `json:"created_at"`
	UpdatedAt        time.Time       `json:"updated_at"`
	DeletedAt        gorm.DeletedAt  `gorm:"index" json:"-"`
}

func (Item) TableName() string { return "media_items" }

// CreateInput 新建媒体条目入参。
type CreateInput struct {
	TenantID   int64
	Kind       string
	Name       string
	URL        string
	ThumbURL   string
	MIME       string
	SizeBytes  uint64
	Source     string
	CategoryID int64
	Prompt     string
	Tags       json.RawMessage
	Extra      json.RawMessage
	CreatedBy  int64
}

// ListOpts 列表筛选。
//
// CategoryID 用指针区分「不限分类(nil)」与「筛选默认分类 category_id=0(&0)」:
// 0 是合法分类(默认桶),不能用零值当“不限”。
type ListOpts struct {
	TenantID   int64
	Kind       string
	Source     string
	Keyword    string
	CategoryID *int64
	Page       int
	PageSize   int
}

// Service 媒体库域服务。
type Service struct {
	db *gorm.DB
}

func NewService(db *gorm.DB) *Service { return &Service{db: db} }

func (s *Service) scoped(tenantID int64) *gorm.DB {
	return s.db.Where("tenant_id = ?", tenantID)
}

// List 列表。
func (s *Service) List(opts ListOpts) ([]Item, int64, error) {
	if opts.TenantID <= 0 {
		return nil, 0, errors.New("tenant_id required")
	}
	q := s.scoped(opts.TenantID).Model(&Item{})
	if opts.Kind != "" {
		q = q.Where("kind = ?", opts.Kind)
	}
	if opts.Source != "" {
		q = q.Where("source = ?", opts.Source)
	}
	if opts.CategoryID != nil {
		q = q.Where("category_id = ?", *opts.CategoryID)
	}
	if k := strings.TrimSpace(opts.Keyword); k != "" {
		q = q.Where("name LIKE ?", "%"+k+"%")
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	if opts.Page <= 0 {
		opts.Page = 1
	}
	if opts.PageSize <= 0 || opts.PageSize > 200 {
		opts.PageSize = 24
	}
	var rows []Item
	if err := q.Order("id DESC").
		Offset((opts.Page - 1) * opts.PageSize).
		Limit(opts.PageSize).
		Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

// Create 新建。强制 kind=image。
func (s *Service) Create(in CreateInput) (*Item, error) {
	if in.TenantID <= 0 {
		return nil, errors.New("tenant_id required")
	}
	if strings.TrimSpace(in.URL) == "" {
		return nil, errors.New("url required")
	}
	// 图库只允许 image
	in.Kind = KindImage
	if in.Source == "" {
		in.Source = SourceUpload
	}
	if in.Name == "" {
		in.Name = "未命名"
	}
	it := &Item{
		TenantID:   in.TenantID,
		Kind:       in.Kind,
		Name:       in.Name,
		URL:        in.URL,
		ThumbURL:   in.ThumbURL,
		MIME:       in.MIME,
		SizeBytes:  in.SizeBytes,
		Source:     in.Source,
		CategoryID: in.CategoryID,
		Prompt:     in.Prompt,
		Tags:       in.Tags,
		Extra:      in.Extra,
		CreatedBy:  in.CreatedBy,
	}
	if err := s.db.Create(it).Error; err != nil {
		return nil, err
	}
	return it, nil
}

// Get 单查(强 tenant 隔离)。
func (s *Service) Get(tenantID, id int64) (*Item, error) {
	var it Item
	if err := s.scoped(tenantID).First(&it, id).Error; err != nil {
		return nil, err
	}
	return &it, nil
}

// BulkDelete 批量软删,返回成功删除的条数。
func (s *Service) BulkDelete(tenantID int64, ids []int64) (int64, error) {
	if tenantID <= 0 {
		return 0, errors.New("tenant_id required")
	}
	if len(ids) == 0 {
		return 0, nil
	}
	res := s.scoped(tenantID).Where("id IN ?", ids).Delete(&Item{})
	return res.RowsAffected, res.Error
}

// Delete 软删。
func (s *Service) Delete(tenantID, id int64) error {
	res := s.scoped(tenantID).Delete(&Item{}, id)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return errors.New("not found")
	}
	return nil
}

// Rename 重命名(其它字段不可变,避免误改 URL 失联)。
func (s *Service) Rename(tenantID, id int64, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("name cannot be empty")
	}
	return s.scoped(tenantID).Model(&Item{}).Where("id = ?", id).
		Updates(map[string]any{"name": name, "updated_at": time.Now()}).Error
}

// CountByCategory 统计某分类下的图片数(强租户隔离)。
// categoryID=0 即默认分类。供生成文章「从图库分类选图」前校验该分类是否为空。
func (s *Service) CountByCategory(tenantID, categoryID int64) (int64, error) {
	if tenantID <= 0 {
		return 0, errors.New("tenant_id required")
	}
	var n int64
	err := s.scoped(tenantID).Model(&Item{}).
		Where("category_id = ?", categoryID).Count(&n).Error
	return n, err
}

// CategoryCounts 返回该租户每个分类(含默认分类 0)的图片数,供图库左侧导航显示「分类(N)」。
// 一次聚合查询拿全,避免前端逐分类 N+1。
func (s *Service) CategoryCounts(tenantID int64) (map[int64]int64, error) {
	if tenantID <= 0 {
		return nil, errors.New("tenant_id required")
	}
	type row struct {
		CategoryID int64
		C          int64
	}
	var rows []row
	if err := s.scoped(tenantID).Model(&Item{}).
		Select("category_id, COUNT(*) AS c").
		Group("category_id").Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make(map[int64]int64, len(rows))
	for _, r := range rows {
		out[r.CategoryID] = r.C
	}
	return out, nil
}

// GetRandomByCategory 在某分类下随机取一张图(强租户隔离)。categoryID=0 即默认分类。
// 用于生成文章「从图库分类随机选图」:封面取一张、每个正文插图占位符各取一张。
// 分类为空时返回 (nil, nil),由调用方决定降级/报错策略。
func (s *Service) GetRandomByCategory(tenantID, categoryID int64) (*Item, error) {
	if tenantID <= 0 {
		return nil, errors.New("tenant_id required")
	}
	var it Item
	err := s.scoped(tenantID).
		Where("category_id = ? AND kind = ?", categoryID, KindImage).
		Order("RAND()").Limit(1).First(&it).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &it, nil
}

// 标注状态枚举。
const (
	AnnotationNone    = "none"
	AnnotationPending = "pending"
	AnnotationDone    = "done"
	AnnotationFailed  = "failed"
)

// SetAnnotationStatus 仅更新标注状态(如标注中 pending / 失败 failed 占位)。
func (s *Service) SetAnnotationStatus(tenantID, id int64, status string) error {
	return s.scoped(tenantID).Model(&Item{}).Where("id = ?", id).
		Updates(map[string]any{"annotation_status": status, "updated_at": time.Now()}).Error
}

// ClaimForFirstAnnotation 原子认领"首次标注"权:仅当状态不在 (pending,done) 时把它抢成 pending。
// 返回 true=本调用抢到(独占首次标注+计费权);false=别人正在标注或已标注(不应重复标注/重复计费)。
//
// 修「并发标注重复扣费」(审查 high):firstTime 单看内存快照在并发(重建批处理/双击/上传自动标注在途)下
// 会让两条路径都判 firstTime=true 各扣一次。以 DB 级条件 UPDATE 的 RowsAffected==1 作为唯一计费凭证根治。
func (s *Service) ClaimForFirstAnnotation(tenantID, id int64) (bool, error) {
	res := s.scoped(tenantID).Model(&Item{}).
		Where("id = ? AND annotation_status NOT IN ?", id, []string{AnnotationPending, AnnotationDone}).
		Updates(map[string]any{"annotation_status": AnnotationPending, "updated_at": time.Now()})
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected == 1, nil
}

// UpdateAnnotation 写入图片标注(description + 可选 tags),并把状态置 done。
// 自动标注完成、或用户人工二次修改/重新标注后调用。tags 为 nil 时不动既有 tags。
func (s *Service) UpdateAnnotation(tenantID, id int64, description string, tags []string) error {
	if tenantID <= 0 || id <= 0 {
		return errors.New("tenant_id and id required")
	}
	updates := map[string]any{
		"description":       strings.TrimSpace(description),
		"annotation_status": AnnotationDone,
		"updated_at":        time.Now(),
	}
	if tags != nil {
		tagsJSON, _ := json.Marshal(tags)
		updates["tags"] = json.RawMessage(tagsJSON)
	}
	res := s.scoped(tenantID).Model(&Item{}).Where("id = ?", id).Updates(updates)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return errors.New("not found")
	}
	return nil
}

// PickByAnnotation 在某分类下按标注(description + name + tags)匹配 query 关键词,挑一张最相关的图(智能选图)。
// 只在「已标注 done」的图里按文本命中度排序;query 为空 / 无任何命中时返回 (nil, nil),由调用方回落随机选图。
// MVP:简易文本匹配(关键词 LIKE 命中计数),不引入向量库。
func (s *Service) PickByAnnotation(tenantID, categoryID int64, query string) (*Item, error) {
	if tenantID <= 0 {
		return nil, errors.New("tenant_id required")
	}
	kws := keywordsOf(query)
	if len(kws) == 0 {
		return nil, nil
	}
	// 只在已标注图里匹配;上限 500 条(取最近的)防分类沉淀数千张时每次配图全表扫描。
	var items []Item
	if err := s.scoped(tenantID).
		Where("category_id = ? AND kind = ? AND annotation_status = ?", categoryID, KindImage, AnnotationDone).
		Order("id DESC").Limit(500).
		Find(&items).Error; err != nil {
		return nil, err
	}
	best, bestScore := -1, 0
	for i := range items {
		hay := strings.ToLower(items[i].Description + " " + items[i].Name + " " + string(items[i].Tags))
		score := 0
		for _, kw := range kws {
			if strings.Contains(hay, kw) {
				score++
			}
		}
		if score > bestScore {
			best, bestScore = i, score
		}
	}
	if best < 0 || bestScore == 0 {
		return nil, nil // 没有任何关键词命中 → 回落随机
	}
	return &items[best], nil
}

// keywordsOf 把查询串切成小写关键词:英文/数字按分隔切词;连续中文额外做 2-gram(提高短查询召回)。
func keywordsOf(query string) []string {
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	add := func(w string) {
		w = strings.TrimSpace(w)
		if len([]rune(w)) < 2 || seen[w] {
			return
		}
		seen[w] = true
		out = append(out, w)
	}
	for _, f := range strings.FieldsFunc(query, func(r rune) bool {
		return r == ' ' || r == ',' || r == '，' || r == '、' || r == '。' || r == '.' || r == '/' || r == '-' || r == '_' || r == '\n' || r == '\t'
	}) {
		add(f)
	}
	runes := []rune(query)
	for i := 0; i+1 < len(runes); i++ {
		if isCJK(runes[i]) && isCJK(runes[i+1]) {
			add(string(runes[i : i+2]))
		}
	}
	if len(out) > 24 {
		out = out[:24]
	}
	return out
}

func isCJK(r rune) bool { return r >= 0x4e00 && r <= 0x9fff }

// ── 语义向量智能选图(R8;向量存 media_item_embeddings 单独表,不污染 media_items 热路径) ──

// ListByCategoryForRebuild 列出某分类(categoryID 为 nil=全部分类)的全部图片,供「重建智能选图向量」批处理。
// 返回 description/tags/annotation_status,调用方据 status 决定:未标注→标注(计费)+建向量;已标注→仅重建向量(免费)。
func (s *Service) ListByCategoryForRebuild(tenantID int64, categoryID *int64) ([]Item, error) {
	if tenantID <= 0 {
		return nil, errors.New("tenant_id required")
	}
	q := s.scoped(tenantID).Where("kind = ?", KindImage)
	if categoryID != nil {
		q = q.Where("category_id = ?", *categoryID)
	}
	var items []Item
	err := q.Order("id DESC").Find(&items).Error
	return items, err
}

// SetEmbedding 落/更新某图片的语义向量(标注成功后调)。sig=embedding 来源签名,换源后据此失效旧向量。
func (s *Service) SetEmbedding(tenantID, mediaID int64, vec []float32, sig string) error {
	if tenantID <= 0 || mediaID <= 0 || len(vec) == 0 || strings.TrimSpace(sig) == "" {
		return nil
	}
	return s.db.Exec(
		`INSERT INTO media_item_embeddings (media_item_id, tenant_id, embed_sig, embedding, updated_at)
		 VALUES (?, ?, ?, ?, ?)
		 ON DUPLICATE KEY UPDATE embed_sig=VALUES(embed_sig), embedding=VALUES(embedding), updated_at=VALUES(updated_at)`,
		mediaID, tenantID, sig, encodeVec(vec), time.Now(),
	).Error
}

// PickByEmbedding 在某分类的已标注图里按语义向量余弦相似度挑最贴近 queryVec 的一张(R8 智能选图)。
// 只比较 embed_sig 与当前一致、维度一致的向量;无任何可比向量时返回 (nil,nil),由调用方回落关键词/随机。
func (s *Service) PickByEmbedding(tenantID, categoryID int64, queryVec []float32, sig string) (*Item, error) {
	if tenantID <= 0 || len(queryVec) == 0 || strings.TrimSpace(sig) == "" {
		return nil, nil
	}
	var items []Item
	if err := s.scoped(tenantID).
		Where("category_id = ? AND kind = ? AND annotation_status = ?", categoryID, KindImage, AnnotationDone).
		Order("id DESC").Limit(500).
		Find(&items).Error; err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, nil
	}
	ids := make([]int64, len(items))
	for i := range items {
		ids[i] = items[i].ID
	}
	type embRow struct {
		MediaItemID int64
		Embedding   []byte
	}
	var rows []embRow
	if err := s.db.Table("media_item_embeddings").
		Select("media_item_id, embedding").
		Where("tenant_id = ? AND media_item_id IN ? AND embed_sig = ?", tenantID, ids, sig).
		Find(&rows).Error; err != nil {
		return nil, err
	}
	vecByID := make(map[int64][]float32, len(rows))
	for _, r := range rows {
		vecByID[r.MediaItemID] = decodeVec(r.Embedding)
	}
	best, bestScore := -1, float64(-2) // 余弦 ∈ [-1,1],-2 作初值
	for i := range items {
		vec := vecByID[items[i].ID]
		if len(vec) != len(queryVec) {
			continue // 维度不一致(换源/历史向量)→ 跳过
		}
		if score := cosine(queryVec, vec); score > bestScore {
			best, bestScore = i, score
		}
	}
	if best < 0 {
		return nil, nil
	}
	return &items[best], nil
}

// encodeVec 把 float32 向量编码成小端字节串(4 字节/维)。
func encodeVec(v []float32) []byte {
	b := make([]byte, 4*len(v))
	for i, f := range v {
		binary.LittleEndian.PutUint32(b[i*4:], math.Float32bits(f))
	}
	return b
}

// decodeVec 反解 encodeVec 产出的字节串。
func decodeVec(b []byte) []float32 {
	n := len(b) / 4
	v := make([]float32, n)
	for i := 0; i < n; i++ {
		v[i] = math.Float32frombits(binary.LittleEndian.Uint32(b[i*4:]))
	}
	return v
}

// cosine 余弦相似度;任一零向量返回 -1(视作最不相关)。
func cosine(a, b []float32) float64 {
	var dot, na, nb float64
	for i := range a {
		dot += float64(a[i]) * float64(b[i])
		na += float64(a[i]) * float64(a[i])
		nb += float64(b[i]) * float64(b[i])
	}
	if na == 0 || nb == 0 {
		return -1
	}
	return dot / (math.Sqrt(na) * math.Sqrt(nb))
}

// MoveToCategory 批量把若干图片移动到目标分类(强租户隔离),返回成功移动的条数。
// targetCategoryID=0 即移回默认分类。调用方负责校验 targetCategoryID 属于本租户。
func (s *Service) MoveToCategory(tenantID int64, ids []int64, targetCategoryID int64) (int64, error) {
	if tenantID <= 0 {
		return 0, errors.New("tenant_id required")
	}
	if len(ids) == 0 {
		return 0, nil
	}
	res := s.scoped(tenantID).Model(&Item{}).
		Where("id IN ?", ids).
		Updates(map[string]any{"category_id": targetCategoryID, "updated_at": time.Now()})
	return res.RowsAffected, res.Error
}
