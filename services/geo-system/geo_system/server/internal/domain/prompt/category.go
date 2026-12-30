// category.go 提示词模板·分类字典(迁移 0170)。
//
// 与文章规则模板(0163)的 "c<id>" 引用式分类不同:提示词模板会【跨作用域搬运】——
// 联邦下发节点(Export/Import)、企业拉副本(CopyToTenant)、代理拉副本(CopyToAgent),
// id 引用在目标库的 id 空间里必然断裂。故模板 category 列直存分类【名称】明文:
// 名称随行携带,搬到哪都能正确分组;改名由 RenameCategory 在同作用域内级联 UPDATE 模板。
// 副本带进来的、不在本作用域字典里的分类名照常参与分组/筛选(CategoryInfo.ID=0),
// 想纳入管理就建一个同名分类即可。
//
// 作用域 = (tenant_id, owner_agent_id),对齐模板归属模型(见 service.go 包注释):
//
//	平台  (0, 0)  超管维护(独立节点上即节点代理本地库的平台作用域)
//	代理  (0, a)  中心代理自建(0160)
//	企业  (t, 0)  租户私有
package prompt

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/pkg/seqno"
)

// MaxCategoriesPerScope 每作用域最多自建的分类数。
const MaxCategoriesPerScope = 50

// UncategorizedKey 列表筛选"只看未分类"的哨兵值(List 翻译成空 category);
// 不是合法分类名,分类 CRUD 会拒绝。
const UncategorizedKey = "__none__"

// Category 分类字典行。
type Category struct {
	ID           int64          `gorm:"primaryKey" json:"id"`
	SeqNo        int64          `gorm:"column:seq_no;not null;default:0" json:"seq_no"`
	TenantID     int64          `gorm:"not null;default:0" json:"tenant_id"`
	OwnerAgentID int64          `gorm:"column:owner_agent_id;not null;default:0" json:"owner_agent_id"`
	Name         string         `gorm:"size:40;not null" json:"name"`
	CreatedBy    int64          `gorm:"not null;default:0" json:"created_by"`
	CreatedAt    time.Time      `json:"created_at"`
	UpdatedAt    time.Time      `json:"updated_at"`
	DeletedAt    gorm.DeletedAt `gorm:"index" json:"-"`
}

func (Category) TableName() string { return "prompt_template_categories" }

// BeforeCreate 分配每归属组织展示序号。代理与企业共用 orgs.id 空间,不会撞计数器;
// 平台作用域归属 0,seqno.Assign 静默跳过(排序回落到 id)。
func (cat *Category) BeforeCreate(tx *gorm.DB) error {
	owner := cat.TenantID
	if owner <= 0 {
		owner = cat.OwnerAgentID
	}
	return seqno.Assign(tx, &cat.SeqNo, owner, seqno.EntityPromptTplCats)
}

// CatScope 分类/模板的归属作用域。零值 = 平台作用域。
type CatScope struct {
	TenantID     int64
	OwnerAgentID int64
}

// PlatformCatScope 平台作用域(超管;节点上即节点代理本地库)。
func PlatformCatScope() CatScope { return CatScope{} }

// AgentCatScope 中心代理作用域。
func AgentCatScope(agentID int64) CatScope { return CatScope{OwnerAgentID: agentID} }

// TenantCatScope 企业作用域。
func TenantCatScope(tenantID int64) CatScope { return CatScope{TenantID: tenantID} }

func (sc CatScope) validate() error {
	if sc.TenantID < 0 || sc.OwnerAgentID < 0 {
		return errors.New("invalid scope")
	}
	if sc.TenantID > 0 && sc.OwnerAgentID > 0 {
		return errors.New("invalid scope: tenant and agent are mutually exclusive")
	}
	return nil
}

// scopedCats / scopedTemplates 同一作用域下的分类行 / 模板行。
// 模板表两列语义与作用域完全对齐(tenant>0 的企业副本 owner 恒 0),等值过滤即可。
func (s *Service) scopedCats(sc CatScope) *gorm.DB {
	return s.db.Model(&Category{}).
		Where("tenant_id = ? AND owner_agent_id = ?", sc.TenantID, sc.OwnerAgentID)
}

func scopedTemplates(db *gorm.DB, sc CatScope) *gorm.DB {
	return db.Model(&Template{}).
		Where("tenant_id = ? AND owner_agent_id = ?", sc.TenantID, sc.OwnerAgentID)
}

// CategoryInfo 分类字典 + 模板在用分类的合并视图(列表筛选/编辑选择器/管理页共用)。
type CategoryInfo struct {
	// ID >0 = 字典行(可改名/删除);0 = 仅存在于模板上的携带名(副本从别的作用域带进来的,
	// 建同名分类即可纳入管理)。
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Count int64  `json:"count"` // 本作用域下使用该分类的模板数
}

// normalizeCatName 分类名归一化+校验:非空、≤20 字、不得用筛选哨兵值。
func normalizeCatName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", errors.New("请填写分类名称")
	}
	if len([]rune(name)) > 20 {
		return "", errors.New("分类名称过长(20 字以内)")
	}
	if name == UncategorizedKey {
		return "", errors.New("分类名称不可用")
	}
	return name, nil
}

// ListCategories 作用域下的分类合并视图:字典行(seq_no 序)在前,模板携带的未入典名称
// (按名称序)在后;均带模板使用数。
func (s *Service) ListCategories(sc CatScope) ([]CategoryInfo, error) {
	if err := sc.validate(); err != nil {
		return nil, err
	}
	var cats []Category
	if err := s.scopedCats(sc).Order("seq_no ASC, id ASC").Find(&cats).Error; err != nil {
		return nil, err
	}
	// 在用统计:GROUP BY category(软删模板不计;gorm 自动追加 deleted_at IS NULL)。
	var used []struct {
		Category string
		N        int64
	}
	if err := scopedTemplates(s.db, sc).
		Select("category, COUNT(*) AS n").
		Where("category <> '' AND code NOT IN ? AND code NOT LIKE ?", InternalPromptCodes(), articleConversionPromptPrefix+articleConversionCustomKeyPrefix+"%").
		Group("category").
		Scan(&used).Error; err != nil {
		return nil, err
	}
	counts := make(map[string]int64, len(used))
	for _, u := range used {
		counts[u.Category] = u.N
	}
	out := make([]CategoryInfo, 0, len(cats)+len(used))
	seen := make(map[string]bool, len(cats))
	for i := range cats {
		out = append(out, CategoryInfo{ID: cats[i].ID, Name: cats[i].Name, Count: counts[cats[i].Name]})
		seen[cats[i].Name] = true
	}
	// 未入典但在用的名称,稳定排序后追加。
	var extras []string
	for name := range counts {
		if !seen[name] {
			extras = append(extras, name)
		}
	}
	sortStrings(extras)
	for _, name := range extras {
		out = append(out, CategoryInfo{ID: 0, Name: name, Count: counts[name]})
	}
	return out, nil
}

// sortStrings 就地升序(避免只为一个 sort 调用引入依赖噪音——插入排序,extras 量级极小)。
func sortStrings(a []string) {
	for i := 1; i < len(a); i++ {
		for j := i; j > 0 && a[j] < a[j-1]; j-- {
			a[j], a[j-1] = a[j-1], a[j]
		}
	}
}

// CreateCategory 新建分类(作用域内名称唯一,上限 MaxCategoriesPerScope)。
func (s *Service) CreateCategory(sc CatScope, name string, createdBy int64) (*Category, error) {
	if err := sc.validate(); err != nil {
		return nil, err
	}
	name, err := normalizeCatName(name)
	if err != nil {
		return nil, err
	}
	var count int64
	if err := s.scopedCats(sc).Count(&count).Error; err != nil {
		return nil, err
	}
	if int(count) >= MaxCategoriesPerScope {
		return nil, fmt.Errorf("分类已达上限(%d 个),请先删除一些", MaxCategoriesPerScope)
	}
	var dup int64
	if err := s.scopedCats(sc).Where("name = ?", name).Count(&dup).Error; err != nil {
		return nil, err
	}
	if dup > 0 {
		return nil, errors.New("已存在同名分类")
	}
	cat := &Category{TenantID: sc.TenantID, OwnerAgentID: sc.OwnerAgentID, Name: name, CreatedBy: createdBy}
	if err := s.db.Create(cat).Error; err != nil {
		return nil, err
	}
	return cat, nil
}

// RenameCategory 重命名分类,并把本作用域下模板的 category 名称级联刷新
// (模板存名称明文,改名必须级联;跨作用域的副本不受影响,这是名称直存方案的既定语义)。
func (s *Service) RenameCategory(sc CatScope, id int64, name string) (*Category, error) {
	if err := sc.validate(); err != nil {
		return nil, err
	}
	if id <= 0 {
		return nil, errors.New("id required")
	}
	name, err := normalizeCatName(name)
	if err != nil {
		return nil, err
	}
	var cat Category
	if err := s.scopedCats(sc).Where("id = ?", id).First(&cat).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errors.New("分类不存在")
		}
		return nil, err
	}
	if cat.Name == name {
		return &cat, nil
	}
	var dup int64
	if err := s.scopedCats(sc).Where("name = ? AND id != ?", name, id).Count(&dup).Error; err != nil {
		return nil, err
	}
	if dup > 0 {
		return nil, errors.New("已存在同名分类")
	}
	old := cat.Name
	err = s.db.Transaction(func(tx *gorm.DB) error {
		if e := tx.Model(&Category{}).Where("id = ?", cat.ID).
			Updates(map[string]any{"name": name, "updated_at": time.Now()}).Error; e != nil {
			return e
		}
		// 级联仅改 category 列:不 bump version(非内容编辑)、不碰 content/locked 等敏感列。
		return scopedTemplates(tx, sc).Where("category = ? AND code NOT IN ? AND code NOT LIKE ?", old, InternalPromptCodes(), articleConversionPromptPrefix+articleConversionCustomKeyPrefix+"%").
			Updates(map[string]any{"category": name, "updated_at": time.Now()}).Error
	})
	if err != nil {
		return nil, err
	}
	cat.Name = name
	return &cat, nil
}

// DeleteCategory 删除分类:其下还有模板时拦截(与文章规则分类同口径,防模板落入"幽灵分类")。
func (s *Service) DeleteCategory(sc CatScope, id int64) error {
	if err := sc.validate(); err != nil {
		return err
	}
	if id <= 0 {
		return errors.New("id required")
	}
	var cat Category
	if err := s.scopedCats(sc).Where("id = ?", id).First(&cat).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return errors.New("分类不存在")
		}
		return err
	}
	var inUse int64
	if err := scopedTemplates(s.db, sc).
		Where("category = ? AND code NOT IN ? AND code NOT LIKE ?", cat.Name, InternalPromptCodes(), articleConversionPromptPrefix+articleConversionCustomKeyPrefix+"%").
		Count(&inUse).Error; err != nil {
		return err
	}
	if inUse > 0 {
		return fmt.Errorf("该分类下还有 %d 个模板,请先把它们移到其它分类或删除后再删", inUse)
	}
	res := s.db.Where("tenant_id = ? AND owner_agent_id = ?", sc.TenantID, sc.OwnerAgentID).
		Delete(&Category{}, id)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return errors.New("分类不存在")
	}
	return nil
}

// MarketplaceCategoryNames 模板中心浏览页的分类筛选项:归属范围内上架模板的在用分类名
// (模板中心跨作用域展示,故只按"名称在用"给筛选项,不看任何一方的字典)。
func (s *Service) MarketplaceCategoryNames(ownerIn []int64) ([]string, error) {
	if len(ownerIn) == 0 {
		ownerIn = []int64{0}
	}
	var names []string
	err := s.db.Model(&Template{}).
		Where("tenant_id = 0 AND owner_agent_id IN ? AND enabled = 1 AND category <> '' AND code NOT IN ? AND code NOT LIKE ?", ownerIn, InternalPromptCodes(), articleConversionPromptPrefix+articleConversionCustomKeyPrefix+"%").
		Distinct().Order("category ASC").Pluck("category", &names).Error
	return names, err
}
