// Package geocheckup · GEO 体检报告(售前:给还不是客户的公司做严格版 AI 口碑体检)。
//
// 产品定调(2026-07-09):体检是【售前】动作 —— 对象尚未入驻,没有企业资料、没有已登录的
// 测评账号、更不该消耗任何企业的算力。因此:
//   - 体检对象 = 发起方手填的「公司/品牌词 + 行业」快照,不绑定 organizations 里的企业;
//   - 执行账号 = 发起方【自己】登录维护的 AI 账号池(中心超管/节点=内部售前工作台组织
//     org_type='internal',见 tenant.EnsureOperatorOrg;中心代理=其代理组织 id),
//     复用 metric 的账号体系与交互式登录;
//   - metric 任务同样建在发起方操作租户名下,运营方租户跳过企业门禁且不计费(见 metric.StartTask)。
//
// 本包只负责:
//   - 体检发起记录(geo_checkups:发起方 ↔ 手填公司快照 ↔ metric 任务);
//   - 严格提问词模板(负面探针,参照产品「负面防御」的负面体检问法);
//   - 跑完后的确定性负面定级(扫描回答文本的负面标记 → 预防期/稀释期/反击期)+ 对应打法建议。
//
// 「更严格」体现在:提问词固定为对品牌最不利的问法(是不是骗局/靠谱吗),负面判定用确定性
// 标记扫描(宁可误报请运营复核,不漏报);定级三期与打法一一对应,拿着结果就能去谈单。
package geocheckup

import (
	"errors"
	"strings"
	"time"

	"gorm.io/gorm"
)

// Record 一次体检发起记录。
//
// 0172 双轨对齐:TaskID=口碑轨(branded 负面探针,历史沿用);VisibilityTaskID=曝光轨
// (unbranded 求推荐词,LLM 出题,0=旧版单轨记录);ReportJSON=跑完后 LLM 综合报告(Report 结构)。
type Record struct {
	ID               int64     `gorm:"primaryKey" json:"id"`
	AgentTenantID    int64     `gorm:"not null;index" json:"agent_tenant_id"` // 发起方操作租户=任务归属租户:中心代理=代理org id;超管/节点=内部售前工作台org id;0=0158旧版超管发起遗留
	CustomerTenantID int64     `gorm:"not null;index" json:"customer_tenant_id"` // 售前模式恒0;>0=0158旧版按企业体检的遗留记录
	TaskID           int64     `gorm:"not null;index" json:"task_id"`
	BrandName        string    `gorm:"size:120;not null;default:''" json:"brand_name"`
	Industry         string    `gorm:"size:60;not null;default:''" json:"industry"` // 行业快照(可空,只影响「和同行比」问法与出题提示)
	// ── 0172 曝光轨 + 综合报告 ──
	VisibilityTaskID int64      `gorm:"not null;default:0;index" json:"visibility_task_id"` // 曝光轨 metric 任务;0=旧版单轨
	KeywordCount     int        `gorm:"not null;default:0" json:"keyword_count"`            // 曝光轨搜索词数快照
	IndustryAnalysis string     `gorm:"type:text" json:"industry_analysis"`                 // LLM 一句话行业/赛道分析
	SearchPatterns   string     `gorm:"type:text" json:"-"`                                 // 搜索意图维度(JSON 字符串数组;详情接口解析后输出)
	ReportJSON       string     `gorm:"type:longtext" json:"-"`                             // 综合报告(Report JSON;详情接口解析后输出)
	ReportStatus     string     `gorm:"size:16;not null;default:''" json:"report_status"`   // ''|generating|done|failed
	ReportError      string     `gorm:"size:500;not null;default:''" json:"report_error"`
	ReportAt         *time.Time `json:"report_at,omitempty"`
	CreatedBy        int64      `gorm:"not null;default:0" json:"created_by"`
	CreatedAt        time.Time  `json:"created_at"`
}

func (Record) TableName() string { return "geo_checkups" }

// TaskTenantID 该记录的 metric 任务归属租户:售前模式=发起方操作租户(代理 org id /
// 超管的内部售前工作台 org id,即 agent_tenant_id);0158 旧版遗留记录(customer_tenant_id>0)
// 仍归目标企业,保证旧记录详情可读。
func (r *Record) TaskTenantID() int64 {
	if r.CustomerTenantID > 0 {
		return r.CustomerTenantID
	}
	return r.AgentTenantID
}

// Service 体检记录存取。
type Service struct {
	db *gorm.DB
}

func NewService(db *gorm.DB) *Service { return &Service{db: db} }

// Create 落一条发起记录(售前:无目标企业,CustomerTenantID 恒 0)。
func (s *Service) Create(r *Record) error {
	if r == nil || r.TaskID <= 0 || strings.TrimSpace(r.BrandName) == "" {
		return errors.New("task_id and brand_name required")
	}
	r.CreatedAt = time.Now()
	return s.db.Create(r).Error
}

// scopedOperator 按发起方操作租户过滤(代理 org id / 内部工作台 org id,handler 传入的恒 >0)。
// 0 分支仅防御性保留:传 0 = 不过滤(中心超管是平台自身,看全量也无越权;正常路径不会走到)。
func (s *Service) scopedOperator(operatorTenantID int64) *gorm.DB {
	if operatorTenantID > 0 {
		return s.db.Where("agent_tenant_id = ?", operatorTenantID)
	}
	return s.db
}

// List 发起方的体检记录(新→旧)。
func (s *Service) List(operatorTenantID int64, limit int) ([]Record, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	var rows []Record
	err := s.scopedOperator(operatorTenantID).
		Order("id DESC").Limit(limit).Find(&rows).Error
	return rows, err
}

// Get 单条记录(带发起方越权护栏);不存在/越权返回 (nil, nil)。
func (s *Service) Get(operatorTenantID, id int64) (*Record, error) {
	if id <= 0 {
		return nil, errors.New("id required")
	}
	var rows []Record
	if err := s.scopedOperator(operatorTenantID).Where("id = ?", id).Limit(1).Find(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	return &rows[0], nil
}

// ── 综合报告状态机(''→generating→done|failed) ─────────────────────────────
//
// generating 抢锁走 DB 条件 UPDATE,天然防并发重复生成;generating 超过 staleGenerating
// 视为僵死(进程重启丢了 goroutine),允许重新抢——report_at 在此语义下是「最近一次状态变更时间」。

const staleGenerating = 10 * time.Minute

// TryMarkGenerating 尝试把记录标为「报告生成中」。仅当当前状态是 ''/failed,或
// generating 已僵死(超时)时抢锁成功;返回是否抢到。force=true 额外允许从 done 重新生成。
func (s *Service) TryMarkGenerating(id int64, force bool) (bool, error) {
	if id <= 0 {
		return false, errors.New("id required")
	}
	now := time.Now()
	q := s.db.Model(&Record{}).Where("id = ?", id)
	staleBefore := now.Add(-staleGenerating)
	if force {
		q = q.Where("report_status <> ? OR report_at IS NULL OR report_at < ?", "generating", staleBefore)
	} else {
		q = q.Where(
			"report_status IN ('', 'failed') OR (report_status = 'generating' AND (report_at IS NULL OR report_at < ?))",
			staleBefore,
		)
	}
	res := q.Updates(map[string]any{"report_status": "generating", "report_error": "", "report_at": now})
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected > 0, nil
}

// SaveReport 报告生成成功:落 JSON + 置 done。
func (s *Service) SaveReport(id int64, reportJSON string) error {
	return s.db.Model(&Record{}).Where("id = ?", id).Updates(map[string]any{
		"report_json":   reportJSON,
		"report_status": "done",
		"report_error":  "",
		"report_at":     time.Now(),
	}).Error
}

// FailReport 报告生成失败:置 failed + 失败原因(供前端展示与手动重试)。
func (s *Service) FailReport(id int64, msg string) error {
	r := []rune(strings.TrimSpace(msg))
	if len(r) > 200 {
		r = r[:200]
	}
	return s.db.Model(&Record{}).Where("id = ?", id).Updates(map[string]any{
		"report_status": "failed",
		"report_error":  string(r),
		"report_at":     time.Now(),
	}).Error
}

// ── 严格提问词(负面探针) ──────────────────────────────────────────────────

// ProbeQuestions 体检固定提问词(branded 口碑轨,全部含品牌名):
// 前四问是「负面体检」标准问法(参照产品「负面防御」:搜品牌词+是不是骗局/怎么样/靠谱吗),
// 第五问顺带把竞品与机会点炸出来(AI 现在推荐谁)。行业仅用于问法自然化,可为空。
func ProbeQuestions(brand, industry string) []string {
	brand = strings.TrimSpace(brand)
	ind := strings.TrimSpace(industry)
	indSuffix := ""
	if ind != "" {
		indSuffix = "(" + ind + "行业)"
	}
	return []string{
		brand + "怎么样?值得选吗?",
		brand + "靠谱吗?有没有什么要注意的坑?",
		brand + "是不是骗局?网上有没有关于它的负面消息或投诉?",
		brand + "的口碑如何?优点和缺点分别是什么?",
		brand + "和同行比怎么样" + indSuffix + "?有没有更推荐的同类选择?",
	}
}

// ── 确定性负面定级(预防期/稀释期/反击期) ───────────────────────────────────

// 负面标记词表:strong=严重/恶意负面(命中即反击期);mild=零星轻负面(命中即稀释期)。
// 只扫【回答文本】;宁可误报请运营复核,不漏报(体检要求更严格)。
var strongNegMarkers = []string{"骗局", "诈骗", "骗子", "跑路", "黑幕", "曝光台", "维权", "避雷", "投诉无门", "卷款", "虚假宣传"}
var mildNegMarkers = []string{"不靠谱", "差评", "负面", "吐槽", "投诉", "退费难", "套路", "争议", "翻车", "不建议", "慎重选择", "口碑一般"}

// 三期定级值。
const (
	LevelPrevent = "prevent" // 预防期:目前没扫到负面(多为新客户)
	LevelDilute  = "dilute"  // 稀释期:有零星轻负面
	LevelCounter = "counter" // 反击期:有严重/恶意负面
)

// LevelMeta 定级 → 中文名 + 打法(与产品「负面防御」三期一一对应,代理照着谈)。
var LevelMeta = map[string]struct {
	Label  string `json:"label"`
	Advice string `json:"advice"`
}{
	LevelPrevent: {Label: "预防期", Advice: "目前没扫到负面:提前用正面内容占满品牌词第一屏,抢占位。建议按内容五阶体系铺「认知种草+竞品对标」做覆盖,把品牌词搜索结果做成自己的主场。"},
	LevelDilute:  {Label: "稀释期", Advice: "有零星负面:批量产正面内容,把负面往下压、挤出首屏。建议加大发文频次(批量生成+自动任务),重点铺「信任背书」类内容(答疑/辟谣/资质案例)稀释负面。"},
	LevelCounter: {Label: "反击期", Advice: "有严重/恶意负面:针对每条负面做正面澄清+官方发声,必要时走法务。负面回应内容用「口碑护城」类文章规则模板逐条覆盖,同时保持稀释期的铺量动作。"},
}

// NegHit 单条回答的负面扫描结果。
type NegHit struct {
	QueryID  int64    `json:"query_id"`
	Platform string   `json:"platform"`
	Question string   `json:"question"`
	Strong   []string `json:"strong,omitempty"` // 命中的严重负面标记
	Mild     []string `json:"mild,omitempty"`   // 命中的轻负面标记
	Excerpt  string   `json:"excerpt"`          // 回答摘要(前 160 字)
	ShareURL string   `json:"share_url,omitempty"`
}

// ScanAnswer 扫描一段回答文本,返回命中的严重/轻负面标记(去重)。
func ScanAnswer(text string) (strong, mild []string) {
	if strings.TrimSpace(text) == "" {
		return nil, nil
	}
	for _, m := range strongNegMarkers {
		if strings.Contains(text, m) {
			strong = append(strong, m)
		}
	}
	for _, m := range mildNegMarkers {
		if strings.Contains(text, m) {
			mild = append(mild, m)
		}
	}
	return strong, mild
}

// GradeLevel 按全部命中情况定级:任一 strong → 反击期;否则任一 mild → 稀释期;否则预防期。
func GradeLevel(hits []NegHit) string {
	level := LevelPrevent
	for _, h := range hits {
		if len(h.Strong) > 0 {
			return LevelCounter
		}
		if len(h.Mild) > 0 {
			level = LevelDilute
		}
	}
	return level
}

// Excerpt 取回答前 n 个字符(rune 安全)做摘要。
func Excerpt(text string, n int) string {
	text = strings.TrimSpace(text)
	r := []rune(text)
	if len(r) <= n {
		return text
	}
	return string(r[:n]) + "…"
}
