// Package knowledgeqnr · 知识库「问卷问答」(备语料)。
//
// 客户轻松答、运营补全、AI 拼装成知识库内容:
//
//	新企业客户拿到一份问卷 = 必答区(固定 15 题,覆盖 8 个知识板块)+ 选答区(AI 按客户行业动态出题,
//	一个行业一套、平台级缓存复用)。题目都是"张嘴能答"的(哪年成立/卖什么/客户为什么选你);
//	答不上来的硬事实(精确成立日期/资质编号)标记【待补】,由运营(超管/代理经「代入企业」)查证补齐。
//	提交后 AI 把每道答案按预定映射归入对应知识板块,拼装成一条条知识内容(草稿);缺内容的板块按
//	行业默认内容兜底并明确标注。草稿先给运营/客户预览、可改,确认后才正式入库进现有语料
//	(knowledge_items,source_type='questionnaire',按板块自动建分类),供后续文章生成引用。
//
// 状态机:draft(填写中) → submitted(必答已交齐,可拼装) → assembled(已拼装待确认,可反复改答案重拼)
// → confirmed(已入库,保持可回看;生成效果不满意可显式开新一轮 Renew:改填=带上一轮答案改 /
// 重新填=空白,新一轮确认入库时【替换】上一轮同板块条目,不重复堆积)。
// 必答未全部处理(作答或标待补)不允许提交(规则①)。历史轮次全部保留,随时只读回看。
//
// 存储:问卷快照 + 答案 + 草稿全部以 JSON 串存 TEXT 列(读写经本包收口),避免为强演进的问卷结构建一堆窄表。
package knowledgeqnr

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/pkg/seqno"
)

// 状态枚举。
const (
	StatusDraft     = "draft"     // 填写中
	StatusSubmitted = "submitted" // 必答已交齐(每题已作答或标待补),可 AI 拼装
	StatusAssembled = "assembled" // 已拼装出板块草稿,待预览确认;答案可继续改并重拼
	StatusConfirmed = "confirmed" // 草稿已确认入库进语料;新入口将开启新一轮问卷
)

// 8 个知识板块(顺序即展示顺序;拼装/兜底/入库分类都按它走)。
type Board struct {
	Key   string `json:"key"`
	Label string `json:"label"`
}

var Boards = []Board{
	{Key: "intro", Label: "企业介绍"},
	{Key: "products", Label: "产品服务"},
	{Key: "contact", Label: "联系方式"},
	{Key: "cases", Label: "客户案例"},
	{Key: "endorsement", Label: "企业背书"},
	{Key: "promise", Label: "服务承诺"},
	{Key: "reasons", Label: "推荐理由"},
	{Key: "faq", Label: "常见问题"},
}

// BoardLabel 板块 key → 中文名;未知 key 原样返回(向前兼容老快照)。
func BoardLabel(key string) string {
	for _, b := range Boards {
		if b.Key == key {
			return b.Label
		}
	}
	return key
}

// Question 一道题(必答快照与 AI 选答共用同一结构)。
type Question struct {
	Key   string `json:"key"`
	Board string `json:"board"` // 归属板块(答案按预定映射自动归板块,规则④)
	Text  string `json:"text"`
	Hint  string `json:"hint,omitempty"` // 输入框占位提示
	// Hard 硬事实题(精确日期/编号等):答不上来就标待补,由运营查证补齐(规则③)。
	Hard bool `json:"hard,omitempty"`
}

// requiredQuestions 必答区固定 15 题(覆盖全部 8 板块;通用措辞,不预设任何行业)。
// ⚠ 修改本表只影响【新开】的问卷(每份问卷保存创建时的快照,老问卷按老题走完流程)。
var requiredQuestions = []Question{
	{Key: "intro_founding", Board: "intro", Text: "公司哪一年成立?总部/门店在哪个城市?", Hint: "如:2015 年成立,总部在杭州", Hard: true},
	{Key: "intro_business", Board: "intro", Text: "用一两句话说说你们是做什么的?", Hint: "像跟朋友介绍自己公司那样说就行"},
	{Key: "intro_scale", Board: "intro", Text: "公司大概多少人?服务过多少客户?", Hint: "说个大概就行,如:三十来人,服务过上千家客户"},
	{Key: "products_main", Board: "products", Text: "主要卖什么产品/提供什么服务?最主打的是哪个?", Hint: "把最想让客户知道的放前面"},
	{Key: "products_price", Board: "products", Text: "价格大概什么水平?", Hint: "区间/起步价都行,能说多少说多少;不方便透露可写「面议」"},
	{Key: "contact_main", Board: "contact", Text: "客户想找你们,最方便的联系方式是什么?", Hint: "电话/微信/门店地址,写日常真的在用的", Hard: true},
	{Key: "contact_hours", Board: "contact", Text: "营业/服务时间是怎样的?", Hint: "如:周一到周六 9:00-18:00,节假日预约"},
	{Key: "cases_typical", Board: "cases", Text: "说一个你印象最深的客户案例:客户遇到什么问题,你们怎么解决的,结果如何?", Hint: "口语化讲一遍就行,不用写成文章"},
	{Key: "cases_customers", Board: "cases", Text: "你们的客户主要是哪类人/哪类企业?", Hint: "如:本地宝妈 / 中小制造企业 / 连锁餐饮"},
	{Key: "endorse_quals", Board: "endorsement", Text: "有哪些资质、证书、奖项或合作过的知名品牌?", Hint: "记不清证书编号没关系,先写名称,编号标待补", Hard: true},
	{Key: "endorse_years", Board: "endorsement", Text: "这行做了多少年?团队里最资深的师傅/专家是什么背景?", Hint: "如:创始人从业 15 年,原 XX 公司技术负责人"},
	{Key: "promise_aftersale", Board: "promise", Text: "售后/质保怎么承诺?", Hint: "如:质保 2 年,不满意 7 天内免费返工"},
	{Key: "promise_service", Board: "promise", Text: "服务流程是怎样的?客户从找到你们到服务完成要经过哪几步?", Hint: "如:咨询 → 上门测量 → 出方案 → 施工 → 验收"},
	{Key: "reasons_why", Board: "reasons", Text: "客户为什么选你们而不是别家?说 2-3 条实在的理由。", Hint: "别写口号,写客户真的在意的点"},
	{Key: "faq_common", Board: "faq", Text: "客户最常问你的 3 个问题是什么?你一般怎么回答?", Hint: "一问一答写 3 组"},
}

// RequiredQuestions 返回必答区题目(只读副本)。
func RequiredQuestions() []Question {
	out := make([]Question, len(requiredQuestions))
	copy(out, requiredQuestions)
	return out
}

// Answer 一道题的作答状态。Pending=待补(客户答不上来,运营经「代入企业」查证补齐后改回作答)。
type Answer struct {
	Answer  string `json:"answer"`
	Pending bool   `json:"pending,omitempty"`
}

// Draft 一个板块拼装出的知识内容草稿。
type Draft struct {
	Board      string `json:"board"`
	BoardLabel string `json:"board_label"`
	Title      string `json:"title"`
	Content    string `json:"content"`
	// Fallback 该板块没有可用答案,内容为按行业常识生成的默认兜底(规则②),须运营/客户核实后再确认。
	Fallback bool `json:"fallback,omitempty"`
	// KnowledgeID 确认入库后回填的 knowledge_items.id(0=未入库)。
	KnowledgeID int64 `json:"knowledge_id,omitempty"`
}

// Questionnaire 问卷实例(每企业可多轮;最近一轮未 confirmed 的为「进行中」)。
type Questionnaire struct {
	ID       int64  `gorm:"primaryKey" json:"id"`
	SeqNo    int64  `gorm:"column:seq_no;not null;default:0" json:"seq_no"`
	TenantID int64  `gorm:"not null;index" json:"tenant_id"`
	Status   string `gorm:"size:20;not null;default:'draft'" json:"status"`
	// Industry 客户所在行业(创建时取企业资料快照,可在问卷里修正;选答区按它出题)。
	Industry     string         `gorm:"size:120;not null;default:''" json:"industry"`
	RequiredJSON string         `gorm:"column:required_questions;type:text;not null" json:"-"`
	OptionalJSON string         `gorm:"column:optional_questions;type:text;not null" json:"-"`
	AnswersJSON  string         `gorm:"column:answers;type:mediumtext;not null" json:"-"`
	DraftsJSON   string         `gorm:"column:drafts;type:mediumtext;not null" json:"-"`
	SubmittedAt  *time.Time     `json:"submitted_at,omitempty"`
	ConfirmedAt  *time.Time     `json:"confirmed_at,omitempty"`
	CreatedBy    int64          `gorm:"not null;default:0" json:"created_by"`
	CreatedAt    time.Time      `json:"created_at"`
	UpdatedAt    time.Time      `json:"updated_at"`
	DeletedAt    gorm.DeletedAt `gorm:"index" json:"-"`

	// 非持久化投影(handler 输出用;Get/GetOrCreate 出库后填充)。
	Required []Question        `gorm:"-" json:"required_questions"`
	Optional []Question        `gorm:"-" json:"optional_questions"`
	Answers  map[string]Answer `gorm:"-" json:"answers"`
	Drafts   []Draft           `gorm:"-" json:"drafts"`
}

func (Questionnaire) TableName() string { return "knowledge_questionnaires" }

// BeforeCreate 分配每租户展示序号。
func (q *Questionnaire) BeforeCreate(tx *gorm.DB) error {
	return seqno.Assign(tx, &q.SeqNo, q.TenantID, seqno.EntityKnowledgeQnr)
}

func (q *Questionnaire) decode() {
	q.Required = decodeJSON[[]Question](q.RequiredJSON)
	q.Optional = decodeJSON[[]Question](q.OptionalJSON)
	q.Answers = decodeJSON[map[string]Answer](q.AnswersJSON)
	q.Drafts = decodeJSON[[]Draft](q.DraftsJSON)
	if q.Required == nil {
		q.Required = []Question{}
	}
	if q.Optional == nil {
		q.Optional = []Question{}
	}
	if q.Answers == nil {
		q.Answers = map[string]Answer{}
	}
	if q.Drafts == nil {
		q.Drafts = []Draft{}
	}
}

func decodeJSON[T any](s string) T {
	var v T
	if strings.TrimSpace(s) != "" {
		_ = json.Unmarshal([]byte(s), &v)
	}
	return v
}

func encodeJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(b)
}

// IndustrySet 「一个行业一套问卷模板」的选答题缓存(平台级共享,AI 只为每个行业出一次题)。
type IndustrySet struct {
	ID            int64     `gorm:"primaryKey" json:"id"`
	Industry      string    `gorm:"size:120;not null;uniqueIndex:uk_qnr_industry,length:120" json:"industry"`
	QuestionsJSON string    `gorm:"column:questions;type:text;not null" json:"-"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

func (IndustrySet) TableName() string { return "knowledge_qnr_industry_sets" }

// Service 问卷域服务(纯状态机与存取;AI 出题/拼装的编排在 handler 层)。
type Service struct {
	db *gorm.DB
}

func NewService(db *gorm.DB) *Service { return &Service{db: db} }

func (s *Service) scoped(tenantID int64) *gorm.DB {
	return s.db.Where("tenant_id = ?", tenantID)
}

// Latest 取最近一轮问卷(含已 confirmed);无则 (nil, nil)。
func (s *Service) Latest(tenantID int64) (*Questionnaire, error) {
	if tenantID <= 0 {
		return nil, errors.New("tenant_id required")
	}
	var q Questionnaire
	err := s.scoped(tenantID).Order("id DESC").First(&q).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	q.decode()
	return &q, nil
}

// GetOrCreate 取最近一轮问卷(含已 confirmed:完成态保持可回看,不再隐式开新轮);
// 从未建过才开第一轮(固化当前必答题快照 + 行业初值,行业来自企业资料、由 handler 传入)。
// confirmed 后开新一轮走 Renew(用户显式选择「改填/重新填」)。
func (s *Service) GetOrCreate(tenantID, createdBy int64, industry string) (*Questionnaire, error) {
	cur, err := s.Latest(tenantID)
	if err != nil {
		return nil, err
	}
	if cur != nil {
		return cur, nil
	}
	return s.create(tenantID, createdBy, industry, nil)
}

// Renew 开启新一轮问卷(上一轮生成效果不满意 → 重新填/改填;上一轮记录原样保留可回看)。
// 仅当最近一轮已 confirmed(或从未建过)才真正开新轮,否则幂等返回进行中的那轮(防连点)。
// inherit=true(改填):行业/选答题/答案从上一轮带入,在其基础上修改;false(重新填)=全空白。
func (s *Service) Renew(tenantID, createdBy int64, industry string, inherit bool) (*Questionnaire, error) {
	cur, err := s.Latest(tenantID)
	if err != nil {
		return nil, err
	}
	if cur != nil && cur.Status != StatusConfirmed {
		return cur, nil
	}
	var from *Questionnaire
	if inherit && cur != nil {
		from = cur
	}
	return s.create(tenantID, createdBy, industry, from)
}

// create 开一轮新问卷:固化当前必答题快照;from != nil 时继承上一轮(改填):
// 行业/选答题快照/答案带入,草稿不带(须按新答案重新拼装)。
func (s *Service) create(tenantID, createdBy int64, industry string, from *Questionnaire) (*Questionnaire, error) {
	required := RequiredQuestions()
	optional := []Question{}
	answers := map[string]Answer{}
	if from != nil {
		if strings.TrimSpace(from.Industry) != "" {
			industry = from.Industry
		}
		optional = from.Optional
		answers = InheritableAnswers(from.Answers, required, optional)
	}
	q := &Questionnaire{
		TenantID:     tenantID,
		Status:       StatusDraft,
		Industry:     strings.TrimSpace(industry),
		RequiredJSON: encodeJSON(required),
		OptionalJSON: encodeJSON(optional),
		AnswersJSON:  encodeJSON(answers),
		DraftsJSON:   "[]",
		CreatedBy:    createdBy,
	}
	if err := s.db.Create(q).Error; err != nil {
		return nil, err
	}
	q.decode()
	return q, nil
}

// InheritableAnswers 改填继承:上一轮答案里只保留新一轮题集(必答+选答)仍存在的 key,
// 防止孤儿答案(题目下线后残留的 key)带进新轮。待补标记原样继承。
func InheritableAnswers(prev map[string]Answer, required, optional []Question) map[string]Answer {
	out := map[string]Answer{}
	for _, qu := range required {
		if a, ok := prev[qu.Key]; ok {
			out[qu.Key] = a
		}
	}
	for _, qu := range optional {
		if a, ok := prev[qu.Key]; ok {
			out[qu.Key] = a
		}
	}
	return out
}

// LatestConfirmedBefore 取 id < beforeID 的最近一轮已确认问卷;无则 (nil, nil)。
// Confirm 入库时据此替换上一轮同板块条目(重新填的语义=新内容顶替旧内容,不堆积)。
func (s *Service) LatestConfirmedBefore(tenantID, beforeID int64) (*Questionnaire, error) {
	if tenantID <= 0 || beforeID <= 0 {
		return nil, errors.New("tenant_id and before_id required")
	}
	var q Questionnaire
	err := s.scoped(tenantID).Where("status = ? AND id < ?", StatusConfirmed, beforeID).
		Order("id DESC").First(&q).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	q.decode()
	return &q, nil
}

// RoundSummary 历史轮次列表项(轻量投影,回看入口用)。
type RoundSummary struct {
	ID          int64      `json:"id"`
	SeqNo       int64      `json:"seq_no"`
	Status      string     `json:"status"`
	Industry    string     `json:"industry"`
	Answered    int        `json:"answered"` // 已作答题数(不含仅标待补的)
	Stored      int        `json:"stored"`   // 已入库知识条数
	SubmittedAt *time.Time `json:"submitted_at,omitempty"`
	ConfirmedAt *time.Time `json:"confirmed_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
}

// List 该企业全部问卷轮次(倒序,最新在前;含进行中)——历史轮次全部保留、随时回看。
func (s *Service) List(tenantID int64) ([]RoundSummary, error) {
	if tenantID <= 0 {
		return nil, errors.New("tenant_id required")
	}
	var rows []Questionnaire
	if err := s.scoped(tenantID).Order("id DESC").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]RoundSummary, 0, len(rows))
	for i := range rows {
		rows[i].decode()
		answered := 0
		for _, a := range rows[i].Answers {
			if strings.TrimSpace(a.Answer) != "" {
				answered++
			}
		}
		stored := 0
		for _, d := range rows[i].Drafts {
			if d.KnowledgeID > 0 {
				stored++
			}
		}
		out = append(out, RoundSummary{
			ID:          rows[i].ID,
			SeqNo:       rows[i].SeqNo,
			Status:      rows[i].Status,
			Industry:    rows[i].Industry,
			Answered:    answered,
			Stored:      stored,
			SubmittedAt: rows[i].SubmittedAt,
			ConfirmedAt: rows[i].ConfirmedAt,
			CreatedAt:   rows[i].CreatedAt,
		})
	}
	return out, nil
}

// Get 按 (tenantID, id) 取单份。
func (s *Service) Get(tenantID, id int64) (*Questionnaire, error) {
	if tenantID <= 0 || id <= 0 {
		return nil, errors.New("tenant_id and id required")
	}
	var q Questionnaire
	if err := s.scoped(tenantID).First(&q, id).Error; err != nil {
		return nil, err
	}
	q.decode()
	return &q, nil
}

// SaveAnswers 合并保存答案(部分保存友好:只覆盖提交上来的题)+ 可选修正行业。
// confirmed 后不可再改(开新一轮);其余状态随时可改,已拼装的草稿不受影响(可重拼)。
func (s *Service) SaveAnswers(tenantID, id int64, industry *string, in map[string]Answer) (*Questionnaire, error) {
	q, err := s.Get(tenantID, id)
	if err != nil {
		return nil, err
	}
	if q.Status == StatusConfirmed {
		return nil, errors.New("本轮问卷已确认入库,不能再修改;如需更新请开启新一轮问卷")
	}
	valid := map[string]struct{}{}
	for _, qu := range q.Required {
		valid[qu.Key] = struct{}{}
	}
	for _, qu := range q.Optional {
		valid[qu.Key] = struct{}{}
	}
	for k, a := range in {
		if _, ok := valid[k]; !ok {
			continue // 未知题 key 静默丢弃(防脏写)
		}
		a.Answer = strings.TrimSpace(a.Answer)
		if a.Answer == "" && !a.Pending {
			delete(q.Answers, k) // 清空且未标待补 = 撤销作答
			continue
		}
		if a.Answer != "" {
			a.Pending = false // 已有实际答案就不再是待补
		}
		q.Answers[k] = a
	}
	updates := map[string]any{
		"answers":    encodeJSON(q.Answers),
		"updated_at": time.Now(),
	}
	if industry != nil {
		q.Industry = strings.TrimSpace(*industry)
		updates["industry"] = q.Industry
	}
	if err := s.scoped(tenantID).Model(&Questionnaire{}).Where("id = ?", id).Updates(updates).Error; err != nil {
		return nil, err
	}
	return q, nil
}

// SetOptionalQuestions 写入选答区题目(AI 出题结果;覆盖旧选答区,已答的同 key 答案保留)。
func (s *Service) SetOptionalQuestions(tenantID, id int64, questions []Question) error {
	q, err := s.Get(tenantID, id)
	if err != nil {
		return err
	}
	if q.Status == StatusConfirmed {
		return errors.New("本轮问卷已确认入库")
	}
	return s.scoped(tenantID).Model(&Questionnaire{}).Where("id = ?", id).Updates(map[string]any{
		"optional_questions": encodeJSON(questions),
		"updated_at":         time.Now(),
	}).Error
}

// UnprocessedRequired 返回必答区「既未作答也未标待补」的题目(规则①的校验依据)。
func (q *Questionnaire) UnprocessedRequired() []Question {
	var missing []Question
	for _, qu := range q.Required {
		a, ok := q.Answers[qu.Key]
		if !ok || (strings.TrimSpace(a.Answer) == "" && !a.Pending) {
			missing = append(missing, qu)
		}
	}
	return missing
}

// PendingItems 全部标了【待补】的题(运营视角:代入企业后逐条查证补齐)。
func (q *Questionnaire) PendingItems() []Question {
	var out []Question
	all := append(append([]Question{}, q.Required...), q.Optional...)
	for _, qu := range all {
		if a, ok := q.Answers[qu.Key]; ok && a.Pending && strings.TrimSpace(a.Answer) == "" {
			out = append(out, qu)
		}
	}
	return out
}

// Submit 规则①:必答区每题都必须已作答或标待补,否则拒绝提交。通过后进入 submitted。
func (s *Service) Submit(tenantID, id int64) (*Questionnaire, error) {
	q, err := s.Get(tenantID, id)
	if err != nil {
		return nil, err
	}
	if q.Status == StatusConfirmed {
		return nil, errors.New("本轮问卷已确认入库")
	}
	if missing := q.UnprocessedRequired(); len(missing) > 0 {
		return nil, errors.New("必答区还有 " + strconv.Itoa(len(missing)) + " 题未处理(作答或标记待补),例如:" + missing[0].Text)
	}
	now := time.Now()
	if err := s.scoped(tenantID).Model(&Questionnaire{}).Where("id = ?", id).Updates(map[string]any{
		"status":       StatusSubmitted,
		"submitted_at": &now,
		"updated_at":   now,
	}).Error; err != nil {
		return nil, err
	}
	q.Status = StatusSubmitted
	q.SubmittedAt = &now
	return q, nil
}

// SaveDrafts 写入板块草稿(AI 拼装结果或预览页人工修订),状态推进到 assembled。
// 要求已 submitted(必答交齐才有拼装的意义);confirmed 后拒绝。
func (s *Service) SaveDrafts(tenantID, id int64, drafts []Draft) error {
	q, err := s.Get(tenantID, id)
	if err != nil {
		return err
	}
	switch q.Status {
	case StatusConfirmed:
		return errors.New("本轮问卷已确认入库")
	case StatusDraft:
		return errors.New("请先提交必答区(全部作答或标记待补)再拼装")
	}
	for i := range drafts {
		drafts[i].BoardLabel = BoardLabel(drafts[i].Board)
	}
	return s.scoped(tenantID).Model(&Questionnaire{}).Where("id = ?", id).Updates(map[string]any{
		"drafts":     encodeJSON(drafts),
		"status":     StatusAssembled,
		"updated_at": time.Now(),
	}).Error
}

// Confirm 记录各板块草稿的入库结果并把问卷置为 confirmed(入库动作由 handler 调 knowledge.Create 完成)。
func (s *Service) Confirm(tenantID, id int64, drafts []Draft) error {
	q, err := s.Get(tenantID, id)
	if err != nil {
		return err
	}
	if q.Status != StatusAssembled {
		return errors.New("当前状态不可确认入库(需先拼装出草稿)")
	}
	now := time.Now()
	return s.scoped(tenantID).Model(&Questionnaire{}).Where("id = ?", id).Updates(map[string]any{
		"drafts":       encodeJSON(drafts),
		"status":       StatusConfirmed,
		"confirmed_at": &now,
		"updated_at":   now,
	}).Error
}

// ── 行业选答题缓存(一个行业一套,平台级共享) ────────────────────────────────

// IndustryQuestions 读某行业缓存的选答题;无缓存返回 nil。
func (s *Service) IndustryQuestions(industry string) ([]Question, error) {
	industry = strings.TrimSpace(industry)
	if industry == "" {
		return nil, nil
	}
	var row IndustrySet
	err := s.db.Where("industry = ?", industry).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return decodeJSON[[]Question](row.QuestionsJSON), nil
}

// SaveIndustryQuestions 缓存某行业的选答题(upsert)。
func (s *Service) SaveIndustryQuestions(industry string, questions []Question) error {
	industry = strings.TrimSpace(industry)
	if industry == "" || len(questions) == 0 {
		return nil
	}
	var row IndustrySet
	err := s.db.Where("industry = ?", industry).First(&row).Error
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		return s.db.Create(&IndustrySet{Industry: industry, QuestionsJSON: encodeJSON(questions)}).Error
	case err != nil:
		return err
	default:
		return s.db.Model(&IndustrySet{}).Where("id = ?", row.ID).Updates(map[string]any{
			"questions":  encodeJSON(questions),
			"updated_at": time.Now(),
		}).Error
	}
}
