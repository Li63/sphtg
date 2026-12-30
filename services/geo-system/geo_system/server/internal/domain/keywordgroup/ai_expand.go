// ai_expand.go AI 智能拓词:把 5 维矩阵 + 面向客户交给 LLM,生成【自然、像真实搜索】的长尾词,
// 落 ai_keywords 缓存供下游(批量/自动任务/AI 测评词池)零成本复用。
//
// 设计要点:
//   - 只在「建矩阵 / 编辑改了拓词配置 / 手动点重新生成」时调 LLM(后台 best-effort 或显式同步),
//     绝不放进 Expand 热路径(批量一次可能 Expand 上百次,放进去会被 LLM 成本/延迟拖垮)。
//   - 节点(独立部署)模式下 LLM 经中心代理执行、key 不下发;与「生成提问词」同口径不计费(无 BillAction)。
//   - gen 为 nil(未注入 / 单元测试)时全部静默跳过,ai 模式 Expand 自动回落机械组合,功能不破。
package keywordgroup

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"go.uber.org/zap"
)

// aiExpandTimeout 单次 AI 拓词 LLM 调用上限。给足:可生成上百条长尾词,慢供应商也不轻易截断。
// 整个生成走【后台异步任务】(不占用 HTTP 连接),前端轮询状态,故这里可以宽松。
const aiExpandTimeout = 240 * time.Second

// spawnAIExpand 启动一个后台 AI 拓词任务(best-effort);同一矩阵已有任务在跑则跳过,返回是否真的启动。
// 用独立 background ctx(不随请求取消)+ 宽松超时;状态经 aiInflight/aiErr 暴露给状态查询端点。
func (s *Service) spawnAIExpand(tenantID, id int64, dims Dimensions, tc *TargetCustomer, want int) bool {
	if s.gen == nil {
		return false
	}
	if _, busy := s.aiInflight.LoadOrStore(id, struct{}{}); busy {
		return false // 已有任务在跑,不重复派发
	}
	s.aiErr.Delete(id) // 新任务清掉上次错误
	go func() {
		defer s.aiInflight.Delete(id)
		ctx, cancel := context.WithTimeout(context.Background(), aiExpandTimeout)
		defer cancel()
		if _, err := s.regenerateInto(ctx, tenantID, id, dims, tc, want); err != nil {
			s.aiErr.Store(id, err.Error())
			s.log.Warn("keywordgroup: AI 拓词失败(Expand 期间回落机械组合)",
				zap.Int64("tenant_id", tenantID), zap.Int64("group_id", id), zap.Error(err))
		}
	}()
	return true
}

// maybeKickAIExpand 在 ai 模式下【后台 best-effort】重算 AI 拓词缓存,不阻塞调用方(建/改矩阵)。
func (s *Service) maybeKickAIExpand(g *Group) {
	if g == nil || s.gen == nil || normalizeExpandMode(g.ExpandMode) != ExpandModeAI {
		return
	}
	dimsPtr := parseDimensions(g.Dimensions)
	if dimsPtr == nil || (len(dimsPtr.Core) == 0 && len(dimsPtr.Industry) == 0) {
		return // 无可用维度,不浪费一次 LLM 调用
	}
	dims := *dimsPtr
	want := resolveAIKeywordCount(g.AIKeywordCount, dims)
	s.spawnAIExpand(g.TenantID, g.ID, dims, ParseTargetCustomer(g.TargetCustomer), want)
}

// KickAIExpand 手动触发一次后台 AI 拓词(供「生成/重新生成拓词」端点)。返回是否真的启动了新任务
// (false=已有任务在跑,不重复派发)。生成是异步的:落 ai_keywords 后由状态查询端点告知前端。
//
// countOverride>0 时按它(再受矩阵自动上限约束)生成,并把该值持久化到 ai_keyword_count;<=0 用矩阵上存值。
func (s *Service) KickAIExpand(tenantID, id int64, countOverride int) (bool, error) {
	if s.gen == nil {
		return false, fmt.Errorf("AI 拓词未启用(LLM 未就绪)")
	}
	g, err := s.Get(tenantID, id)
	if err != nil {
		return false, err
	}
	dims := parseDimensions(g.Dimensions)
	if dims == nil || (len(dims.Core) == 0 && len(dims.Industry) == 0) {
		return false, fmt.Errorf("矩阵产品/服务词或商家类型词为空,无法 AI 拓词")
	}
	wantCfg := g.AIKeywordCount
	if countOverride > 0 {
		wantCfg = clampAICount(countOverride)
		_ = s.scoped(tenantID).Model(&Group{}).Where("id = ?", id).Update("ai_keyword_count", wantCfg).Error
	}
	want := resolveAIKeywordCount(wantCfg, *dims)
	return s.spawnAIExpand(tenantID, id, *dims, ParseTargetCustomer(g.TargetCustomer), want), nil
}

// AIExpandStatus 查询某矩阵的 AI 拓词任务状态(供前端轮询)。
//
//	generating=true → 后台正在生成;words=当前 ai_keywords(生成完成后即为新词);
//	errMsg!="" → 上次后台生成失败(供前端提示);autoCap=按词量推导的自动上限。
func (s *Service) AIExpandStatus(tenantID, id int64) (generating bool, words []string, autoCap int, errMsg string, err error) {
	g, gerr := s.Get(tenantID, id)
	if gerr != nil {
		return false, nil, 0, "", gerr
	}
	_, generating = s.aiInflight.Load(id)
	words = cleanWords(parseStringList(g.AIKeywords))
	if d := parseDimensions(g.Dimensions); d != nil {
		autoCap = AutoKeywordCap(*d)
	}
	if v, ok := s.aiErr.Load(id); ok {
		errMsg, _ = v.(string)
	}
	return generating, words, autoCap, errMsg, nil
}

// regenerateInto 调 LLM 生成长尾词并写入该矩阵的 ai_keywords 列(scoped by tenant+id)。want=本次目标条数。
func (s *Service) regenerateInto(ctx context.Context, tenantID, id int64, dims Dimensions, tc *TargetCustomer, want int) ([]string, error) {
	words, err := s.generateAIKeywords(ctx, tenantID, dims, tc, want)
	if err != nil {
		return nil, err
	}
	if len(words) == 0 {
		return nil, fmt.Errorf("AI 未产出有效长尾词")
	}
	res := s.scoped(tenantID).Model(&Group{}).Where("id = ?", id).Updates(map[string]any{
		"ai_keywords": mustJSON(words),
		"updated_at":  time.Now(),
	})
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected == 0 {
		return nil, fmt.Errorf("not found")
	}
	return words, nil
}

// generateAIKeywords 构造 prompt → 调 LLM → 解析 JSON → 清洗去重截断。
func (s *Service) generateAIKeywords(ctx context.Context, tenantID int64, dims Dimensions, tc *TargetCustomer, want int) ([]string, error) {
	dims = cleanDimensions(dims)
	prompt := buildAIExpandPrompt(dims, tc, want)
	// 温度 0.5:既有自然措辞又不放飞自创意图(严格围绕矩阵维度词)。
	// MaxTokens 按目标条数自适应给足(每条 + JSON 约 35 token,留余量),本地夹到 [8000, 200000];
	// 该值再由 llm.resolveMaxTokens 按所选模型 provider 配置的输出上限封顶。即便仍被供应商截断,
	// parseAIKeywords/salvageKeywords 也能抢救完整词。
	text, err := s.gen.GenerateTextWith(ctx, tenantID, prompt, 0.5, aiMaxTokensFor(want))
	if err != nil {
		return nil, err
	}
	words := parseAIKeywords(text)
	words = cleanWords(words) // trim + 去重(复用本包清洗)
	words = sanitizeAIKeywords(words)
	return capList(words, want), nil
}

// aiMaxTokensFor 按目标条数给足 MaxTokens,本地夹到 [8000, 200000];最终再由 provider 配置封顶。
func aiMaxTokensFor(want int) int {
	mt := want*35 + 4000
	if mt < 8000 {
		mt = 8000
	}
	if mt > 200000 {
		mt = 200000
	}
	return mt
}

// buildAIExpandPrompt 用 5 维 + 面向客户构造「生成高质量长尾词」的指令。
//
// 白标 SaaS 硬规矩(见 memory ai-prompt-no-hardcoded-industry):prompt 里【绝不写死任何行业/产品/示例词】。
// 设计哲学:AI 是【矩阵维度词的自然组合器】—— 严格用矩阵给的产品/服务、商家类型、地区、前缀、后缀作素材,
// 智能挑通顺组合 + 自然措辞,但【不自创矩阵里没有的修饰或搜索意图】(否则会放飞、偏离运营配的词)。
func buildAIExpandPrompt(d Dimensions, tc *TargetCustomer, want int) string {
	d = cleanDimensions(d)
	var sb strings.Builder
	sb.WriteString("你是资深关键词策划。请把下面矩阵里的【各维度词】智能组合成【自然、像真实搜索】的长尾搜索词。\n\n")

	sb.WriteString("【铁律 —— 严格围绕矩阵维度词,不要放飞】\n")
	sb.WriteString("· 每个长尾词都必须由矩阵给的词【组合】而来,主体是其中一个产品/服务词。\n")
	hasPrefix := len(d.Prefix) > 0
	hasSuffix := len(d.Suffix) > 0
	if hasPrefix {
		sb.WriteString("· 修饰词【只能用】下面「前缀词」列表里的,放在产品/服务词前面,不要自创别的修饰。\n")
	}
	if hasSuffix {
		sb.WriteString("· 搜索意图【只能用】下面「后缀词」列表里的;【不要】凭空冒出后缀列表里没有的意图")
		sb.WriteString("(例如别擅自加「是什么/原理/怎么做/区别/有没有用/常见坑/隐藏费用」这类没在后缀里给的意图)。\n")
	}
	sb.WriteString("· 只有某个维度【完全没给词】时,该维度才允许用最贴近的自然表达补足,其余一律用给定的词。\n\n")

	sb.WriteString("【矩阵维度词(组合的唯一素材)】\n")
	writeDim := func(label string, ws []string) {
		if len(ws) > 0 {
			sb.WriteString("- " + label + ":" + strings.Join(ws, "、") + "\n")
		}
	}
	writeDim("地区词(自然时融入,一条里绝不重复出现)", d.Region)
	writeDim("前缀词(放在产品/服务词前的定语)", d.Prefix)
	writeDim("产品/服务词(每条必含其中一个作主体)", d.Core)
	writeDim("商家类型词(品牌/厂家/供应商等,放在产品/服务词后)", d.Industry)
	writeDim("后缀词 / 搜索意图(放在末尾)", d.Suffix)

	if tc != nil && (tc.Category != "" || len(tc.Industries) > 0) {
		sb.WriteString("\n【面向客户】这些词出自:")
		sb.WriteString(tc.Category)
		if len(tc.Industries) > 0 {
			sb.WriteString("(细分:" + strings.Join(tc.Industries, "、") + ")")
		}
		sb.WriteString("。站在他们【挑选/采购这个产品或服务】的视角组合。\n")
	}

	sb.WriteString("\n【组合规则 —— 严格用上面的词,但每条要『少而精、读着自然』】\n")
	sb.WriteString("1. ★每条只用【少数】维度:一个产品/服务词(必)+ 最多再加 1-2 个(或一个前缀、或一个后缀意图、或地区、或商家类型)。\n")
	sb.WriteString("   采用自然语序『地区+前缀+产品/服务+商家类型+后缀』;不使用的维度直接省略。\n")
	sb.WriteString("   【绝不】把五个维度一股脑全堆进同一条 —— 那样又长又生硬、像堆关键词,不是真人在搜。\n")
	sb.WriteString("   ✅ 自然(每条 2-3 个元素):『产品/服务+后缀意图』/『前缀+产品/服务』/『地区+产品/服务+意图』/『产品/服务+商家类型+意图』\n")
	sb.WriteString("   ❌ 生硬(全堆一条):『地区+前缀+产品/服务+商家类型+后缀』一锅端\n")
	sb.WriteString("2. ★跨条【轮换】组合方式,别每条一个模子:这条只配后缀、那条只配前缀、另一条带地区或商家类型……整批读起来要有变化。\n")
	sb.WriteString("3. ★去语义重复:若产品/服务词里意思相近(如『X / X设备 / X产品』,或几个近义说法),把它们当【可替换的同义说法】,\n")
	sb.WriteString("   只挑代表性的组合,【绝不】把每个近义产品/服务词都配满所有前缀×后缀(那会产出一大堆意思几乎一样的词)。宁可少而精。\n")
	sb.WriteString("4. 词序要顺,可加极少量连接字(的/做/在)让短语通顺;地区/商家类型在一条里不重复(绝不出现同一地区两次)。\n")
	if tc != nil && len(tc.Industries) > 0 {
		sb.WriteString("5. ★结合面向客户:针对给的【每个细分行业】各产出几条贴合它的具体搜索,而不是把细分行业名生硬加在每条前面。\n")
	}
	sb.WriteString(fmt.Sprintf("6. 约 %d 条(若矩阵里近义词多,宁可少给、保证条条意思都不同);每条 6-24 字中文搜索短语;不出现品牌名、不编造参数/数字。\n", want))
	sb.WriteString("7. 只围绕上面矩阵给的词,绝不跑题;不要任何解释、不要 markdown、不要编号。\n\n")
	sb.WriteString(`只输出严格 JSON,形如 {"keywords":["第一个搜索词","第二个搜索词","..."]};数组里只放最终长尾词。`)
	return sb.String()
}

// parseAIKeywords 从 LLM 返回里抽取 keywords 数组(容错:剥 ```json 围栏 + 截首个 { 到末 })。
func parseAIKeywords(text string) []string {
	raw := strings.TrimSpace(text)
	raw = strings.TrimPrefix(raw, "```json")
	raw = strings.TrimPrefix(raw, "```JSON")
	raw = strings.TrimPrefix(raw, "```")
	raw = strings.TrimSuffix(raw, "```")
	raw = strings.TrimSpace(raw)
	// 容错:截取首个 '{' 到最后一个 '}',丢弃模型可能多写的解释文本。
	if i := strings.IndexByte(raw, '{'); i >= 0 {
		if j := strings.LastIndexByte(raw, '}'); j > i {
			raw = raw[i : j+1]
		}
	}
	var parsed struct {
		Keywords []string `json:"keywords"`
	}
	if err := json.Unmarshal([]byte(raw), &parsed); err == nil && len(parsed.Keywords) > 0 {
		return parsed.Keywords
	}
	// 兜底:模型直接回了裸数组 ["a","b"]。
	var arr []string
	if err := json.Unmarshal([]byte(raw), &arr); err == nil {
		return arr
	}
	// 抢救:JSON 被截断(高条数 + 供应商输出上限)→ 正常 Unmarshal 失败,但已生成的【完整】词不该丢。
	// 从 keywords 数组区抽取所有【完整的】双引号字符串,丢弃末尾被切断的那个,尽量保住已产出的词。
	return salvageKeywords(raw)
}

// reJSONString 匹配一个【完整的】JSON 字符串(含转义);末尾被截断、没有闭合引号的不会匹配。
var reJSONString = regexp.MustCompile(`"((?:[^"\\]|\\.)*)"`)

// salvageKeywords 从(可能被截断的)JSON 文本里抢救出完整的关键词字符串。
func salvageKeywords(raw string) []string {
	seg := raw
	if ki := strings.Index(raw, `"keywords"`); ki >= 0 { // 定位到 keywords 数组,跳过 key 本身
		if b := strings.IndexByte(raw[ki:], '['); b >= 0 {
			seg = raw[ki+b:]
		}
	} else if b := strings.IndexByte(raw, '['); b >= 0 {
		seg = raw[b:]
	}
	ms := reJSONString.FindAllStringSubmatch(seg, -1)
	out := make([]string, 0, len(ms))
	rep := strings.NewReplacer(`\"`, `"`, `\\`, `\`, `\n`, "", `\t`, "", `\r`, "")
	for _, m := range ms {
		out = append(out, rep.Replace(m[1]))
	}
	return out
}

// sanitizeAIKeywords 过滤明显不合格的词:空、过长、含换行/markdown 残渣。
func sanitizeAIKeywords(in []string) []string {
	out := make([]string, 0, len(in))
	for _, w := range in {
		w = strings.TrimSpace(w)
		w = strings.Trim(w, "\"'`*#-—·•。.,，、 ")
		if w == "" {
			continue
		}
		if strings.ContainsAny(w, "\n\r\t") {
			continue
		}
		if len([]rune(w)) > 40 { // 超长大概率是模型写成了句子,丢弃
			continue
		}
		out = append(out, w)
	}
	return out
}
