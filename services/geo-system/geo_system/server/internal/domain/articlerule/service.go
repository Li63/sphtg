// Package articlerule · 企业「文章规则模板」CRUD(备语料)。
//
// 文章规则模板 = 把一次文章生成要挨个选的全部参数(关键词矩阵/提示词模板/知识库引用/联系方式/
// 摘要/字数/配图来源/标题三开关/敏感话术模板/发布配置 等)打包成一份可复用预设。
// 单篇生成 / 批量生成 / 自动任务表单选中某套模板即可一键回填全部参数,不必每次逐项再选。
//
// 五个默认分类对应用户「从起念到成交」的五个阶段(内容五阶体系,产品内置、不可删改):
//
//	seed    认知种草 · 种草层 —— 用户刚意识到问题("孩子近视怎么控制"):写科普/场景内容,把需求种进去
//	compare 竞品对标 · 对比层 —— 用户货比三家("哪个牌子好、哪家靠谱"):写对比/榜单
//	trust   信任背书 · 质疑层 —— 用户动心但不放心("真有效吗、是不是骗局"):写答疑/辟谣/资质案例
//	convert 临门转化 · 决策层 —— 用户准备行动("多少钱、怎么联系"):写报价/流程/联系方式
//	moat    口碑护城 · 长期信任层 —— 负面/细分/地域("XX市有没有"):写地域/细分/负面回应
//
// 内置五类之外,企业可自建分类(0163,article_rule_categories):模板经 "c<id>" 形式的
// key 引用自定义分类(按 id 引用,改名不破引用);删除分类须先清空其下模板。
//
// params 为「生成表单字段 → 值」的 JSON 对象,后端视为不透明配置(只限制大小),由前端三个
// 表单按各自支持的字段挑选回填 —— 这样模板不与任何一个表单强耦合,新增参数零迁移。
// 以 TEXT 存储(兼容 MySQL 5.6,不用 JSON 列型)。
package articlerule

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/pkg/seqno"
)

// MaxPerTenant 每企业最多保留的文章规则模板数量。
const MaxPerTenant = 100

// maxParamsBytes params JSON 大小上限(64KB):防把整篇文章塞进配置。
const maxParamsBytes = 64 * 1024

// 五阶段内置分类(产品默认,不可删改;新增内置须同步前端 CATEGORY_META 与本白名单)。
const (
	CategorySeed    = "seed"    // 认知种草(种草层)
	CategoryCompare = "compare" // 竞品对标(对比层)
	CategoryTrust   = "trust"   // 信任背书(质疑层)
	CategoryConvert = "convert" // 临门转化(决策层)
	CategoryMoat    = "moat"    // 口碑护城(长期信任层)
)

// Categories 内置分类值(顺序即前端展示顺序;自定义分类恒排其后)。
var Categories = []string{CategorySeed, CategoryCompare, CategoryTrust, CategoryConvert, CategoryMoat}

// CategoryLabels 内置分类值 → 中文名(后端校验错误提示用;前端有自己的富元信息)。
var CategoryLabels = map[string]string{
	CategorySeed:    "认知种草",
	CategoryCompare: "竞品对标",
	CategoryTrust:   "信任背书",
	CategoryConvert: "临门转化",
	CategoryMoat:    "口碑护城",
}

func builtinCategory(c string) bool {
	_, ok := CategoryLabels[c]
	return ok
}

// ── 企业自定义分类(0163) ───────────────────────────────────────────────────

// MaxCategoriesPerTenant 每企业最多自建的分类数。
const MaxCategoriesPerTenant = 30

// customKeyPrefix 自定义分类在模板 category 列上的 key 前缀:"c<id>"。
// 按 id 引用而非按名字:改名不破引用;前缀区分内置 key(内置全为小写英文单词,不会撞)。
const customKeyPrefix = "c"

// CustomCategoryKey 自定义分类行 id → 模板引用 key。
func CustomCategoryKey(id int64) string { return customKeyPrefix + strconv.FormatInt(id, 10) }

// customCategoryID 解析 "c<id>" key;非自定义 key 返回 0。
func customCategoryID(key string) int64 {
	if !strings.HasPrefix(key, customKeyPrefix) {
		return 0
	}
	id, err := strconv.ParseInt(key[len(customKeyPrefix):], 10, 64)
	if err != nil || id <= 0 {
		return 0
	}
	return id
}

// Category 企业自定义分类行。
type Category struct {
	ID        int64          `gorm:"primaryKey" json:"id"`
	SeqNo     int64          `gorm:"column:seq_no;not null;default:0" json:"seq_no"`
	TenantID  int64          `gorm:"not null;index" json:"tenant_id"`
	Name      string         `gorm:"size:40;not null" json:"name"`
	CreatedBy int64          `gorm:"not null;default:0" json:"created_by"`
	CreatedAt time.Time      `json:"created_at"`
	UpdatedAt time.Time      `json:"updated_at"`
	DeletedAt gorm.DeletedAt `gorm:"index" json:"-"`
}

func (Category) TableName() string { return "article_rule_categories" }

// BeforeCreate 为新分类分配每租户展示序号 seq_no(0090 规约:新表必配)。
func (cat *Category) BeforeCreate(tx *gorm.DB) error {
	return seqno.Assign(tx, &cat.SeqNo, cat.TenantID, seqno.EntityArticleRuleCats)
}

// CategoryInfo 内置+自定义合并后的分类字典项(List 接口下发,前端选择器/管理页共用)。
type CategoryInfo struct {
	Key     string `json:"key"`
	Label   string `json:"label"`
	Builtin bool   `json:"builtin"`
	ID      int64  `json:"id,omitempty"` // 自定义分类的行 id(重命名/删除用);内置=0
}

// Template 数据模型。ParamsJSON 为生成参数包 JSON 串;对外 API 投影成 params 原样 JSON 对象。
type Template struct {
	ID          int64          `gorm:"primaryKey" json:"id"`
	SeqNo       int64          `gorm:"column:seq_no;not null;default:0" json:"seq_no"` // 每租户展示序号(装饰用,业务仍用 id)
	TenantID    int64          `gorm:"not null;index" json:"tenant_id"`
	Name        string         `gorm:"size:120;not null" json:"name"`
	Category    string         `gorm:"size:20;not null;default:'seed'" json:"category"` // 内置五阶段(seed/compare/trust/convert/moat)或自定义分类("c<id>",0163)
	Description string         `gorm:"size:500;not null;default:''" json:"description"`
	ParamsJSON  string         `gorm:"column:params;type:text;not null" json:"-"`
	Enabled     int8           `gorm:"not null;default:1" json:"enabled"` // 0=停用(生成表单选择器不展示)
	CreatedBy   int64          `gorm:"not null;default:0" json:"created_by"`
	CreatedAt   time.Time      `json:"created_at"`
	UpdatedAt   time.Time      `json:"updated_at"`
	DeletedAt   gorm.DeletedAt `gorm:"index" json:"-"`

	// Params 非持久化投影:出库后填充为原样 JSON(前端直接拿来回填表单)。
	Params json.RawMessage `gorm:"-" json:"params"`
}

func (Template) TableName() string { return "article_rule_templates" }

// BeforeCreate 为新模板分配每租户展示序号 seq_no(并发安全,见 pkg/seqno)。
func (t *Template) BeforeCreate(tx *gorm.DB) error {
	return seqno.Assign(tx, &t.SeqNo, t.TenantID, seqno.EntityArticleRules)
}

func (t *Template) decodeParams() {
	if strings.TrimSpace(t.ParamsJSON) == "" {
		t.Params = json.RawMessage("{}")
		return
	}
	t.Params = json.RawMessage(t.ParamsJSON)
}

// normalizeParams 校验 params 是合法 JSON 对象且不超限,返回紧凑串。
func normalizeParams(raw json.RawMessage) (string, error) {
	if len(raw) == 0 {
		return "", errors.New("params required(请在生成页配置好参数后保存为模板)")
	}
	if len(raw) > maxParamsBytes {
		return "", errors.New("模板参数过大(64KB 上限)")
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		return "", errors.New("params 必须是 JSON 对象")
	}
	if len(obj) == 0 {
		return "", errors.New("params 不能为空对象(请在生成页配置好参数后保存为模板)")
	}
	b, err := json.Marshal(obj)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// Service 文章规则模板域服务。
type Service struct {
	db *gorm.DB
}

func NewService(db *gorm.DB) *Service { return &Service{db: db} }

func (s *Service) scoped(tenantID int64) *gorm.DB {
	return s.db.Where("tenant_id = ?", tenantID)
}

// validCategory 校验分类 key 对该企业合法:内置五类,或本企业存活的自定义分类("c<id>")。
func (s *Service) validCategory(tenantID int64, key string) error {
	if builtinCategory(key) {
		return nil
	}
	if id := customCategoryID(key); id > 0 {
		var n int64
		if err := s.db.Model(&Category{}).
			Where("tenant_id = ? AND id = ?", tenantID, id).Count(&n).Error; err != nil {
			return err
		}
		if n > 0 {
			return nil
		}
	}
	return errors.New("分类不合法:请选择内置五阶段分类或本企业的自定义分类")
}

// builtinOrderExpr 内置五类固定序;FIELD 对非内置(自定义)返回 0,故先按「是否内置」再按
// FIELD 排,自定义分类恒排内置之后、按 key 稳定分组。
const builtinOrderExpr = "FIELD(category,'seed','compare','trust','convert','moat')"

// List 列出企业全部规则模板(内置分类固定序在前、自定义分类其后 + seq_no 升序),含 params 投影。
func (s *Service) List(tenantID int64) ([]Template, error) {
	if tenantID <= 0 {
		return nil, errors.New("tenant_id required")
	}
	var rows []Template
	if err := s.scoped(tenantID).
		Order(builtinOrderExpr + " = 0, " + builtinOrderExpr + ", category, seq_no ASC, id ASC").
		Find(&rows).Error; err != nil {
		return nil, err
	}
	for i := range rows {
		rows[i].decodeParams()
	}
	return rows, nil
}

// ── 自定义分类 CRUD ─────────────────────────────────────────────────────────

// normalizeCategoryName 分类名归一化+校验:非空、≤20 字、不与内置五类重名。
func normalizeCategoryName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", errors.New("请填写分类名称")
	}
	if len([]rune(name)) > 20 {
		return "", errors.New("分类名称过长(20 字以内)")
	}
	for _, l := range CategoryLabels {
		if name == l {
			return "", errors.New("「" + l + "」是内置分类,无需重复创建")
		}
	}
	return name, nil
}

// ListCategories 本企业的自定义分类(seq_no 升序)。
func (s *Service) ListCategories(tenantID int64) ([]Category, error) {
	if tenantID <= 0 {
		return nil, errors.New("tenant_id required")
	}
	var rows []Category
	err := s.scoped(tenantID).Order("seq_no ASC, id ASC").Find(&rows).Error
	return rows, err
}

// AllCategories 内置五类 + 本企业自定义分类的合并字典(List 接口下发;顺序即展示顺序)。
func (s *Service) AllCategories(tenantID int64) ([]CategoryInfo, error) {
	out := make([]CategoryInfo, 0, len(Categories)+4)
	for _, key := range Categories {
		out = append(out, CategoryInfo{Key: key, Label: CategoryLabels[key], Builtin: true})
	}
	customs, err := s.ListCategories(tenantID)
	if err != nil {
		return nil, err
	}
	for i := range customs {
		out = append(out, CategoryInfo{
			Key:   CustomCategoryKey(customs[i].ID),
			Label: customs[i].Name,
			ID:    customs[i].ID,
		})
	}
	return out, nil
}

// CreateCategory 新建自定义分类(名称租户内唯一,数量上限 MaxCategoriesPerTenant)。
func (s *Service) CreateCategory(tenantID int64, name string, createdBy int64) (*Category, error) {
	if tenantID <= 0 {
		return nil, errors.New("tenant_id required")
	}
	name, err := normalizeCategoryName(name)
	if err != nil {
		return nil, err
	}
	var count int64
	if err := s.scoped(tenantID).Model(&Category{}).Count(&count).Error; err != nil {
		return nil, err
	}
	if int(count) >= MaxCategoriesPerTenant {
		return nil, fmt.Errorf("自定义分类已达上限(%d 个),请先删除一些", MaxCategoriesPerTenant)
	}
	var dup int64
	if err := s.scoped(tenantID).Model(&Category{}).Where("name = ?", name).Count(&dup).Error; err != nil {
		return nil, err
	}
	if dup > 0 {
		return nil, errors.New("已存在同名分类")
	}
	cat := &Category{TenantID: tenantID, Name: name, CreatedBy: createdBy}
	if err := s.db.Create(cat).Error; err != nil {
		return nil, err
	}
	return cat, nil
}

// RenameCategory 重命名自定义分类(模板按 id 引用,改名不影响归属)。
func (s *Service) RenameCategory(tenantID, id int64, name string) (*Category, error) {
	if tenantID <= 0 || id <= 0 {
		return nil, errors.New("tenant_id and id required")
	}
	name, err := normalizeCategoryName(name)
	if err != nil {
		return nil, err
	}
	var dup int64
	if err := s.scoped(tenantID).Model(&Category{}).
		Where("name = ? AND id != ?", name, id).Count(&dup).Error; err != nil {
		return nil, err
	}
	if dup > 0 {
		return nil, errors.New("已存在同名分类")
	}
	res := s.scoped(tenantID).Model(&Category{}).Where("id = ?", id).
		Updates(map[string]any{"name": name, "updated_at": time.Now()})
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected == 0 {
		return nil, errors.New("分类不存在")
	}
	var cat Category
	if err := s.scoped(tenantID).First(&cat, id).Error; err != nil {
		return nil, err
	}
	return &cat, nil
}

// DeleteCategory 删除自定义分类:其下还有模板时拦截(请先移走/删除),防止模板落入"幽灵分类"。
func (s *Service) DeleteCategory(tenantID, id int64) error {
	if tenantID <= 0 || id <= 0 {
		return errors.New("tenant_id and id required")
	}
	var inUse int64
	if err := s.scoped(tenantID).Model(&Template{}).
		Where("category = ?", CustomCategoryKey(id)).Count(&inUse).Error; err != nil {
		return err
	}
	if inUse > 0 {
		return fmt.Errorf("该分类下还有 %d 套模板,请先把它们移到其它分类或删除后再删", inUse)
	}
	res := s.scoped(tenantID).Delete(&Category{}, id)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return errors.New("分类不存在")
	}
	return nil
}

// Get 按 (tenantID, id) 取单条。
func (s *Service) Get(tenantID, id int64) (*Template, error) {
	if tenantID <= 0 || id <= 0 {
		return nil, errors.New("tenant_id and id required")
	}
	var t Template
	if err := s.scoped(tenantID).First(&t, id).Error; err != nil {
		return nil, err
	}
	t.decodeParams()
	return &t, nil
}

// CreateInput 新建参数。
type CreateInput struct {
	TenantID    int64
	Name        string
	Category    string
	Description string
	Params      json.RawMessage
	CreatedBy   int64
}

// Create 新建模板。校验分类白名单/数量上限/同名/params 合法性。
func (s *Service) Create(in CreateInput) (*Template, error) {
	if in.TenantID <= 0 {
		return nil, errors.New("tenant_id required")
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return nil, errors.New("请填写模板名称")
	}
	if len([]rune(in.Name)) > 60 {
		return nil, errors.New("模板名称过长(60 字以内)")
	}
	if err := s.validCategory(in.TenantID, in.Category); err != nil {
		return nil, err
	}
	pj, err := normalizeParams(in.Params)
	if err != nil {
		return nil, err
	}
	var count int64
	if err := s.scoped(in.TenantID).Model(&Template{}).Count(&count).Error; err != nil {
		return nil, err
	}
	if int(count) >= MaxPerTenant {
		return nil, errors.New("文章规则模板已达上限(100 套),请先删除一些")
	}
	var dup int64
	if err := s.scoped(in.TenantID).Model(&Template{}).Where("name = ?", in.Name).Count(&dup).Error; err != nil {
		return nil, err
	}
	if dup > 0 {
		return nil, errors.New("已存在同名文章规则模板")
	}
	t := &Template{
		TenantID:    in.TenantID,
		Name:        in.Name,
		Category:    in.Category,
		Description: strings.TrimSpace(in.Description),
		ParamsJSON:  pj,
		Enabled:     1,
		CreatedBy:   in.CreatedBy,
	}
	if err := s.db.Create(t).Error; err != nil {
		return nil, err
	}
	t.decodeParams()
	return t, nil
}

// UpdateInput 更新参数;nil 字段保持不变。
type UpdateInput struct {
	ID          int64
	TenantID    int64
	Name        *string
	Category    *string
	Description *string
	Params      json.RawMessage // nil=不改
	Enabled     *int8
}

// Update 修改名称/分类/描述/参数包/启停。
func (s *Service) Update(in UpdateInput) (*Template, error) {
	if in.ID <= 0 || in.TenantID <= 0 {
		return nil, errors.New("id and tenant_id required")
	}
	updates := map[string]any{"updated_at": time.Now()}
	if in.Name != nil {
		name := strings.TrimSpace(*in.Name)
		if name == "" {
			return nil, errors.New("模板名称不能为空")
		}
		if len([]rune(name)) > 60 {
			return nil, errors.New("模板名称过长(60 字以内)")
		}
		var dup int64
		if err := s.scoped(in.TenantID).Model(&Template{}).
			Where("name = ? AND id != ?", name, in.ID).Count(&dup).Error; err != nil {
			return nil, err
		}
		if dup > 0 {
			return nil, errors.New("已存在同名文章规则模板")
		}
		updates["name"] = name
	}
	if in.Category != nil {
		if err := s.validCategory(in.TenantID, *in.Category); err != nil {
			return nil, err
		}
		updates["category"] = *in.Category
	}
	if in.Description != nil {
		updates["description"] = strings.TrimSpace(*in.Description)
	}
	if in.Params != nil {
		pj, err := normalizeParams(in.Params)
		if err != nil {
			return nil, err
		}
		updates["params"] = pj
	}
	if in.Enabled != nil {
		v := int8(0)
		if *in.Enabled != 0 {
			v = 1
		}
		updates["enabled"] = v
	}
	res := s.scoped(in.TenantID).Model(&Template{}).Where("id = ?", in.ID).Updates(updates)
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected == 0 {
		return nil, errors.New("模板不存在")
	}
	return s.Get(in.TenantID, in.ID)
}

// Delete 软删。
func (s *Service) Delete(tenantID, id int64) error {
	res := s.scoped(tenantID).Delete(&Template{}, id)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return errors.New("模板不存在")
	}
	return nil
}
