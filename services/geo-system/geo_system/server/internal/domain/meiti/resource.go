// resource.go 资源表 CRUD + 列表查询(本地缓存,前端筛选不依赖上游)。
package meiti

import (
	"errors"
	"strings"
	"time"

	"gorm.io/gorm"
)

// ResourceRepository 提供资源缓存的本地查询。写路径仅由 sync.go 内部使用。
type ResourceRepository struct {
	db *gorm.DB
}

// NewResourceRepository 构造。
func NewResourceRepository(db *gorm.DB) *ResourceRepository {
	return &ResourceRepository{db: db}
}

// ListOpts 资源列表查询参数。字符串字段为空表示不过滤。
type ListOpts struct {
	ProviderID int64
	ModelID    int
	ModelIn    []int // 非空时限定 model_id IN(...);用于 admin 一次性列出"全部支持类型"
	Keyword    string
	Area       string
	Category   string
	Platform   string
	Industry   string
	AIInclude  string // 传 "any" 表示"有 AI 收录(非空)";否则按精确匹配
	PriceMin   float64
	PriceMax   float64
	Status     int    // 0 默认只看正常(status=1);传 -100 表示不过滤
	SortBy     string // price_asc / price_desc / weight_desc / id_desc(默认)
	Page       int
	PageSize   int
}

// List 分页查询本地资源缓存。
func (r *ResourceRepository) List(opts ListOpts) ([]Resource, int64, error) {
	q := r.db.Model(&Resource{})
	if opts.ProviderID > 0 {
		q = q.Where("provider_id = ?", opts.ProviderID)
	}
	if opts.ModelID > 0 {
		q = q.Where("model_id = ?", opts.ModelID)
	} else if len(opts.ModelIn) > 0 {
		q = q.Where("model_id IN ?", opts.ModelIn)
	}
	if opts.Keyword != "" {
		like := "%" + strings.TrimSpace(opts.Keyword) + "%"
		q = q.Where("name LIKE ?", like)
	}
	if opts.Area != "" {
		q = q.Where("area = ?", opts.Area)
	}
	if opts.Category != "" {
		q = q.Where("category = ?", opts.Category)
	}
	if opts.Platform != "" {
		q = q.Where("platform = ?", opts.Platform)
	}
	if opts.Industry != "" {
		q = q.Where("industry = ?", opts.Industry)
	}
	if opts.AIInclude == "any" {
		q = q.Where("ai_include <> ''")
	} else if opts.AIInclude != "" {
		q = q.Where("ai_include LIKE ?", "%"+opts.AIInclude+"%")
	}
	if opts.PriceMin > 0 {
		q = q.Where("price >= ?", opts.PriceMin)
	}
	if opts.PriceMax > 0 {
		q = q.Where("price <= ?", opts.PriceMax)
	}
	switch {
	case opts.Status == -100:
		// 不过滤
	case opts.Status != 0:
		q = q.Where("status = ?", opts.Status)
	default:
		// 默认只展示正常资源,避免企业看到暂停/删除的媒体。
		q = q.Where("status = ?", 1)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}

	switch opts.SortBy {
	case "price_asc":
		q = q.Order("price ASC, resource_id DESC")
	case "price_desc":
		q = q.Order("price DESC, resource_id DESC")
	case "weight_desc":
		q = q.Order("weight DESC, resource_id DESC")
	default:
		q = q.Order("resource_id DESC")
	}
	if opts.Page <= 0 {
		opts.Page = 1
	}
	if opts.PageSize <= 0 || opts.PageSize > 200 {
		opts.PageSize = 20
	}
	var rows []Resource
	if err := q.Offset((opts.Page - 1) * opts.PageSize).Limit(opts.PageSize).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

// GetMany 按 (model_id, resource_ids) 取多条,用于下单前批量校验 + 拿锁定价。
func (r *ResourceRepository) GetMany(providerID int64, modelID int, ids []int64) ([]Resource, error) {
	if providerID <= 0 || modelID <= 0 || len(ids) == 0 {
		return nil, nil
	}
	var rows []Resource
	if err := r.db.Where("provider_id = ? AND model_id = ? AND resource_id IN ?", providerID, modelID, ids).Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// Get 单查(按本地自增 id)。
func (r *ResourceRepository) Get(id int64) (*Resource, error) {
	var row Resource
	if err := r.db.First(&row, id).Error; err != nil {
		return nil, err
	}
	return &row, nil
}

// GetByResource 按 (model_id, resource_id) 单查;不存在返回 nil。
func (r *ResourceRepository) GetByResource(providerID int64, modelID int, resourceID int64) (*Resource, error) {
	var row Resource
	err := r.db.Where("provider_id = ? AND model_id = ? AND resource_id = ?", providerID, modelID, resourceID).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

// DistinctValues 取某 model 下某列的去重非空值(供前端筛选下拉动态生成)。
//
// column 只允许白名单列,避免 SQL 注入。
func (r *ResourceRepository) DistinctValues(providerID int64, modelID int, column string) ([]string, error) {
	allowed := map[string]bool{"area": true, "category": true, "platform": true, "industry": true}
	if !allowed[column] {
		return nil, errors.New("不支持的筛选列")
	}
	var vals []string
	q := r.db.Model(&Resource{}).
		Where("provider_id = ? AND model_id = ? AND "+column+" <> ''", providerID, modelID).
		Distinct().
		Order(column+" ASC").
		Pluck(column, &vals)
	if err := q.Error; err != nil {
		return nil, err
	}
	return vals, nil
}

// PurgeUnsupportedAndExcluded 清理本地缓存里不应再存在的资源,使表自愈收敛:
//   - model_id 不在 supported 列表内的(已排除的 8 类历史残留);
//   - 名称命中任一排除关键词的(测试/测测 等)。
//
// 在每次全量同步开始时调用。删除的是纯缓存(可重新同步),且历史订单已在 extra 里
// 快照了资源名/价,不依赖本表,故删除安全。返回受影响行数(尽力,失败不阻断同步)。
func (r *ResourceRepository) PurgeUnsupportedAndExcluded(providerID int64, supported []int, keywords []string) (int64, error) {
	var affected int64
	if len(supported) > 0 {
		res := r.db.Where("provider_id = ? AND model_id NOT IN ?", providerID, supported).Delete(&Resource{})
		if res.Error != nil {
			return affected, res.Error
		}
		affected += res.RowsAffected
	}
	for _, kw := range keywords {
		kw = strings.TrimSpace(kw)
		if kw == "" {
			continue
		}
		// 转义 LIKE 通配符,避免关键词里的 %/_ 被当作通配导致误删。
		esc := strings.NewReplacer("\\", "\\\\", "%", "\\%", "_", "\\_").Replace(kw)
		res := r.db.Where("provider_id = ? AND name LIKE ?", providerID, "%"+esc+"%").Delete(&Resource{})
		if res.Error != nil {
			return affected, res.Error
		}
		affected += res.RowsAffected
	}
	return affected, nil
}

// PurgeStale 删除某类型下"本轮全量同步未出现"的存量资源(上游已下架的媒体):
// 每条资源被 upsert 时都会刷新 fetched_at,故 fetched_at 早于 cutoff(或为 NULL)的行
// 就是本轮上游列表里已不存在的资源。删除的是纯缓存且历史订单已在 extra 快照资源名/价,
// 与 PurgeUnsupportedAndExcluded 同理,物理删除安全。
//
// 调用方必须保证该类型本轮"全部页拉取+入库成功"后才调用——失败页里的资源本轮
// 没刷 fetched_at,此时清理会把在售资源误删(护栏在 sync.go syncModel)。
func (r *ResourceRepository) PurgeStale(providerID int64, modelID int, cutoff time.Time) (int64, error) {
	res := r.db.Where("provider_id = ? AND model_id = ? AND (fetched_at IS NULL OR fetched_at < ?)", providerID, modelID, cutoff).
		Delete(&Resource{})
	return res.RowsAffected, res.Error
}

// upsert 按 (provider_id, model_id, resource_id) 唯一键 upsert。仅 sync.go 内部调用。
func (r *ResourceRepository) upsert(items []Resource) (int, error) {
	if len(items) == 0 {
		return 0, nil
	}
	count := 0
	now := time.Now()
	for i := range items {
		items[i].UpdatedAt = now
		var existing Resource
		err := r.db.Where("provider_id = ? AND model_id = ? AND resource_id = ?", items[i].ProviderID, items[i].ModelID, items[i].ResourceID).
			Select("id").First(&existing).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			items[i].CreatedAt = now
			if err := r.db.Create(&items[i]).Error; err != nil {
				return count, err
			}
			count++
			continue
		}
		if err != nil {
			return count, err
		}
		items[i].ID = existing.ID
		// 用 Select("*") 强制全列更新:上游把价格降为 0、清空 ai_include/area 等"零值/空串"
		// 也要覆盖落库,否则结构体 Updates 会跳过零值字段导致缓存与上游长期不一致(价格失真→错误锁价扣费)。
		if err := r.db.Model(&Resource{}).Where("id = ?", existing.ID).
			Select("*").Omit("id", "created_at").Updates(items[i]).Error; err != nil {
			return count, err
		}
		count++
	}
	return count, nil
}
