// Package keywordgroup · 关键词矩阵(5 维)。
//
// 5 维设计(参考旧版 yuanxujie-geo 与运营需求):
//
//	core      产品/服务词,必填,定位客户会直接搜索的主营产品 / 服务
//	industry  商家类型词,必填,定位品牌 / 厂家 / 供应商等经营主体(沿用旧 key 兼容存量数据)
//	region    地区词,可空
//	prefix    前缀词,可空
//	suffix    后缀词,可空
//
// 笛卡尔展开:
//
//	每个 region(可选) × 每个 prefix(可选) × 每个 core × 每个 industry × 每个 suffix(可选)
//	未填的维度不参与组合,例如只填了 core+industry → 直接是 core × industry。
//
// 旧字段兼容:
//
//	primary_keywords + sub_keywords 仍保留,展开时:
//	  - 优先看 dimensions(新);若 5 维都空,回退到 primary × sub。
package keywordgroup

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"go.uber.org/zap"
	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/pkg/seqno"
)

const (
	CombineCartesian = "cartesian"
	CombinePaired    = "paired"
	CombineRandom    = "random"

	MaxExpandLimit    = 5000 // 单次展开请求上限;机械结果最多 5000 条
	MaxManualKeywords = 1000 // 手动清单独立上限,避免随机械展开扩大

	// ExpandMode 拓词模式(列 expand_mode,迁移 0096;manual 见迁移 0105)。
	//   ai:         默认。建矩阵/刷新时调 LLM 生成自然长尾词,缓存进 ai_keywords;Expand 读缓存,空则临时回落机械。
	//   mechanical: 复刻旧项目的确定性组合:combine_modes 多组「选哪几维+顺序」,各组笛卡尔并集去重。
	//   manual:     运营完全手动掌控的长尾词清单(manual_keywords);Expand 直接返回,空则临时回落机械。
	ExpandModeAI         = "ai"
	ExpandModeMechanical = "mechanical"
	ExpandModeManual     = "manual"

	// AI 拓词目标条数:默认值 + 硬下/上限。实际值 = min(用户设定或默认, 矩阵自动上限)。
	aiKeywordDefault = 60  // ai_keyword_count=0 时用
	aiKeywordMin     = 20  // 自动上限的下限:再小的矩阵也允许生成这么多(AI 能就单一产品覆盖多种意图)
	aiKeywordHardMax = 500 // 单次生成硬顶(异步任务 + 大 MaxTokens 撑得住,给足)
)

// resolveAIKeywordCount 计算本次 AI 拓词实际目标条数:
//
//	want   = 用户在矩阵上设置的 ai_keyword_count(0=用默认 60),或调用方显式覆盖值。
//	autoCap= 矩阵词量自动上限 = 机械默认组合能产出的去重词数(矩阵越大可生成越多),夹在 [aiKeywordMin, aiKeywordHardMax]。
//
// 返回 min(want, autoCap):尊重用户显式设的数量(可小可大),只用矩阵自动上限封顶,最少 1 条。
func resolveAIKeywordCount(want int, dims Dimensions) int {
	if want <= 0 {
		want = aiKeywordDefault
	}
	if autoCap := AutoKeywordCap(dims); want > autoCap {
		want = autoCap
	}
	if want < 1 {
		want = 1
	}
	return want
}

// clampAICount 规整用户设定的目标条数:负数归 0(=用默认);超硬顶则截到硬顶(存库即体现上限)。
func clampAICount(n int) int {
	if n < 0 {
		return 0
	}
	if n > aiKeywordHardMax {
		return aiKeywordHardMax
	}
	return n
}

// AutoKeywordCap 按【各维度词数】算出该矩阵的 AI 拓词自动上限(非硬编码):
//
//	= 各非空维度词数相乘(核心×行业×地区×前缀×后缀,空维度按 ×1)= 矩阵能组合出的不同长尾话题数,
//	  夹到 [aiKeywordMin, aiKeywordHardMax]。词配得越多,上限越高;前端用同一算法实时展示。
//
// 与前端 computeAutoCap 保持一致(改这里务必同步改前端)。
func AutoKeywordCap(dims Dimensions) int {
	d := cleanDimensions(dims)
	if len(d.Core) == 0 && len(d.Industry) == 0 {
		return 0
	}
	combos := atLeastOne(len(d.Core)) * atLeastOne(len(d.Industry)) *
		atLeastOne(len(d.Region)) * atLeastOne(len(d.Prefix)) * atLeastOne(len(d.Suffix))
	if combos < aiKeywordMin {
		combos = aiKeywordMin
	}
	if combos > aiKeywordHardMax {
		combos = aiKeywordHardMax
	}
	return combos
}

func atLeastOne(n int) int {
	if n < 1 {
		return 1
	}
	return n
}

// dimKeyOrder 维度 key 的规范集合 + 默认拼接顺序(region→prefix→core→industry→suffix),
// 与 5 维矩阵语义一致;combine_modes 里只允许出现这些 key。
var dimKeyOrder = []string{"region", "prefix", "core", "industry", "suffix"}

func validDimKey(k string) bool {
	for _, v := range dimKeyOrder {
		if v == k {
			return true
		}
	}
	return false
}

// Dimensions 5 维关键词。
type Dimensions struct {
	Core     []string `json:"core"`
	Industry []string `json:"industry"`
	Region   []string `json:"region"`
	Prefix   []string `json:"prefix"`
	Suffix   []string `json:"suffix"`
}

// TargetCustomer 面向客户:大类(category)+ 细分行业列表(industries)。
// 领域完全由租户真实业务决定、不预设任何行业(制造/本地服务/教育/医疗/电商/专业服务/to-B 等皆可),
// 例如 category="制造企业"+industries=["玻璃钢格栅","注塑加工"],或 "本地商户"+["烤鱼店","宠物美容"],
// 或 "教育机构"+["考研数学辅导","少儿编程"]——仅举例示意,不是限定。
//
// 不参与笛卡尔展开(expandDimensions 不消费它),仅作文章生成 / 测评提问的人设语境:
// 让 AI 站在"我是做{该细分行业}的"这类具体细分行业客户视角发问/写作。
type TargetCustomer struct {
	Category   string   `json:"category"`
	Industries []string `json:"industries"`
}

// Group keyword_groups 表。
type Group struct {
	ID              int64           `gorm:"primaryKey" json:"id"`
	SeqNo           int64           `gorm:"column:seq_no;not null;default:0" json:"seq_no"` // 每租户展示序号(装饰用,业务仍用 id)
	TenantID        int64           `gorm:"not null" json:"tenant_id"`
	Name            string          `gorm:"size:120;not null" json:"name"`
	PrimaryKeywords json.RawMessage `gorm:"type:json" json:"primary_keywords,omitempty"`
	SubKeywords     json.RawMessage `gorm:"type:json" json:"sub_keywords,omitempty"`
	Dimensions      json.RawMessage `gorm:"type:json" json:"dimensions,omitempty"`
	// TargetCustomer 面向客户(大类+细分行业);GORM 默认列名即 target_customer,显式声明以防歧义。
	TargetCustomer json.RawMessage `gorm:"column:target_customer;type:json" json:"target_customer,omitempty"`
	// ExpandMode 拓词模式:ai(默认,读 AIKeywords 缓存)/mechanical(读 CombineModes 确定性组合)/manual(读 ManualKeywords 手动清单)。见迁移 0096、0105。
	ExpandMode string `gorm:"column:expand_mode;size:16;not null;default:'ai'" json:"expand_mode"`
	// CombineModes 机械模式的多组组合 [[维度key,...],...];为空回落「以产品/服务词为中心」的默认组合。
	CombineModes json.RawMessage `gorm:"column:combine_modes;type:json" json:"combine_modes,omitempty"`
	// AIKeywords AI 拓词缓存 [长尾词,...];建矩阵/刷新时落库,ai 模式 Expand 读它,空则临时回落机械。
	AIKeywords json.RawMessage `gorm:"column:ai_keywords;type:json" json:"ai_keywords,omitempty"`
	// AIKeywordCount AI 拓词目标条数(0=系统默认);实际生成再受矩阵词量自动上限约束。见迁移 0097。
	AIKeywordCount int `gorm:"column:ai_keyword_count;not null;default:0" json:"ai_keyword_count"`
	// ManualKeywords 手动拓词清单 [长尾词,...];manual 模式 Expand 直接读它,空则临时回落机械。见迁移 0105。
	ManualKeywords json.RawMessage `gorm:"column:manual_keywords;type:json" json:"manual_keywords,omitempty"`
	CombineMode    string          `gorm:"size:20;not null;default:'cartesian'" json:"combine_mode"`
	Description    string          `gorm:"type:text;not null" json:"description"` // 对内说明;放宽为 TEXT NOT NULL(原 VARCHAR(500) 易被业务线索撑爆,见迁移 0089)
	CreatedBy      int64           `gorm:"not null;default:0" json:"created_by"`
	CreatedAt      time.Time       `json:"created_at"`
	UpdatedAt      time.Time       `json:"updated_at"`
	DeletedAt      gorm.DeletedAt  `gorm:"index" json:"-"`
}

func (Group) TableName() string { return "keyword_groups" }

// BeforeCreate 为新矩阵分配每租户展示序号 seq_no(并发安全,见 pkg/seqno)。
func (g *Group) BeforeCreate(tx *gorm.DB) error {
	return seqno.Assign(tx, &g.SeqNo, g.TenantID, seqno.EntityKeywordGroups)
}

// CreateInput / UpdateInput 入参。
type CreateInput struct {
	TenantID    int64
	Name        string
	Description string
	Dimensions  *Dimensions // 5 维,推荐用法
	// 兼容入口:旧的 primary / sub(只在 Dimensions 为 nil 时生效)
	PrimaryKeywords []string
	SubKeywords     []string
	CombineMode     string
	TargetCustomer  *TargetCustomer // 面向客户(大类+细分行业),可空
	// ExpandMode 拓词模式(ai/mechanical/manual);空=ai。
	ExpandMode string
	// CombineModes 机械模式多组组合 [[维度key,...],...];可空(回落默认组合)。
	CombineModes [][]string
	// AIKeywordCount AI 拓词目标条数(0=默认)。
	AIKeywordCount int
	// ManualKeywords 手动拓词清单;可空(manual 模式空时临时回落机械)。
	ManualKeywords []string
	CreatedBy      int64
}

type UpdateInput struct {
	ID              int64
	TenantID        int64
	Name            *string
	Description     *string
	Dimensions      *Dimensions
	PrimaryKeywords *[]string
	SubKeywords     *[]string
	CombineMode     *string
	TargetCustomer  *TargetCustomer // 非 nil 即更新(空内容=清空)
	// ExpandMode 非 nil 即更新拓词模式。
	ExpandMode *string
	// CombineModes 非 nil 即更新机械组合(空切片=清空回落默认)。
	CombineModes *[][]string
	// AIKeywordCount 非 nil 即更新 AI 拓词目标条数(0=默认)。
	AIKeywordCount *int
	// ManualKeywords 非 nil 即更新手动拓词清单(空切片=清空,置 NULL)。
	ManualKeywords *[]string
}

// TextGenerator AI 拓词所需的最小 LLM 能力(由 domain/llm.Service 实现)。
// 注入式、可空:未注入时 ai 模式 Expand 自动回落机械组合,生成/测试不受影响。
// GenerateTextWith 可指定温度/MaxTokens —— 拓词用更高温度产更丰富不雷同的长尾词。
type TextGenerator interface {
	GenerateText(ctx context.Context, tenantID int64, prompt string) (string, error)
	GenerateTextWith(ctx context.Context, tenantID int64, prompt string, temperature float64, maxTokens int) (string, error)
}

// Service 关键词矩阵域服务。
type Service struct {
	db  *gorm.DB
	gen TextGenerator // AI 拓词用,可空
	log *zap.Logger
	// aiInflight 按矩阵 id 去重正在进行的后台 AI 拓词(=「生成中」标志),防快速连改并发覆盖 / 浪费 LLM 调用。
	aiInflight sync.Map // map[int64]struct{}
	// aiErr 记录某矩阵上次后台 AI 拓词的错误信息(供状态查询端点回前端提示);成功/新任务时清除。
	aiErr sync.Map // map[int64]string
}

func NewService(db *gorm.DB) *Service { return &Service{db: db, log: zap.NewNop()} }

// SetGenerator 注入 AI 拓词的 LLM 句柄 + 日志(app 装配时调用;gen 为 nil 等价于不启用 AI 拓词)。
func (s *Service) SetGenerator(gen TextGenerator, log *zap.Logger) {
	s.gen = gen
	if log != nil {
		s.log = log
	}
}

func (s *Service) scoped(tenantID int64) *gorm.DB {
	return s.db.Where("tenant_id = ?", tenantID)
}

// List 列出本企业全部矩阵。
func (s *Service) List(tenantID int64) ([]Group, error) {
	if tenantID <= 0 {
		return nil, errors.New("tenant_id required")
	}
	var rows []Group
	if err := s.scoped(tenantID).Order("id DESC").Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// Get 单查。
func (s *Service) Get(tenantID, id int64) (*Group, error) {
	var g Group
	if err := s.scoped(tenantID).First(&g, id).Error; err != nil {
		return nil, err
	}
	return &g, nil
}

// Create 新建。校验:产品/服务词 + 商家类型词必填(若用 Dimensions);否则要求 primary 至少 1 条。
func (s *Service) Create(_ context.Context, in CreateInput) (*Group, error) {
	if in.TenantID <= 0 {
		return nil, errors.New("tenant_id required")
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return nil, errors.New("name required")
	}

	dims, pri, sub := normalizeInput(in.Dimensions, in.PrimaryKeywords, in.SubKeywords)

	// 校验(与 Update 同口径,杜绝建出空矩阵 → 下游展开为 0 篇):
	// 用 Dimensions 时产品/服务词+商家类型词各至少 1 条;否则回退路径要求 primary 至少 1 条。
	if in.Dimensions != nil {
		if len(dims.Core) == 0 || len(dims.Industry) == 0 {
			return nil, errors.New("产品/服务词和商家类型词都必填且至少 1 条")
		}
	} else if len(pri) == 0 {
		return nil, errors.New("需要填写 dimensions(产品/服务词+商家类型词)或至少 1 个 primary_keywords")
	}

	if in.CombineMode == "" {
		in.CombineMode = CombineCartesian
	}
	if !validMode(in.CombineMode) {
		return nil, errors.New("组合模式仅支持 cartesian/paired/random")
	}

	g := &Group{
		TenantID:        in.TenantID,
		Name:            in.Name,
		Description:     strings.TrimSpace(in.Description),
		PrimaryKeywords: mustJSON(pri),
		SubKeywords:     mustJSON(sub),
		Dimensions:      mustJSON(dims),
		ExpandMode:      normalizeExpandMode(in.ExpandMode),
		AIKeywordCount:  clampAICount(in.AIKeywordCount),
		CombineMode:     in.CombineMode,
		CreatedBy:       in.CreatedBy,
	}
	if modes := cleanCombineModes(in.CombineModes); len(modes) > 0 {
		g.CombineModes = mustJSON(modes)
	}
	if mw := cleanManualKeywords(in.ManualKeywords); len(mw) > 0 {
		g.ManualKeywords = mustJSON(mw)
	}
	if tc := cleanTargetCustomer(in.TargetCustomer); tc != nil {
		g.TargetCustomer = mustJSON(tc)
	}
	if err := s.db.Create(g).Error; err != nil {
		return nil, err
	}
	// AI 模式:建矩阵后【后台 best-effort】生成自然长尾词落缓存,不阻塞创建响应。
	// 生成完成前 Expand 临时回落机械组合,保证拓词永不空;用户也可在编辑页手动「重新生成」。
	s.maybeKickAIExpand(g)
	return g, nil
}

// Update 更新。任何字段为 nil 即不动。
func (s *Service) Update(in UpdateInput) (*Group, error) {
	if in.ID <= 0 || in.TenantID <= 0 {
		return nil, errors.New("id and tenant_id required")
	}
	// 先取旧值:用于「拓词配置是否真变了」的比对(只有真变才重算 AI 缓存,避免改个名字也烧一次 LLM)。
	old, err := s.Get(in.TenantID, in.ID)
	if err != nil {
		return nil, err
	}

	updates := map[string]any{"updated_at": time.Now()}
	// expandConfigChanged 只在维度/面向客户/拓词模式/机械组合【实际发生变化】时为 true。
	expandConfigChanged := false
	if in.Name != nil {
		name := strings.TrimSpace(*in.Name)
		if name == "" {
			return nil, errors.New("name cannot be empty")
		}
		updates["name"] = name
	}
	if in.Description != nil {
		updates["description"] = strings.TrimSpace(*in.Description)
	}
	if in.Dimensions != nil {
		// 校验:产品/服务词(core)+商家类型词(industry)至少各 1 条。
		d := cleanDimensions(*in.Dimensions)
		if len(d.Core) == 0 || len(d.Industry) == 0 {
			return nil, errors.New("产品/服务词和商家类型词都必填且至少 1 条")
		}
		updates["dimensions"] = mustJSON(d)
		if string(mustJSON(d)) != string(mustJSON(cleanDimensionsRaw(old.Dimensions))) {
			expandConfigChanged = true
		}
	}
	if in.PrimaryKeywords != nil {
		words := cleanWords(*in.PrimaryKeywords)
		updates["primary_keywords"] = mustJSON(words)
	}
	if in.SubKeywords != nil {
		updates["sub_keywords"] = mustJSON(cleanWords(*in.SubKeywords))
	}
	if in.CombineMode != nil {
		if !validMode(*in.CombineMode) {
			return nil, errors.New("组合模式仅支持 cartesian/paired/random")
		}
		updates["combine_mode"] = *in.CombineMode
	}
	if in.TargetCustomer != nil {
		// 非 nil 即更新:有内容 → 写入;空内容(大类与细分行业都空)→ 置 NULL 清空。
		newTC := cleanTargetCustomer(in.TargetCustomer)
		if newTC != nil {
			updates["target_customer"] = mustJSON(newTC)
		} else {
			updates["target_customer"] = nil
		}
		if string(mustJSON(newTC)) != string(mustJSON(ParseTargetCustomer(old.TargetCustomer))) {
			expandConfigChanged = true
		}
	}
	if in.ExpandMode != nil {
		nm := normalizeExpandMode(*in.ExpandMode)
		updates["expand_mode"] = nm
		if nm != normalizeExpandMode(old.ExpandMode) {
			expandConfigChanged = true
		}
	}
	if in.CombineModes != nil {
		newModes := cleanCombineModes(*in.CombineModes)
		if len(newModes) > 0 {
			updates["combine_modes"] = mustJSON(newModes)
		} else {
			updates["combine_modes"] = nil
		}
		oldModes := parseCombineModes(old.CombineModes)
		if !(len(newModes) == 0 && len(oldModes) == 0) && string(mustJSON(newModes)) != string(mustJSON(oldModes)) {
			expandConfigChanged = true
		}
	}
	if in.AIKeywordCount != nil {
		nc := clampAICount(*in.AIKeywordCount)
		updates["ai_keyword_count"] = nc
		if nc != clampAICount(old.AIKeywordCount) { // 旧值也规整,避免存量脏值(>200)误判为「改过」触发空重算
			expandConfigChanged = true // 改了目标数量 → 按新数量重算
		}
	}
	if in.ManualKeywords != nil {
		// 手动拓词是用户直接掌控的清单,与 AI 无关:非 nil 即更新(空切片→置 NULL 清空),
		// 不触发 expandConfigChanged(不需要、也不应为此重算 AI 缓存)。
		if mw := cleanManualKeywords(*in.ManualKeywords); len(mw) > 0 {
			updates["manual_keywords"] = mustJSON(mw)
		} else {
			updates["manual_keywords"] = nil
		}
	}
	res := s.scoped(in.TenantID).Model(&Group{}).Where("id = ?", in.ID).Updates(updates)
	if res.Error != nil {
		return nil, res.Error
	}
	g, err := s.Get(in.TenantID, in.ID)
	if err != nil {
		return nil, err
	}
	// 拓词配置真变化且仍是 AI 模式 → 后台重算 AI 缓存,使下游(批量/自动/测评)读到与新维度一致的词。
	if expandConfigChanged {
		s.maybeKickAIExpand(g)
	}
	return g, nil
}

// cleanDimensionsRaw 把 raw dimensions JSON 解析+清洗为 Dimensions(空/非法返回零值),供「是否变化」比对。
func cleanDimensionsRaw(raw json.RawMessage) Dimensions {
	if d := parseDimensions(raw); d != nil {
		return *d
	}
	return Dimensions{}
}

// BulkDelete 批量软删,返回成功删除的条数。
func (s *Service) BulkDelete(tenantID int64, ids []int64) (int64, error) {
	if tenantID <= 0 {
		return 0, errors.New("tenant_id required")
	}
	if len(ids) == 0 {
		return 0, nil
	}
	res := s.scoped(tenantID).Where("id IN ?", ids).Delete(&Group{})
	return res.RowsAffected, res.Error
}

// Delete 软删。
func (s *Service) Delete(tenantID, id int64) error {
	res := s.scoped(tenantID).Delete(&Group{}, id)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return errors.New("not found")
	}
	return nil
}

// ExpandResult 拓词结果。
type ExpandResult struct {
	GroupID int64    `json:"group_id"`
	Mode    string   `json:"mode"`
	Total   int      `json:"total"`    // 真实笛卡尔积大小(去重前)
	Words   []string `json:"words"`    // 实际返回的去重列表(不超过 max)
	AutoCap int      `json:"auto_cap"` // AI 拓词自动上限(供前端「生成数量」提示),按矩阵词量推导
}

// Expand 展开词组。
//
// 优先按 5 维笛卡尔积;若 dimensions 为空,回退到旧的 primary × sub。
//
// 顺序:region × prefix × core × industry × suffix;空维度跳过。
func (s *Service) Expand(tenantID, id int64, max int) (*ExpandResult, error) {
	if max <= 0 || max > MaxExpandLimit {
		max = 300
	}
	g, err := s.Get(tenantID, id)
	if err != nil {
		return nil, err
	}

	// Mode 表示【拓词模式】(manual/ai/mechanical),由下方各分支按命中的路径显式赋值;
	// 不要用 g.CombineMode(笛卡尔/配对/随机)初始化,那是另一概念,会让 legacy 路径回错模式名。
	out := &ExpandResult{GroupID: id, Words: []string{}}
	if d := parseDimensions(g.Dimensions); d != nil {
		out.AutoCap = AutoKeywordCap(*d) // AI 拓词自动上限,随结果回带供前端展示
	}

	mode := normalizeExpandMode(g.ExpandMode)

	// 1) 手动模式且清单非空 → 直接返回用户手动维护的长尾词(零成本、完全可控)。
	if mode == ExpandModeManual {
		if mw := cleanManualKeywords(parseStringList(g.ManualKeywords)); len(mw) > 0 {
			out.Mode = "manual"
			out.Total = len(mw)
			out.Words = capList(mw, max)
			return out, nil
		}
		// 手动清单为空(尚未填写)→ 落到机械组合临时兜底,保证拓词永不空。
	}

	// 2) AI 模式且缓存非空 → 直接返回缓存的自然长尾词(零 LLM 成本、确定可缓存)。
	if mode == ExpandModeAI {
		if ai := cleanWords(parseStringList(g.AIKeywords)); len(ai) > 0 {
			out.Mode = "ai"
			out.Total = len(ai)
			out.Words = capList(ai, max)
			return out, nil
		}
		// AI 缓存为空(尚未生成/生成失败)→ 落到机械组合临时兜底,保证拓词永不空。
	}

	// 3) 机械组合(忠实复刻旧项目:多组「选哪几维+顺序」并集去重;空组配置回落以产品/服务词为中心的默认组合)。
	if dims := parseDimensions(g.Dimensions); dims != nil && (len(dims.Core) > 0 || len(dims.Industry) > 0) {
		out.Total, out.Words = mechanicalExpand(*dims, parseCombineModes(g.CombineModes), max)
		out.Mode = "mechanical"
		return out, nil
	}

	// 4) 回退到旧版 primary × sub(无 5 维时的兼容路径)。
	var primary, sub []string
	_ = json.Unmarshal(g.PrimaryKeywords, &primary)
	_ = json.Unmarshal(g.SubKeywords, &sub)
	primary = cleanWords(primary)
	sub = cleanWords(sub)

	out.Total, out.Words = legacyExpand(primary, sub, g.CombineMode, max)
	out.Mode = "mechanical" // 旧 primary×sub 兼容路径,语义上归为机械确定性组合
	return out, nil
}

// FlatKeywords 把展开结果拍平成关键词列表(供文章生成调用)。
func (s *Service) FlatKeywords(tenantID, id int64, max int) ([]string, error) {
	r, err := s.Expand(tenantID, id, max)
	if err != nil {
		return nil, err
	}
	return r.Words, nil
}

// ── 旧版兼容展开 ───────────────────────────────────────────────────────────

// legacyExpand 旧的 primary × sub(只用于回退兼容)。
func legacyExpand(primary, sub []string, mode string, max int) (int, []string) {
	out := make([]string, 0, max)
	seen := map[string]bool{}
	add := func(w string) bool {
		if w == "" || seen[w] {
			return false
		}
		seen[w] = true
		out = append(out, w)
		return len(out) >= max
	}
	switch mode {
	case CombinePaired:
		n := len(primary)
		if len(sub) < n {
			n = len(sub)
		}
		for i := 0; i < n; i++ {
			if add(primary[i] + sub[i]) {
				return n, out
			}
		}
		return n, out
	default:
		if len(sub) == 0 {
			for _, p := range primary {
				if add(p) {
					return len(primary), out
				}
			}
			return len(primary), out
		}
		total := len(primary) * len(sub)
		for _, p := range primary {
			for _, sw := range sub {
				if add(p + sw) {
					return total, out
				}
			}
		}
		return total, out
	}
}

// ── 机械组合(忠实复刻旧项目 yuanxujie-geo 的 combine_modes 多组并集)──────────────
//
// 每个 mode 是一串维度 key(如 ["region","core","industry"]),决定【参与哪几维 + 拼接顺序】;
// 一个矩阵可配多组 mode,展开 = 各组各自笛卡尔积的并集(去重)。旧项目用数字编码(1地区2前缀3核心4行业5后缀),
// 这里改用可读的维度 key(前端芯片构建器直接产出),语义等价、更易维护。
//
// 与旧「全维 expandDimensions」的本质区别:不再强行把 5 维全拼成一串(那会产出"上海…上海B2B制造业哪家好"
// 这类地区重复、生硬的长串),而是按运营选定的若干组自然组合分别展开。

// mechanicalExpand 按 modes 多组笛卡尔并集去重展开;modes 为空时回落「以产品/服务词为中心」的默认组合。
// 返回 (各组组合数之和, 去重后截 max 的词表)。
//
// 鲁棒性:若调用方配置的 modes 全引用了空维度(产出 0 词),自动回落默认组合,保证有 core/industry
// 的矩阵拓词永不为空(否则下游批量/自动会报「展开为空」)。
func mechanicalExpand(d Dimensions, modes [][]string, max int) (int, []string) {
	d = cleanDimensions(d)
	if len(d.Core) == 0 && len(d.Industry) == 0 {
		return 0, nil
	}
	usedDefault := len(modes) == 0
	if usedDefault {
		modes = defaultCombineModes(d)
	}
	total, out := runCombineModes(d, modes, max)
	if len(out) == 0 && !usedDefault {
		// 用户配置的组合全引用了空维度 → 回落默认组合,保证拓词不空。
		total, out = runCombineModes(d, defaultCombineModes(d), max)
	}
	return total, out
}

// runCombineModes 跑一批组合:各组笛卡尔积并集去重,截 max。
func runCombineModes(d Dimensions, modes [][]string, max int) (int, []string) {
	out := make([]string, 0, max)
	seen := map[string]bool{}
	total := 0
	for _, mode := range modes {
		slices := dimSlicesByKeys(d, mode)
		if len(slices) == 0 {
			continue // 该组引用的维度全空 → 跳过(不产生空串/不让整体为 0)
		}
		cnt := 1
		for _, sl := range slices {
			cnt *= len(sl)
		}
		total += cnt
		idx := make([]int, len(slices))
		for {
			var sb strings.Builder
			for i := range slices {
				sb.WriteString(slices[i][idx[i]])
			}
			w := sb.String()
			if w != "" && !seen[w] {
				seen[w] = true
				out = append(out, w)
				if len(out) >= max {
					return total, out
				}
			}
			c := len(slices) - 1
			for c >= 0 {
				idx[c]++
				if idx[c] < len(slices[c]) {
					break
				}
				idx[c] = 0
				c--
			}
			if c < 0 {
				break
			}
		}
	}
	return total, out
}

// dimByKey 取某维度的词表(已清洗)。
func dimByKey(d Dimensions, key string) []string {
	switch key {
	case "region":
		return d.Region
	case "prefix":
		return d.Prefix
	case "core":
		return d.Core
	case "industry":
		return d.Industry
	case "suffix":
		return d.Suffix
	}
	return nil
}

// dimSlicesByKeys 把一组维度 key 映射成词表切片;任一维度为空则返回 nil(该组作废)。
func dimSlicesByKeys(d Dimensions, mode []string) [][]string {
	if len(mode) == 0 {
		return nil
	}
	out := make([][]string, 0, len(mode))
	for _, k := range mode {
		ws := dimByKey(d, k)
		if len(ws) == 0 {
			return nil
		}
		out = append(out, ws)
	}
	return out
}

// defaultCombineModes 以产品/服务词为中心的默认组合(复刻旧项目 ExpandMatrix 的「主词 + 主词×单/双维」思路):
// 只产出维度非空的组合,保证 core-only / core+industry 这类最小矩阵也能展开出自然词。
func defaultCombineModes(d Dimensions) [][]string {
	var modes [][]string
	add := func(keys ...string) {
		for _, k := range keys {
			if len(dimByKey(d, k)) == 0 {
				return
			}
		}
		modes = append(modes, keys)
	}
	add("core")
	add("core", "industry")
	add("region", "core")
	add("prefix", "core")
	add("core", "suffix")
	add("region", "core", "industry")
	add("prefix", "core", "industry")
	add("core", "industry", "suffix")
	add("region", "core", "industry", "suffix")
	if len(modes) == 0 {
		// 极端:core 空但 industry 非空 → 至少给 industry 自身。
		add("industry")
	}
	return modes
}

// normalizeExpandMode 规整拓词模式;非法/空一律按 ai(默认)。
func normalizeExpandMode(m string) string {
	switch strings.TrimSpace(m) {
	case ExpandModeMechanical:
		return ExpandModeMechanical
	case ExpandModeManual:
		return ExpandModeManual
	default:
		return ExpandModeAI
	}
}

// cleanManualKeywords 规整手动拓词清单:trim + 去重(复用 cleanWords),并截到 MaxManualKeywords
// 防止存进超大 JSON;Expand 时再按调用方 max 二次截断。
func cleanManualKeywords(in []string) []string {
	return capList(cleanWords(in), MaxManualKeywords)
}

// cleanCombineModes 清洗多组组合:去非法维度 key、去空组、去重组、跳过重复维度。
func cleanCombineModes(modes [][]string) [][]string {
	out := make([][]string, 0, len(modes))
	seenMode := map[string]bool{}
	for _, mode := range modes {
		cur := make([]string, 0, len(mode))
		seenKey := map[string]bool{}
		for _, k := range mode {
			k = strings.TrimSpace(k)
			if !validDimKey(k) || seenKey[k] {
				continue
			}
			seenKey[k] = true
			cur = append(cur, k)
		}
		if len(cur) == 0 {
			continue
		}
		sig := strings.Join(cur, ">")
		if seenMode[sig] {
			continue
		}
		seenMode[sig] = true
		out = append(out, cur)
	}
	return out
}

// parseCombineModes 解析 combine_modes JSON;清洗后返回(空=用默认组合)。
func parseCombineModes(raw json.RawMessage) [][]string {
	if len(raw) == 0 {
		return nil
	}
	var modes [][]string
	if err := json.Unmarshal(raw, &modes); err != nil {
		return nil
	}
	return cleanCombineModes(modes)
}

// parseStringList 解析一个 JSON 字符串数组(AI 拓词缓存);失败返回 nil。
func parseStringList(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	var list []string
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil
	}
	return list
}

// capList 截到 max 条(max<=0 视为不截)。
func capList(in []string, max int) []string {
	if max > 0 && len(in) > max {
		return in[:max]
	}
	return in
}

// ── 工具 ─────────────────────────────────────────────────────────────────

func normalizeInput(d *Dimensions, primary, sub []string) (Dimensions, []string, []string) {
	if d != nil {
		clean := cleanDimensions(*d)
		// 5 维模式下,把 core 当 primary、其它合并当 sub,这样旧 Expand 调用方仍可拿到内容
		legacyPrimary := append([]string{}, clean.Core...)
		legacySub := []string{}
		legacySub = append(legacySub, clean.Industry...)
		legacySub = append(legacySub, clean.Region...)
		legacySub = append(legacySub, clean.Prefix...)
		legacySub = append(legacySub, clean.Suffix...)
		return clean, legacyPrimary, legacySub
	}
	return Dimensions{}, cleanWords(primary), cleanWords(sub)
}

func cleanDimensions(d Dimensions) Dimensions {
	return Dimensions{
		Core:     cleanWords(d.Core),
		Industry: cleanWords(d.Industry),
		Region:   cleanWords(d.Region),
		Prefix:   cleanWords(d.Prefix),
		Suffix:   cleanWords(d.Suffix),
	}
}

func parseDimensions(raw json.RawMessage) *Dimensions {
	if len(raw) == 0 {
		return nil
	}
	var d Dimensions
	if err := json.Unmarshal(raw, &d); err != nil {
		return nil
	}
	c := cleanDimensions(d)
	if len(c.Core) == 0 && len(c.Industry) == 0 && len(c.Region) == 0 && len(c.Prefix) == 0 && len(c.Suffix) == 0 {
		return nil
	}
	return &c
}

// cleanTargetCustomer 规整面向客户:trim 大类 + 去重清洗细分行业;全空返回 nil。
func cleanTargetCustomer(tc *TargetCustomer) *TargetCustomer {
	if tc == nil {
		return nil
	}
	cat := strings.TrimSpace(tc.Category)
	inds := cleanWords(tc.Industries)
	if cat == "" && len(inds) == 0 {
		return nil
	}
	return &TargetCustomer{Category: cat, Industries: inds}
}

// ParseDimensions 解析 dimensions JSON(导出版,供其它域只读消费,如 metric 提问生成)。
func ParseDimensions(raw json.RawMessage) *Dimensions { return parseDimensions(raw) }

// ParseTargetCustomer 解析 target_customer JSON;空/全空返回 nil。
func ParseTargetCustomer(raw json.RawMessage) *TargetCustomer {
	if len(raw) == 0 {
		return nil
	}
	var tc TargetCustomer
	if err := json.Unmarshal(raw, &tc); err != nil {
		return nil
	}
	return cleanTargetCustomer(&tc)
}

// ListByIDs 按 id 列表取矩阵;ids 为空时返回本企业全部(供 metric「全选」语义复用)。
func (s *Service) ListByIDs(tenantID int64, ids []int64) ([]Group, error) {
	if tenantID <= 0 {
		return nil, errors.New("tenant_id required")
	}
	if len(ids) == 0 {
		return s.List(tenantID)
	}
	var rows []Group
	if err := s.scoped(tenantID).Where("id IN ?", ids).Order("id DESC").Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

func cleanWords(in []string) []string {
	out := make([]string, 0, len(in))
	seen := map[string]bool{}
	for _, w := range in {
		w = strings.TrimSpace(w)
		if w == "" || seen[w] {
			continue
		}
		seen[w] = true
		out = append(out, w)
	}
	return out
}

func validMode(m string) bool {
	return m == CombineCartesian || m == CombinePaired || m == CombineRandom
}

func mustJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return b
}
