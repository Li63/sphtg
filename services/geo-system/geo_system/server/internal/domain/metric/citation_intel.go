package metric

// citation_intel.go 「AI 测评信源洞察」装配 —— 100% 真实链接驱动,绝不编造。
//
// 业务定位(与 ai_dashboard.go 的 CitationSources 区别):
//   - CitationSources(已有):LLM 从答复**正文**里抽出来的来源**名**(字符串,如「知乎」),
//     ratio>0 时会被中性填充(美化层)。
//   - CitationIntel(本文件,新):浏览器引擎从平台**联网搜索结果卡片**抓到的**真实可点链接**
//     [{link,title}](metric_queries.citations)。按注册域名聚合,回答 GEO 最关键的问题:
//     「AI 回答行业问题时到底引用了哪些具体站点?我该去哪儿铺内容才能被引用?」
//
// 不变量(红线):
//   - 真实优先:域名聚合 100% 来自真实 citations;**绝不**因 fake_ratio 而虚构信源链接(空则面板隐藏)。
//   - 不暴露内部:summary/hints 输出绝不含模型/token;不硬编码品牌名(白标)。
//   - LLM 仅做「总结一句话」的可选增强,失败/超时一律回落确定性模板,绝不阻塞看板装配。

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"

	"go.uber.org/zap"

	domainllm "github.com/yuanxujie/geo-system/internal/domain/llm"
	infrallm "github.com/yuanxujie/geo-system/internal/infra/llm"
)

// ── DTO(Go ↔ TS 同步:portal-web src/api/metric.ts) ──────────────────────

// AICitationLink 一条真实信源链接(可点)。
type AICitationLink struct {
	Title string `json:"title"`
	Link  string `json:"link"`
}

// AICitationDomain 按注册域名聚合的信源条目。
type AICitationDomain struct {
	Domain    string           `json:"domain"`    // 聚合键(注册域名或特殊子站 host)
	SiteName  string           `json:"site_name"` // 可读站点名(知乎/百度百科/微信公众号…),未知回落域名
	Count     int              `json:"count"`     // 被引用次数
	Share     float64          `json:"share"`     // 在全部信源中的占比 0-1
	IsOwned   bool             `json:"is_owned"`  // 命中企业自有域(官网/自定义域名)
	Platforms []string         `json:"platforms"` // 哪些 AI 平台引了它(显示名)
	Samples   []AICitationLink `json:"samples"`   // 前 3 条真实样本链接(去重)
}

// AICitationHint 行动提示(每条可带跳转锚点,打通「测评→发现→发文」闭环)。
type AICitationHint struct {
	Text   string `json:"text"`
	Action string `json:"action"` // "" | selfmedia | media_square | site | knowledge
}

// AICitationIntel 信源洞察总负载(看板 + 任务详情共用)。
type AICitationIntel struct {
	Domains    []AICitationDomain `json:"domains"`     // 域名榜(按 count 降序,封顶)
	Total      int                `json:"total"`       // 总信源条数(真实)
	OwnedShare float64            `json:"owned_share"` // 自有内容被引占比 0-1
	ThirdShare float64            `json:"third_share"` // 第三方占比 0-1
	Summary    string             `json:"summary"`     // 一句话总结(LLM 或确定性模板)
	Hints      []AICitationHint   `json:"hints"`       // 行动提示
	UpdatedAt  time.Time          `json:"updated_at"`
}

// maxCitationDomains 域名榜封顶:前端按榜单展示,12 条足够覆盖主流信源结构。
const maxCitationDomains = 12

// ── 站点名映射(已知 host/域名 → 可读名) ───────────────────────────────────

// citationHostSite 特殊子站(同一注册域名下需细分):必须按完整 host 命中,否则会被并进母域。
var citationHostSite = map[string]string{
	"baike.baidu.com":     "百度百科",
	"baijiahao.baidu.com": "百家号",
	"zhidao.baidu.com":    "百度知道",
	"wenku.baidu.com":     "百度文库",
	"haokan.baidu.com":    "好看视频",
	"mp.weixin.qq.com":    "微信公众号",
	"zhuanlan.zhihu.com":  "知乎专栏",
	"new.qq.com":          "腾讯新闻",
}

// citationDomainSite 注册域名 → 可读站点名。未命中回落注册域名本身。
var citationDomainSite = map[string]string{
	"zhihu.com":       "知乎",
	"baidu.com":       "百度",
	"qq.com":          "腾讯网",
	"weixin.qq.com":   "微信",
	"toutiao.com":     "今日头条",
	"sohu.com":        "搜狐",
	"sina.com.cn":     "新浪",
	"163.com":         "网易",
	"xiaohongshu.com": "小红书",
	"bilibili.com":    "哔哩哔哩",
	"jianshu.com":     "简书",
	"csdn.net":        "CSDN",
	"cnblogs.com":     "博客园",
	"36kr.com":        "36氪",
	"ifeng.com":       "凤凰网",
	"people.com.cn":   "人民网",
	"xinhuanet.com":   "新华网",
	"chinaz.com":      "站长之家",
	"douyin.com":      "抖音",
	"kuaishou.com":    "快手",
	"weibo.com":       "微博",
	"tianyancha.com":  "天眼查",
	"qcc.com":         "企查查",
	"aiqicha.com":     "爱企查",
	"autohome.com.cn": "汽车之家",
	"zol.com.cn":      "中关村在线",
	"smzdm.com":       "什么值得买",
	"dianping.com":    "大众点评",
	"zhihu.cn":        "知乎",
}

// citationSelfmediaSites 站点名 → 可经「自媒体发文」直接铺内容(给行动提示带 selfmedia 锚点)。
var citationSelfmediaSites = map[string]bool{
	"知乎": true, "知乎专栏": true, "微信公众号": true, "今日头条": true, "搜狐": true,
	"百家号": true, "小红书": true, "哔哩哔哩": true, "简书": true, "CSDN": true,
	"博客园": true, "网易": true, "什么值得买": true, "大众点评": true,
}

// multiLevelTLDs 常见多级公共后缀(CN 信源为主),用于提取注册域名(eTLD+1)。
var multiLevelTLDs = map[string]bool{
	"com.cn": true, "net.cn": true, "org.cn": true, "gov.cn": true, "edu.cn": true,
	"ac.cn": true, "com.hk": true, "org.hk": true, "com.tw": true, "co.jp": true, "co.uk": true,
}

// registeredDomain 从 host 提取注册域名(去 www + 处理多级后缀)。
func registeredDomain(host string) string {
	host = strings.ToLower(strings.TrimSpace(host))
	host = strings.TrimPrefix(host, "www.")
	if host == "" {
		return ""
	}
	parts := strings.Split(host, ".")
	if len(parts) <= 2 {
		return host
	}
	last2 := parts[len(parts)-2] + "." + parts[len(parts)-1]
	if multiLevelTLDs[last2] && len(parts) >= 3 {
		return parts[len(parts)-3] + "." + last2
	}
	return last2
}

// classifyCitation 解析一条信源链接 → (聚合键, 站点名, 注册域名, ok)。
// 特殊子站(baike.baidu.com 等)按 host 单独成桶;其余按注册域名聚合。
func classifyCitation(raw string) (key, site, regDom string, ok bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", "", "", false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" ||
		(!strings.EqualFold(u.Scheme, "http") && !strings.EqualFold(u.Scheme, "https")) {
		return "", "", "", false
	}
	host := strings.ToLower(u.Hostname())
	host = strings.TrimPrefix(host, "www.")
	if host == "" {
		return "", "", "", false
	}
	rd := registeredDomain(host)
	if s, found := citationHostSite[host]; found {
		return host, s, rd, true
	}
	if s, found := citationDomainSite[rd]; found {
		return rd, s, rd, true
	}
	return rd, rd, rd, true
}

// ── 取数 ──────────────────────────────────────────────────────────────────

type citationScanRow struct {
	Citations    []byte `gorm:"column:citations"`
	PlatformCode string `gorm:"column:platform_code"`
}

// fetchCitationRows 取真实信源原始行。taskID>0 = 任务级(done,不限 eval_kind,任务本身同质);
// taskID=0 = 租户级(对齐看板:done + unbranded 可见度轨)。
func (s *Service) fetchCitationRows(ctx context.Context, tenantID, taskID int64) []citationScanRow {
	q := s.repo.DB().WithContext(ctx).
		Table("metric_queries AS q").
		Select("q.citations, q.platform_code").
		// JSON_LENGTH(NULL) 为 NULL,NULL>0 为假,IS NOT NULL 守卫足以排除无信源行。
		Where("q.citations IS NOT NULL AND JSON_LENGTH(q.citations) > 0").
		// 引导结果的可点击引用只允许出现在快照凭证。信源洞察仍聚合自然结果，
		// 不能成为绕过快照页的第二套 guided 引用入口。
		Where("COALESCE(NULLIF(q.result_mode, ''), ?) <> ?", ResultModeNatural, ResultModeGuidedSnapshot)
	if taskID > 0 {
		q = q.Where("q.tenant_id = ? AND q.task_id = ? AND q.status = ?", tenantID, taskID, QueryStatusDone)
	} else {
		q = q.Where("q.tenant_id = ? AND q.status = ? AND q.eval_kind = ?", tenantID, QueryStatusDone, EvalKindUnbranded)
	}
	var rows []citationScanRow
	_ = q.Order("q.id DESC").Limit(5000).Scan(&rows).Error
	return rows
}

// tenantOwnedDomains 企业自有域名注册域集合(官网/绑定的自定义域名)→ 判 is_owned。
func (s *Service) tenantOwnedDomains(ctx context.Context, tenantID int64) map[string]bool {
	owned := map[string]bool{}
	var domains []string
	_ = s.repo.DB().WithContext(ctx).
		Table("sites").
		Where("tenant_id = ? AND custom_domain <> '' AND deleted_at IS NULL", tenantID).
		Pluck("custom_domain", &domains).Error
	for _, d := range domains {
		// 域名可能带协议/路径,统一提取 host 再取注册域。
		host := strings.ToLower(strings.TrimSpace(d))
		if host == "" {
			continue
		}
		if strings.Contains(host, "/") {
			if u, err := url.Parse(host); err == nil && u.Host != "" {
				host = u.Hostname()
			} else {
				host = strings.SplitN(host, "/", 2)[0]
			}
		}
		if rd := registeredDomain(host); rd != "" {
			owned[rd] = true
		}
	}
	return owned
}

// ── 聚合(纯函数,确定性) ──────────────────────────────────────────────────

type citationBucket struct {
	site      string
	count     int
	regDom    string
	isOwned   bool
	platforms map[string]bool
	samples   []AICitationLink
	sampleSet map[string]bool
}

// aggregateCitationIntel 把原始信源行聚合成 AICitationIntel(不含 summary/hints,由调用方补)。
// 注:与 aggregator.go 的 aggregateCitations(LLM 来源名词频)区分——本函数吃真实 {link,title}。
func aggregateCitationIntel(rows []citationScanRow, owned map[string]bool) AICitationIntel {
	buckets := map[string]*citationBucket{}
	total := 0
	for _, row := range rows {
		if len(row.Citations) == 0 {
			continue
		}
		var links []AICitationLink
		if json.Unmarshal(row.Citations, &links) != nil {
			continue
		}
		platName := aiPlatformDisplay(row.PlatformCode)
		for _, lk := range links {
			key, site, regDom, ok := classifyCitation(lk.Link)
			if !ok {
				continue
			}
			total++
			b := buckets[key]
			if b == nil {
				b = &citationBucket{
					site: site, regDom: regDom, isOwned: owned[regDom],
					platforms: map[string]bool{}, sampleSet: map[string]bool{},
				}
				buckets[key] = b
			}
			b.count++
			if platName != "" {
				b.platforms[platName] = true
			}
			// 样本:去重收前 3 条真实链接(标题缺失时用链接兜底)。
			if len(b.samples) < 3 && lk.Link != "" && !b.sampleSet[lk.Link] {
				b.sampleSet[lk.Link] = true
				title := strings.TrimSpace(lk.Title)
				if title == "" {
					title = lk.Link
				}
				b.samples = append(b.samples, AICitationLink{Title: title, Link: lk.Link})
			}
		}
	}

	intel := AICitationIntel{Domains: []AICitationDomain{}, Hints: []AICitationHint{}, Total: total, UpdatedAt: time.Now()}
	if total == 0 {
		return intel
	}

	ownedCount := 0
	arr := make([]AICitationDomain, 0, len(buckets))
	for key, b := range buckets {
		if b.isOwned {
			ownedCount += b.count
		}
		plats := make([]string, 0, len(b.platforms))
		for p := range b.platforms {
			plats = append(plats, p)
		}
		sort.Strings(plats)
		arr = append(arr, AICitationDomain{
			Domain:    key,
			SiteName:  b.site,
			Count:     b.count,
			Share:     round2(ratioOf(b.count, total)),
			IsOwned:   b.isOwned,
			Platforms: plats,
			Samples:   b.samples,
		})
	}
	// count 降序,同分按域名字典序(确定性,避免每次顺序抖动)。
	sort.SliceStable(arr, func(i, j int) bool {
		if arr[i].Count != arr[j].Count {
			return arr[i].Count > arr[j].Count
		}
		return arr[i].Domain < arr[j].Domain
	})
	if len(arr) > maxCitationDomains {
		arr = arr[:maxCitationDomains]
	}
	intel.Domains = arr
	intel.OwnedShare = round2(ratioOf(ownedCount, total))
	intel.ThirdShare = round2(ratioOf(total-ownedCount, total))
	return intel
}

// ── 行动提示 + 总结(确定性) ─────────────────────────────────────────────

// buildCitationHints 由域名榜派生可执行 GEO 建议(打通自媒体发文 / 建站 / 百科)。
func buildCitationHints(domains []AICitationDomain, ownedShare float64) []AICitationHint {
	hints := []AICitationHint{}
	if len(domains) == 0 {
		return hints
	}
	pct := func(v float64) string { return itoa(int(v*100+0.5)) + "%" }

	// 1) 榜单里排名最高的「可自媒体直发」站点 → 优先发文锚点。
	//    不只看榜首:若榜首是百科/官媒等不可直发渠道,而次席是知乎/公众号,仍应建议去后者发文。
	for i, d := range domains {
		if citationSelfmediaSites[d.SiteName] {
			adv := "较多"
			if i == 0 {
				adv = "最多"
			}
			hints = append(hints, AICitationHint{
				Text:   "「" + d.SiteName + "」被 AI 引用" + adv + "(占 " + pct(d.Share) + "),建议优先在该平台发布优质内容,提升被引用概率。",
				Action: "selfmedia",
			})
			break
		}
	}
	// 2) 百度百科被引但通常无法直发 → 词条建设。
	for _, d := range domains {
		if d.SiteName == "百度百科" {
			hints = append(hints, AICitationHint{
				Text:   "百度百科占信源 " + pct(d.Share) + ",建议补建/完善品牌百科词条,巩固权威信源。",
				Action: "knowledge",
			})
			break
		}
	}
	// 3) 第三方媒体较多 → 媒体广场投放。
	//    注:信源面板定位为「分析 AI 从哪儿取材」,不再引导客户「争自有官网引用」(用户反馈),故去掉建站提示。
	thirdMedia := 0
	for _, d := range domains {
		if !d.IsOwned && d.SiteName != "百度百科" {
			thirdMedia++
		}
	}
	if thirdMedia >= 2 {
		hints = append(hints, AICitationHint{
			Text:   "信源较分散,多来自第三方媒体,可通过媒体广场批量投放扩大被 AI 引用的覆盖面。",
			Action: "media_square",
		})
	}
	// 4) 兜底:确保至少给一条可执行方向。
	if len(hints) == 0 {
		hints = append(hints, AICitationHint{
			Text:   "AI 最常从「" + domains[0].SiteName + "」取材,建议在该渠道加强内容覆盖。",
			Action: "",
		})
	}
	if len(hints) > 4 {
		hints = hints[:4]
	}
	return hints
}

// deterministicCitationSummary 确定性一句话总结(LLM 不可用/失败时的兜底,永不白屏)。
func deterministicCitationSummary(intel AICitationIntel) string {
	if intel.Total == 0 || len(intel.Domains) == 0 {
		return ""
	}
	names := []string{}
	for i, d := range intel.Domains {
		if i >= 3 {
			break
		}
		names = append(names, d.SiteName)
	}
	return fmt.Sprintf("本轮 AI 联网搜索共捕获 %d 条引用来源,最常被引用的是%s,可据此判断在哪些渠道投放内容更易被 AI 引用。",
		intel.Total, strings.Join(names, "、"))
}

// llmCitationSummary 让轻量 LLM 给一句话总结(可选增强)。失败/超时/空 → 返回空,由调用方回落确定性模板。
// 输出绝不含模型/token;不硬编码品牌名(白标)。
func (s *Service) llmCitationSummary(ctx context.Context, intel AICitationIntel) string {
	if s.llm == nil || intel.Total == 0 || len(intel.Domains) == 0 {
		return ""
	}
	// 拼域名榜(名+占比),给 LLM 足够上下文又不泄露链接细节。
	var sb strings.Builder
	for i, d := range intel.Domains {
		if i >= 8 {
			break
		}
		sb.WriteString(fmt.Sprintf("- %s:%d 次(%.0f%%)\n", d.SiteName, d.Count, d.Share*100))
	}
	prompt := fmt.Sprintf(`下面是 AI 平台回答某行业问题时联网搜索引用来源的统计(共 %d 条引用):
%s
请用一句话(40 字以内)中文总结「AI 主要从哪些渠道/站点取材」,口吻面向企业市场负责人,用于指导内容投放决策。只输出这一句话,不要解释、不要 Markdown、不要提及模型或数据来源技术细节。`,
		intel.Total, sb.String())

	// 短超时:总结是锦上添花,绝不拖慢看板;失败回落确定性。
	cctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	resp, err := s.llm.Completion(cctx, domainllm.ChatReq{
		TenantID: 0, // 看板总结不绑租户额度;走系统默认 provider。
		Messages: []infrallm.Message{
			{Role: "system", Content: "你是 GEO 内容投放分析助手,只输出一句话中文总结,不要任何多余内容。"},
			{Role: "user", Content: prompt},
		},
		Temperature: 0.3,
		MaxTokens:   256,
	})
	if err != nil {
		s.log.Warn("citation intel LLM summary failed, fallback deterministic", zap.Error(err))
		return ""
	}
	out := strings.TrimSpace(extractContent(resp))
	out = strings.Trim(out, "`\"' \n\r\t")
	// 防御:个别模型仍可能回多行/超长,取首句并截断。
	if idx := strings.IndexAny(out, "\n\r"); idx > 0 {
		out = strings.TrimSpace(out[:idx])
	}
	if len([]rune(out)) > 80 {
		out = string([]rune(out)[:80])
	}
	return out
}

// ── 对外装配入口 ──────────────────────────────────────────────────────────

// buildDashboardCitationIntel 看板级信源洞察(租户聚合 + LLM 总结,随看板缓存)。
// 无真实信源 → 返回 nil(前端面板隐藏,空态诚实)。
func (s *Service) buildDashboardCitationIntel(ctx context.Context, tenantID int64) *AICitationIntel {
	rows := s.fetchCitationRows(ctx, tenantID, 0)
	if len(rows) == 0 {
		return nil
	}
	intel := aggregateCitationIntel(rows, s.tenantOwnedDomains(ctx, tenantID))
	if intel.Total == 0 {
		return nil
	}
	intel.Hints = buildCitationHints(intel.Domains, intel.OwnedShare)
	if sum := s.llmCitationSummary(ctx, intel); sum != "" {
		intel.Summary = sum
	} else {
		intel.Summary = deterministicCitationSummary(intel)
	}
	return &intel
}

// buildTaskCitationIntel 任务级信源洞察(只做确定性聚合 + 模板总结,不调 LLM,保证任务详情秒开)。
// 无真实信源 → 返回 nil。
func (s *Service) buildTaskCitationIntel(ctx context.Context, tenantID, taskID int64) *AICitationIntel {
	rows := s.fetchCitationRows(ctx, tenantID, taskID)
	if len(rows) == 0 {
		return nil
	}
	intel := aggregateCitationIntel(rows, s.tenantOwnedDomains(ctx, tenantID))
	if intel.Total == 0 {
		return nil
	}
	intel.Hints = buildCitationHints(intel.Domains, intel.OwnedShare)
	intel.Summary = deterministicCitationSummary(intel)
	return &intel
}
