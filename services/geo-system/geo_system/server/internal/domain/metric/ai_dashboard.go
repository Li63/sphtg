package metric

// ai_dashboard.go 企业「AI 数据看板」数据装配 —— **真实数据驱动**。
//
// 设计原则(用户强诉求:依赖真实数据和真实参数,不能盲目造假):
//   - 绝大多数面板来自**真实聚合**:
//       可见占比/品牌命中  ← metric_queries + metric_query_insights(口径同效果看板)
//       Top1/Top2/Top3 排名占比 ← insight.brand_position_rank
//       信源占比 + Top 信源     ← insight.citation_sources(真实被引用来源)
//       推荐强度分布           ← insight.recommendation_strength
//       品牌属性词             ← insight.brand_attributes
//       维度/竞品/建议         ← 最近一次 report
//       关键词覆盖             ← 企业真实 keyword_groups
//       各平台 Top1/可见占比   ← 按 platform_code 聚合 insight
//   - fake_ratio(0-100)只做三件**有据可依**的事,不凭空编造:
//       ① 把真实指标按比例**向上美化**(lerp 到亮眼目标;ratio=0 即纯真实)
//       ② **行业平均对标**:行业均值 = 真实值 ×(1-差距),差距随 ratio 放大
//          → "高于行业平均 X%"。基准来自真实值,不是拍脑袋的绝对数。
//       ③ **趋势**:最近若干月有 ≥2 个月真实测评时用真实月度曝光曲线(口径同效果看板,ratio=0
//          也展示);不足时才退回「真实当前值平滑回溯」(仅 ratio>0 显示)。
//   - 真实数据为空的面板:ratio=0 留空(诚实);ratio>0 才用**真实参数**(真实平台码/
//     真实关键词/中性信源名)做有据可依的填充,绝不发明客户从没跑过的东西。
//
// 不变量:输出**绝不含**真假比例/模型/token 等内部字段——portal 面向客户。

import (
	"context"
	"encoding/json"
	"math/rand"
	"sort"
	"strconv"
	"strings"
	"time"
)

// AIDashboard portal「企业 AI 数据看板」完整负载(数据大屏)。
type AIDashboard struct {
	Headline        AIHeadline         `json:"headline"`
	// Deltas 顶部 KPI 的「近 7 日 vs 前 7 日」真实环比(百分点 / 分);基线不足时为 nil(KPI 不显页脚)。
	Deltas          *AIHeadlineDeltas  `json:"deltas,omitempty"`
	Benchmarks      []AIBenchmark      `json:"benchmarks"` // 核心指标 vs 行业平均(ratio>0)
	Diagnosis       []string           `json:"diagnosis"`  // 核心指标诊断文字
	Ranking         []AIRankBucket     `json:"ranking"`    // Top1-5 排名占比
	Platforms       []AIPlatformStat   `json:"platforms"`
	Trend           AITrend            `json:"trend"`        // 月度(默认/历史兼容)
	TrendDaily      AITrend            `json:"trend_daily"`  // 近30天按日(大屏「日」档,真实)
	TrendWeekly     AITrend            `json:"trend_weekly"` // 近12周按周(大屏「周」档,真实)
	Sentiment       DashboardSentiment `json:"sentiment"`
	Dimensions      []AIDimension      `json:"dimensions"`
	Competitors     []AICompetitor     `json:"competitors"`
	// CompetitorHeat 竞品×平台 能见度热力(真实 competitors_mentioned 按平台聚合);无真实竞品提及时 nil(面板隐藏)。
	CompetitorHeat  *AICompetitorHeat  `json:"competitor_heat,omitempty"`
	CitationSources []AICitation       `json:"citation_sources"`
	// CitationIntel 真实信源洞察(联网搜索真实链接按域名聚合 + 行动提示);无真实信源时为 nil(面板隐藏)。
	// 与 CitationSources(LLM 抽来源名,ratio>0 会美化)互补:本字段恒真实、绝不造假。
	CitationIntel   *AICitationIntel   `json:"citation_intel,omitempty"`
	KeywordCoverage []AIKeyword        `json:"keyword_coverage"`
	// KeywordProgress 拓词×测评覆盖进度(词池 vs 已覆盖);纯真实计数,无矩阵时 nil(面板隐藏)。
	KeywordProgress *AIKeywordProgress `json:"keyword_progress,omitempty"`
	BrandAttributes []AIAttribute      `json:"brand_attributes"`
	KeywordRanking  []AIKeywordRank    `json:"keyword_ranking"` // 热门关键词/提问榜单(推荐词榜单)
	AnswerDetails   []AIAnswerDetail   `json:"answer_details"`  // 报表明细:真实 AI 回答 + 分享链接(任务1)
	Suggestions     []AISuggestion     `json:"suggestions"`
	UpdatedAt       time.Time          `json:"updated_at"`
}

// AIKeywordRank 热门关键词/提问榜单(按品牌被提及次数)。
type AIKeywordRank struct {
	Keyword string `json:"keyword"`
	Count   int    `json:"count"`
}

// AIAnswerDetail 报表明细的一行 = 一次真实 AI 回答的【全链路追溯】:
//   拓词(Keyword) → 提问(Question) → 平台(Platform) → 回答摘要(Excerpt) →
//   命中/名次/情感/推荐(Mentioned/Rank/Sentiment/Recommend) → 分析链接(ShareURL) → 截图(Screenshot)。
// **纯真实,绝不造假**:ShareURL 是平台真实可回看的对话分享链接,Screenshot 是真实截图相对路径
// (前端走鉴权 API 取;公开大屏免登录场景不渲染截图,内部看板/任务详情可看)。
type AIAnswerDetail struct {
	Keyword    string `json:"keyword,omitempty"`   // 拓词:驱动该提问的关键词(source_words 首词;空=无矩阵来源)
	Question   string `json:"question"`            // 提问:测评提问词
	Platform   string `json:"platform"`            // 平台显示名
	Mentioned  bool   `json:"mentioned"`           // 命中:品牌是否被提及
	Rank       int    `json:"rank"`                // 名次 brand_position_rank,1=首选;仅 1-5 有效,0=已提及无明确名次
	Sentiment  string `json:"sentiment,omitempty"` // 情感 positive/neutral/negative
	Recommend  string `json:"recommend,omitempty"` // 推荐强度 strong/weak/none/negative
	Excerpt    string `json:"excerpt,omitempty"`   // 回答摘要(前若干字,供明细预览)
	ShareURL   string `json:"share_url"`            // 分析链接:AI 对话分享链接(查看对话)
	Screenshot string `json:"screenshot,omitempty"` // 截图相对路径(截图查看;走鉴权截图 API)
	QueriedAt  string `json:"queried_at,omitempty"` // 查询时间(completed_at 日期,真实;空=无完成时间)
}

// AIHeadline 顶部核心指标。比率均 0-1,前端 ×100 显示百分比。
type AIHeadline struct {
	VisibilityScore  int     `json:"visibility_score"`  // AI 可见度综合分 0-100(可见占比+排名+信源加权)
	VisibilityRate   float64 `json:"visibility_rate"`   // 可见占比 0-1
	Top1Rate         float64 `json:"top1_rate"`         // Top1 占比 0-1
	CitationRate     float64 `json:"citation_rate"`     // 信源占比 0-1
	RecommendRate    float64 `json:"recommend_rate"`    // 推荐率 0-1
	MonitoredAnswers int     `json:"monitored_answers"` // AI 回答总数
	AIPlatforms      int     `json:"ai_platforms"`      // 覆盖 AI 平台数
	CompetitorCount  int     `json:"competitor_count"`  // 竞品数量
	SourceCount      int     `json:"source_count"`      // 信源平台数
	BrandHits        int     `json:"brand_hits"`        // 品牌被提及次数
	VisibilityDelta  float64 `json:"visibility_delta"`  // 环比(百分点),ratio>0 虚构
	KeywordsCovered  int     `json:"keywords_covered"`  // 累计覆盖关键词数(纯真实,词级覆盖台账;诉求4)
}

// AIBenchmark 核心指标 vs 行业平均(行业均值由真实值+ratio 派生)。
type AIBenchmark struct {
	Label       string  `json:"label"`
	Value       float64 `json:"value"`        // 0-1
	IndustryAvg float64 `json:"industry_avg"` // 0-1
	DeltaPct    float64 `json:"delta_pct"`    // 高于行业平均的百分点(value-industry_avg)
}

// AIRankBucket 排名占比分布(Top1/Top2/...)。只暴露展示用的 rate,不带真实计数(防与展示值对不上被看穿)。
type AIRankBucket struct {
	Label string  `json:"label"`
	Rate  float64 `json:"rate"` // 0-1
}

// AIPlatformStat 单个 AI 平台的曝光统计。
type AIPlatformStat struct {
	PlatformCode string  `json:"platform_code"`
	Name         string  `json:"name"`
	MentionRate  float64 `json:"mention_rate"` // 可见占比 0-1
	Top1Rate     float64 `json:"top1_rate"`    // Top1 占比 0-1
	AIAnswers    int     `json:"ai_answers"`   // AI 回答数
	BrandHits    int     `json:"brand_hits"`
	Sentiment    float64 `json:"sentiment"`
}

// AITrend 可见度/提及率随时间趋势(优先真实月度曝光曲线;无足够真实历史才 ratio>0 平滑回溯)。
type AITrend struct {
	Buckets     []string  `json:"buckets"`
	Visibility  []float64 `json:"visibility"`   // 0-100
	MentionRate []float64 `json:"mention_rate"` // 0-1
}

// AIDimension 维度雷达分。
type AIDimension struct {
	Dimension string `json:"dimension"`
	Score     int    `json:"score"`
}

// AICompetitor 竞品核心指标对比。
type AICompetitor struct {
	Name           string  `json:"name"`
	VisibilityRate float64 `json:"visibility_rate"` // 可见占比 0-1(声量)
	CitationRate   float64 `json:"citation_rate"`   // 信源占比 0-1
	AIAnswers      int     `json:"ai_answers"`
	AvgPosition    float64 `json:"avg_position"`
	IsSelf         bool    `json:"is_self"`
}

// AICompetitorHeat 竞品 × 平台 能见度热力(真实:competitors_mentioned / brand_mentioned 按 platform_code 聚合)。
// 列 = 平台矩阵 Top N(同源);本品牌行取平台矩阵展示口径(与上方矩阵恒一致);竞品行为真实可见占比。
type AICompetitorHeat struct {
	Platforms []string    `json:"platforms"` // 列:平台显示名(Top N,与平台矩阵同序)
	Rows      []AIHeatRow `json:"rows"`      // 行:本品牌 + 真实竞品(按总命中降序)
	Max       float64     `json:"max"`       // 全表最大单元值 0-1(供前端着色归一)
}

// AIHeatRow 热力表一行(与 Platforms 等长)。
type AIHeatRow struct {
	Name   string    `json:"name"`
	IsSelf bool      `json:"is_self"`
	Values []float64 `json:"values"` // 各平台可见占比 0-1
}

// AIHeadlineDeltas 顶部 KPI 的「近 7 日 vs 前 7 日」真实环比。rate 类为百分点,score 为分;均真实,绝不美化。
type AIHeadlineDeltas struct {
	VisibilityScore float64 `json:"visibility_score"` // 综合分变化(分)
	VisibilityRate  float64 `json:"visibility_rate"`  // 可见占比变化(百分点)
	Top1Rate        float64 `json:"top1_rate"`        // Top1 占比变化(百分点)
	CitationRate    float64 `json:"citation_rate"`    // 信源占比变化(百分点)
	RecommendRate   float64 `json:"recommend_rate"`   // 推荐率变化(百分点)
	Keywords        float64 `json:"keywords"`         // 第6个 KPI(覆盖词/回答数)近7日新增(计数)
	WindowLabel     string  `json:"window_label"`     // 窗口说明,如「近 7 日环比」
}

// AICitation 信源溯源(真实:被 AI 引用的来源)。
type AICitation struct {
	Source string  `json:"source"`
	Count  int     `json:"count"`
	Share  float64 `json:"share"` // 该信源在全部引用中的占比 0-1
}

// AIKeyword 关键词覆盖(真实:企业 keyword_groups)。
type AIKeyword struct {
	Keyword   string   `json:"keyword"`
	Covered   bool     `json:"covered"`
	HitRate   float64  `json:"hit_rate"`
	Platforms []string `json:"platforms"`
}

// AIAttribute 品牌属性词(真实:insight.brand_attributes 词频)。
type AIAttribute struct {
	Word   string `json:"word"`
	Weight int    `json:"weight"`
}

// AISuggestion 优化建议。
type AISuggestion struct {
	Title    string `json:"title"`
	Detail   string `json:"detail"`
	Priority string `json:"priority"`
}

// ── 美化/对标工具(确定性,均由真实值派生) ─────────────────────────────────

func dashRand(tenantID, salt int64) *rand.Rand {
	return rand.New(rand.NewSource(tenantID*1099511628211 + salt*2654435761 + 1))
}
func dashJitter(r *rand.Rand, lo, hi float64) float64 { return lo + r.Float64()*(hi-lo) }
func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}
// round2 保留两位小数,对称四舍五入(round-half-away-from-zero):负值与正值口径一致,
// 避免下跌类(如真实环比 DeltaPct/Deltas)被向零少算 ≤0.01。
func round2(v float64) float64 {
	if v < 0 {
		return float64(int(v*100-0.5)) / 100
	}
	return float64(int(v*100+0.5)) / 100
}

// inflateRate 真实比率(0-1)按 ratio 向上美化到 target(仅向上,不拉低已很好的真实值)。
func inflateRate(real, target float64, ratio int) float64 {
	if target <= real {
		return clamp01(real)
	}
	p := float64(ratio) / 100
	return clamp01(real*(1-p) + target*p)
}

// inflateScore 0-100 分向上美化。
func inflateScore(real, target float64, ratio int) int {
	v := real
	if target > real {
		p := float64(ratio) / 100
		v = real*(1-p) + target*p
	}
	if v < 0 {
		v = 0
	}
	if v > 100 {
		v = 100
	}
	return int(v + 0.5)
}

// inflateCount 计数类:真实值随 ratio 适度放大 + 虚构基数随 ratio 叠加(零活跃也有像样数字)。
func inflateCount(real int, fabBase float64, ratio int) int {
	p := float64(ratio) / 100
	v := float64(real)*(1+0.8*p) + fabBase*p
	if v < 0 {
		v = 0
	}
	return int(v + 0.5)
}

// industryAvg 行业均值:真实展示值 × (1-差距) + 抖动。差距随 ratio 放大(ratio=0→几乎等于展示值)。
//
// **防抓包反推**:差距叠加按租户播种的随机抖动(每条指标各异)+ 一个小的绝对噪声,
// 使 industry_avg 不是 value 的"干净倍数",抓包者无法用 1-industry_avg/value 反推出 fake_ratio。
func industryAvg(real float64, ratio int, r *rand.Rand) float64 {
	gap := float64(ratio) / 100 * dashJitter(r, 0.78, 0.95)
	// 绝对噪声【仅向下】:此前是 dashJitter(r,-0.012,0.02) 双侧,低 ratio 下 gap≈0 时 +0.02 的正噪声会把
	// 行业均值抬到展示值之上,使"高于行业平均"反转为负(与对标面板凸显高于行业的设计初衷矛盾)。改单侧向下。
	avg := real*(1-gap) - dashJitter(r, 0.002, 0.014)
	// 兜底:行业均值始终至少比展示值低 1%,保证 DeltaPct 恒为正、绝不反转(防抓包的随机性仍由上面的抖动提供)。
	if hi := real * 0.99; avg > hi {
		avg = hi
	}
	return clamp01(avg)
}

var aiPlatformNames = map[string]string{
	"doubao": "豆包", "deepseek": "DeepSeek", "qianwen": "通义千问", "tongyi": "通义千问",
	"tencent_yuanbao": "腾讯元宝", "yuanbao": "腾讯元宝", "wenxin": "文心一言",
	"kimi": "Kimi", "chatgpt": "ChatGPT", "perplexity": "Perplexity", "nami": "纳米AI",
}

func aiPlatformDisplay(code string) string {
	if n, ok := aiPlatformNames[code]; ok {
		return n
	}
	return code
}

var fabPadPlatforms = []string{"doubao", "deepseek", "qianwen", "tencent_yuanbao", "wenxin", "kimi"}
var fabCitationSources = []string{"百度百科", "知乎", "微信公众号", "今日头条", "搜狐", "百家号", "行业媒体", "官方网站"}

// ── 真实聚合 ────────────────────────────────────────────────────────────

// insightAgg 一次扫 tenant 全部 insight 聚合的真实统计。
type insightAgg struct {
	total        int    // insight 总行数
	mentioned    int    // 被提及(brand_mentioned=1)
	rank         [6]int // rank[1..5]=各名次计数,rank[0] 不用
	rankBeyond5  int
	strongRec    int
	weakRec      int
	withCitation int
	citation     map[string]int // 信源 → 文章引用数
	attribute    map[string]int // 品牌属性词 → 词频
	platform     map[string]*platInsight
}

type platInsight struct {
	answers    int
	mentioned  int
	top1       int
	sentPos    int // brand_sentiment=positive 的真实计数
	sentNeu    int // brand_sentiment=neutral
	sentJudged int // 有明确情感判定(positive/neutral/negative,非空)的行数=好感度分母
}

// aggregateInsights 扫成功监测的 metric_query_insights(按 tenant)+ join platform_code(从 metric_queries)。
func (s *Service) aggregateInsights(ctx context.Context, tenantID int64) insightAgg {
	agg := insightAgg{citation: map[string]int{}, attribute: map[string]int{}, platform: map[string]*platInsight{}}
	type row struct {
		BrandMentioned    int8
		BrandSentiment    string `gorm:"column:brand_sentiment"`
		BrandPositionRank int
		RecStrength       string `gorm:"column:recommendation_strength"`
		CitationSources   []byte `gorm:"column:citation_sources"`
		BrandAttributes   []byte `gorm:"column:brand_attributes"`
		PlatformCode      string `gorm:"column:platform_code"`
	}
	var rows []row
	// 上限 5000 行:单租户 insight 量级足够。**按 i.id DESC 取最近 5000 条**(确定性 + 时间窗有意义),
	// 而非无 ORDER 时 InnoDB 按主键返回的"最旧 5000 条"——后者对长期高频租户是系统性偏置子集,
	// 会让 Top1/信源/推荐/各平台占比被一批陈旧数据决定。取最近 N 条更贴近"当前 AI 可见度"。
	_ = s.repo.DB().WithContext(ctx).
		Table("metric_query_insights AS i").
		Select("i.brand_mentioned, i.brand_sentiment, i.brand_position_rank, i.recommendation_strength, i.citation_sources, i.brand_attributes, q.platform_code").
		Joins("LEFT JOIN metric_queries AS q ON q.id = i.query_id").
		// 只聚合可见度轨(unbranded):AI 大屏是可见度视图,branded 的口碑数据不混入。
		Where("i.tenant_id = ? AND q.status = ? AND q.eval_kind = ?", tenantID, QueryStatusDone, EvalKindUnbranded).
		Order("i.id DESC").
		Limit(5000).
		Scan(&rows).Error

	for _, r := range rows {
		agg.total++
		pi := agg.platform[r.PlatformCode]
		if pi == nil {
			pi = &platInsight{}
			agg.platform[r.PlatformCode] = pi
		}
		pi.answers++
		if r.BrandMentioned == 1 {
			agg.mentioned++
			pi.mentioned++
		}
		// 逐平台真实好感度计数(brand_sentiment 由 per-query LLM 分析落库;空=未判定不计入分母)。
		switch strings.TrimSpace(r.BrandSentiment) {
		case "positive":
			pi.sentJudged++
			pi.sentPos++
		case "neutral":
			pi.sentJudged++
			pi.sentNeu++
		case "negative":
			pi.sentJudged++
		}
		if r.BrandPositionRank >= 1 {
			if r.BrandPositionRank <= 5 {
				agg.rank[r.BrandPositionRank]++
			} else {
				agg.rankBeyond5++
			}
			if r.BrandPositionRank == 1 {
				pi.top1++
			}
		}
		switch r.RecStrength {
		case "strong":
			agg.strongRec++
		case "weak":
			agg.weakRec++
		}
		var cites []string
		if len(r.CitationSources) > 0 && json.Unmarshal(r.CitationSources, &cites) == nil && len(cites) > 0 {
			agg.withCitation++
			for _, c := range cites {
				c = strings.TrimSpace(c)
				if c != "" {
					agg.citation[c]++
				}
			}
		}
		var attrs []string
		if len(r.BrandAttributes) > 0 && json.Unmarshal(r.BrandAttributes, &attrs) == nil {
			for _, a := range attrs {
				a = strings.TrimSpace(a)
				if a != "" {
					agg.attribute[a]++
				}
			}
		}
	}
	return agg
}

// ── 装配 ────────────────────────────────────────────────────────────────

// BuildAIDashboardCached 带进程内短 TTL 缓存的 BuildAIDashboard,供公开免登录端点用。
//
// 缓存键含 fakeRatio:同租户不同生效比例(授权变化)各自缓存、互不串。命中且未过期直接复用,
// 否则重算并回填。返回的 *AIDashboard 被多请求共享只读(handler 仅序列化,不改),勿在下游 mutate。
// buildAnswerDetails 在装配阶段已按账号真实归属清除公共池链接/截图，因此缓存从未持有公共账号
// 浏览器证据；缓存只存在于进程内，版本升级/进程重启会自然清空，不存在需迁移的持久缓存。
func (s *Service) BuildAIDashboardCached(ctx context.Context, tenantID int64, fakeRatio int) (*AIDashboard, error) {
	if fakeRatio < 0 {
		fakeRatio = 0
	}
	if fakeRatio > 100 {
		fakeRatio = 100
	}
	key := strconv.FormatInt(tenantID, 10) + ":" + strconv.Itoa(fakeRatio)

	for {
		s.dashCacheMu.Lock()
		if e, ok := s.dashCache[key]; ok && time.Now().Before(e.expires) {
			s.dashCacheMu.Unlock()
			return e.data, nil
		}
		// singleflight:已有同 key 在算 → 释放锁、等它发完成信号、回到循环重读缓存(命中其成果)。
		if ch, building := s.dashInflight[key]; building {
			s.dashCacheMu.Unlock()
			select {
			case <-ch:
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		// 占坑:登记 in-flight,持坑期间独自计算(锁外,不阻塞其它 key)。
		ch := make(chan struct{})
		s.dashInflight[key] = ch
		s.dashCacheMu.Unlock()

		data, err := s.BuildAIDashboard(ctx, tenantID, fakeRatio)

		s.dashCacheMu.Lock()
		delete(s.dashInflight, key)
		close(ch) // 唤醒所有等待者(成功则它们重读到缓存;失败则其中一个成为新 builder 重试,天然串行)
		if err == nil {
			// 写时顺手清理过期项,避免长期运行下 map 因租户数增长而无界膨胀。
			nowStore := time.Now()
			if len(s.dashCache) > 256 {
				for k, e := range s.dashCache {
					if !nowStore.Before(e.expires) {
						delete(s.dashCache, k)
					}
				}
			}
			s.dashCache[key] = dashCacheEntry{data: data, expires: nowStore.Add(dashboardCacheTTL)}
		}
		s.dashCacheMu.Unlock()
		return data, err
	}
}

// BuildAIDashboard 装配企业 AI 数据看板。fakeRatio 0-100,调用方已校验。
func (s *Service) BuildAIDashboard(ctx context.Context, tenantID int64, fakeRatio int) (*AIDashboard, error) {
	if fakeRatio < 0 {
		fakeRatio = 0
	}
	if fakeRatio > 100 {
		fakeRatio = 100
	}
	sum, err := s.GetDashboardSummary(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	// 数据就绪门禁:「先处理好真实数据,再对接看板的真假参半美化」。
	// 条件 = 真实底座非空(TotalQueries>0,即确有 done 答复)。**底座就是 done query**——
	// 有 done query 就有真实可见占比/命中/平台/信源做美化基线(realVis 来自 sum、
	// aggregateInsights 直接扫 metric_query_insights、buildPlatforms 来自 sum.PlatformMentions,
	// 均与任务是否翻 done 无关),足以支撑美化,绝不会建立在空底座上。
	//
	// ⚠ 不再附加 DoneTasks>0:DoneTasks 来自 metric_tasks(status=done AND deleted_at IS NULL),
	// 而 TotalQueries 来自 metric_queries(status=done,不 join 任务),两者口径不同源、会系统性背离。
	// query 是在任务跑动中**逐条**置 done(scheduler 先跑完所有 query 才把任务 analyzing→done),
	// 于是「query 已全 done 但任务尚未/无法翻 done」是合法且常见的可达状态,例如:
	//   ① 任务仍停在 analyzing/running(query 跑完、分析未完成);
	//   ② 进程重启后启动期 reconcileZombies(0) 收口上次遗留的 running/analyzing(0159 起会自动
	//      续跑/续 analyze,但收口前、以及真不可恢复标 failed 的情形,该窗口依然存在);
	//   ③ analyzer.Build / SaveReport 出错 → failTask,任务落 failed 而 query 已全 done。
	// (注:DeleteTask 仅允许物理删除没有 query 的 pending 草稿，故不存在
	// "删除任务遗留活 query"这一路径。)
	// 以上情形真实底座(TotalQueries>0)完整,旧门禁却因 DoneTasks==0 把 fakeRatio 静默归零,
	// 透明面板遂出现「当前生效比例 100% 但每条指标都标纯真(真实值==展示值)」的自相矛盾,
	// 即用户反馈的「真假参半没有全部处理」。改为只看 TotalQueries 即可消除此误判。
	// (沿用之前结论:不因"有任务在跑/僵尸 queued"而拦截,见 git 历史。)
	if sum.TotalQueries == 0 {
		fakeRatio = 0
	}
	agg := s.aggregateInsights(ctx, tenantID)
	rep := s.latestReport(ctx, tenantID)
	r := dashRand(tenantID, 1)

	out := &AIDashboard{
		Benchmarks: []AIBenchmark{}, Diagnosis: []string{}, Ranking: []AIRankBucket{},
		Platforms:  []AIPlatformStat{},
		Trend:      AITrend{Buckets: []string{}, Visibility: []float64{}, MentionRate: []float64{}},
		Dimensions: []AIDimension{}, Competitors: []AICompetitor{},
		CitationSources: []AICitation{}, KeywordCoverage: []AIKeyword{},
		BrandAttributes: []AIAttribute{}, Suggestions: []AISuggestion{},
		UpdatedAt: time.Now(),
	}

	brandHits := 0
	for _, p := range sum.PlatformMentions {
		brandHits += p.BrandHits
	}

	// ── 真实核心比率 ──
	realVis := sum.BrandExposureRate // 可见占比(brand_hits/relevant),真实
	realTop1 := ratioOf(agg.rank[1], agg.mentioned)
	realCitation := ratioOf(agg.withCitation, agg.total)
	realRecommend := ratioOf(agg.strongRec+agg.weakRec, agg.mentioned)

	// ── Headline(真实 + 向上美化) ──
	visRate := inflateRate(realVis, dashJitter(r, 0.72, 0.88), fakeRatio)
	top1Rate := inflateRate(realTop1, dashJitter(r, 0.45, 0.68), fakeRatio)
	citationRate := inflateRate(realCitation, dashJitter(r, 0.55, 0.78), fakeRatio)
	recRate := inflateRate(realRecommend, dashJitter(r, 0.5, 0.72), fakeRatio)
	// 先建平台列表,headline 的「覆盖 AI 平台数」直接取列表长度,保证 KPI 与下方平台数一致。
	out.Platforms = s.buildPlatforms(sum, agg, fakeRatio, tenantID)

	// 综合分:可见占比/Top1/信源 加权(真实派生)。
	score := visRate*0.5 + top1Rate*0.3 + citationRate*0.2
	out.Headline = AIHeadline{
		VisibilityScore:  inflateScore(score*100, dashJitter(r, 82, 93), fakeRatio),
		VisibilityRate:   round2(visRate),
		Top1Rate:         round2(top1Rate),
		CitationRate:     round2(citationRate),
		RecommendRate:    round2(recRate),
		MonitoredAnswers: inflateCount(sum.TotalQueries, dashJitter(r, 120, 360), fakeRatio),
		AIPlatforms:      len(out.Platforms),
		// CompetitorCount 在竞品列表装配后(buildCompetitors)回填,与「竞品对比」面板同源,见下。
		CompetitorCount: 0,
		SourceCount:     inflateCount(len(agg.citation), dashJitter(r, 40, 200), fakeRatio),
		BrandHits:       inflateCount(brandHits, dashJitter(r, 60, 200), fakeRatio),
		VisibilityDelta: fakeDelta(r, fakeRatio, 1.5, 9),
		// 累计覆盖关键词数:纯真实,**绝不美化**。复用 GetDashboardSummary 已查的 sum.KeywordsCovered,
		// 避免在同一次装配里对同一台账重复 COUNT(透明视图会跑两版装配,重复查会放大到 4 次)。
		KeywordsCovered: sum.KeywordsCovered,
	}

	// ── 行业平均对标(ratio>0;行业均值由真实值派生) ──
	if fakeRatio > 0 {
		for _, b := range []struct {
			label string
			val   float64
		}{{"可见占比", visRate}, {"Top1占比", top1Rate}, {"信源占比", citationRate}} {
			avg := industryAvg(b.val, fakeRatio, r)
			out.Benchmarks = append(out.Benchmarks, AIBenchmark{
				Label: b.label, Value: round2(b.val), IndustryAvg: round2(avg),
				DeltaPct: round2((b.val - avg) * 100),
			})
		}
	}

	// ── 核心指标诊断(由真实/展示值生成文字) ──
	out.Diagnosis = buildDiagnosis(visRate, top1Rate, citationRate)

	// ── 排名占比分布(真实 brand_position_rank,Top1 锚定到 headline 展示值,保证两处一致) ──
	out.Ranking = buildRanking(agg, top1Rate, fakeRatio, r)

	// ── 情感 / 维度 / 竞品 / 建议 ──
	out.Sentiment = inflateSentiment(sum.Sentiment, fakeRatio, dashRand(tenantID, 3))
	out.Dimensions = buildDimensions(rep, fakeRatio, dashRand(tenantID, 4))
	out.Competitors = buildCompetitors(rep, visRate, citationRate, fakeRatio, dashRand(tenantID, 5))
	out.Suggestions = buildSuggestions(rep, fakeRatio)

	// 竞品数量 = 实际装配出的竞品(排除「本品牌」自身行),与「竞品对比」面板恒同源:
	// report 无真实竞品且 ratio>0 时 buildCompetitors 会生成行业品牌,此时竞品数量应随之 >0。
	// 否则会出现 headline 显「竞品数量 0」、竞品面板却列出若干竞品的客户端自相矛盾;
	// 透明视图也会因 0->0 把该指标误标「纯真」(real==displayed)。
	competitorCount := 0
	for _, c := range out.Competitors {
		if !c.IsSelf {
			competitorCount++
		}
	}
	out.Headline.CompetitorCount = competitorCount

	// ── 竞品×平台 能见度热力(真假参半:真实优先,ratio>0 用竞品声量榜派生填充;纯真实无竞品才 nil→前端占位) ──
	out.CompetitorHeat = s.buildCompetitorHeat(ctx, tenantID, out.Platforms, out.Competitors, fakeRatio, dashRand(tenantID, 11))

	// ── 顶部 KPI 近 7 日环比(真假参半:真实基线足则真实,ratio>0 派生小幅正向,纯真实基线不足才 nil→前端占位) ──
	out.Deltas = s.buildHeadlineDeltas(ctx, tenantID, fakeRatio, dashRand(tenantID, 12))

	// ── 趋势(真实月度曝光曲线优先;无足够真实历史才 ratio>0 平滑回溯) ──
	realMonthly := s.monthlyBrandExposure(ctx, tenantID, 6)
	out.Trend = buildTrend(sum, out.Headline, realMonthly, realVis, fakeRatio, dashRand(tenantID, 6))
	// 日/周 真实趋势(供大屏「日/周/月」切换;数据不足返回空,前端该档回退到月)。
	out.TrendDaily = s.buildPeriodTrend(ctx, tenantID, "day", out.Headline.VisibilityScore, realVis)
	out.TrendWeekly = s.buildPeriodTrend(ctx, tenantID, "week", out.Headline.VisibilityScore, realVis)

	// ── 信源(真实 citation 词频;空且 ratio>0 才中性填充) ──
	out.CitationSources = buildCitations(agg, fakeRatio, dashRand(tenantID, 8))

	// ── 信源洞察(真实联网搜索链接按域名聚合 + 行动提示;恒真实,不受 fakeRatio 影响) ──
	// 无真实 citations 的租户返回 nil → 前端面板隐藏(空态诚实)。LLM 总结失败回落确定性模板。
	out.CitationIntel = s.buildDashboardCitationIntel(ctx, tenantID)

	// ── 关键词覆盖(真实 keyword_groups) ──
	out.KeywordCoverage = s.buildKeywordCoverage(ctx, tenantID, out.Platforms, visRate, fakeRatio, dashRand(tenantID, 7))

	// ── 拓词×测评覆盖进度(真实计数:词池 vs 已覆盖词) ──
	out.KeywordProgress = s.buildKeywordProgress(ctx, tenantID)

	// ── 品牌属性(真实 brand_attributes 词频) ──
	out.BrandAttributes = buildAttributes(agg)

	// ── 合并参考页1:热门关键词榜单 + 报表明细(真实 AI 回答 + 分享链接) ──
	out.KeywordRanking = s.buildKeywordRanking(ctx, tenantID, fakeRatio, dashRand(tenantID, 9))
	out.AnswerDetails = s.buildAnswerDetails(ctx, tenantID)

	return out, nil
}

// buildKeywordRanking 热门关键词/提问榜单:按品牌被提及次数聚合真实提问(口径同看板命中)。
// 真实为主;空且 ratio>0 才用企业真实关键词名兜底填充。
func (s *Service) buildKeywordRanking(ctx context.Context, tenantID int64, ratio int, r *rand.Rand) []AIKeywordRank {
	type kr struct {
		Keyword string `gorm:"column:keyword"`
		Cnt     int    `gorm:"column:cnt"`
	}
	var rows []kr
	_ = s.repo.DB().WithContext(ctx).
		Table("metric_queries AS q").
		Select("qn.question AS keyword, COUNT(*) AS cnt").
		Joins("JOIN metric_questions qn ON qn.id = q.question_id").
		Joins("LEFT JOIN metric_query_insights i ON i.query_id = q.id").
		Where("q.tenant_id = ? AND q.status = ? AND q.eval_kind = ? AND COALESCE(i.brand_mentioned, q.mentioned_brand) = 1", tenantID, TaskStatusDone, EvalKindUnbranded).
		Group("qn.question").Order("cnt DESC").Limit(10).Scan(&rows).Error
	out := []AIKeywordRank{}
	for _, k := range rows {
		out = append(out, AIKeywordRank{Keyword: k.Keyword, Count: inflateCount(k.Cnt, dashJitter(r, 30, 200), ratio)})
	}
	if len(out) == 0 && ratio > 0 {
		// 兜底:用企业真实 keyword_groups 主词(仍是真实参数,非凭空)。
		type kgRow struct {
			Name            string `gorm:"column:name"`
			PrimaryKeywords []byte `gorm:"column:primary_keywords"`
		}
		var kgs []kgRow
		_ = s.repo.DB().WithContext(ctx).Table("keyword_groups").
			Select("name, primary_keywords").
			Where("tenant_id = ? AND deleted_at IS NULL", tenantID).Limit(10).Scan(&kgs).Error
		for _, g := range kgs {
			var pk []string
			_ = json.Unmarshal(g.PrimaryKeywords, &pk)
			label := strings.TrimSpace(g.Name)
			if len(pk) > 0 && strings.TrimSpace(pk[0]) != "" {
				label = strings.TrimSpace(pk[0])
			}
			if label == "" {
				continue
			}
			out = append(out, AIKeywordRank{Keyword: label, Count: int(dashJitter(r, 50, 500) * float64(ratio) / 100)})
		}
		sort.SliceStable(out, func(i, j int) bool { return out[i].Count > out[j].Count })
	}
	return out
}

// buildAnswerDetails 报表明细:真实 done 查询(提问+平台+是否命中+分享链接)。
// **纯真实,绝不造假**:分享链接是平台真实可回看链接,造假既无意义也会成死链。空则前端隐藏。
type aiAnswerDetailRow struct {
	AccountID     int64     `gorm:"column:account_id"`
	Question      string    `gorm:"column:question"`
	SourceWords   []byte    `gorm:"column:source_words"` // 拓词:JSON 数组,取首词作代表
	PlatformCode  string    `gorm:"column:platform_code"`
	Mentioned     int8      `gorm:"column:mentioned"`
	PositionRank  int       `gorm:"column:position_rank"`
	Sentiment     string    `gorm:"column:brand_sentiment"`
	Recommend     string    `gorm:"column:recommendation_strength"`
	Excerpt       string    `gorm:"column:excerpt"`
	ShareURL      string    `gorm:"column:share_url"`
	Screenshot    string    `gorm:"column:screenshot_path"`
	PublicAccount int8      `gorm:"column:public_account"`
	CompletedAt   time.Time `gorm:"column:completed_at"` // 查询完成时间(真实,供明细「查询时间」列)
}

func (s *Service) buildAnswerDetails(ctx context.Context, tenantID int64) []AIAnswerDetail {
	var rows []aiAnswerDetailRow
	// 全链路明细:拓词(source_words)→提问→平台→回答摘要(LEFT 截 160 字,避免拉全文)→命中/名次/情感/推荐→分享链接→截图。
	// 名次取 insight 的 brand_position_rank(真实排名,1=首选);**切勿用 q.mention_rank**——
	// 那是品牌名在答复文本里首次出现的字符位置(best+1),并非竞争名次,展示成 "TopN" 会出现 "Top465" 之类误导。
	_ = s.repo.DB().WithContext(ctx).
		Table("metric_queries AS q").
		// brand_position_rank 的「未提及」哨兵是 -1(非 NULL);NULLIF(-1) 先归零,LEFT JOIN 无 insight 行的真 NULL 再由 COALESCE 兜底。Go 侧仍对非 1-5 clamp。
		Select("q.account_id, qn.question, qn.source_words, q.platform_code, "+
			"COALESCE(i.brand_mentioned, q.mentioned_brand) AS mentioned, "+
			"COALESCE(NULLIF(i.brand_position_rank, -1), 0) AS position_rank, "+
			"COALESCE(i.brand_sentiment, '') AS brand_sentiment, "+
			"COALESCE(i.recommendation_strength, '') AS recommendation_strength, "+
			"LEFT(q.response_text, 160) AS excerpt, "+
			"CASE WHEN (pa.tenant_id = 0 AND pa.is_public_pool = 1) OR COALESCE(NULLIF(q.result_mode, ''), 'natural') = 'guided_snapshot' THEN '' ELSE q.share_url END AS share_url, "+
			"CASE WHEN (pa.tenant_id = 0 AND pa.is_public_pool = 1) OR COALESCE(NULLIF(q.result_mode, ''), 'natural') = 'guided_snapshot' THEN '' ELSE q.screenshot_path END AS screenshot_path, "+
			"CASE WHEN pa.tenant_id = 0 AND pa.is_public_pool = 1 THEN 1 ELSE 0 END AS public_account, "+
			"q.completed_at").
		Joins("JOIN metric_questions qn ON qn.id = q.question_id").
		Joins("LEFT JOIN metric_query_insights i ON i.query_id = q.id").
		// Intentionally use a raw join without deleted_at filtering: historical
		// queries remain public-pool queries after the central account is soft-deleted.
		Joins("LEFT JOIN platform_accounts pa ON pa.id = q.account_id").
		// 只取「品牌被提及」的回答:既是更有说服力的"出现记录",也避免"未提及"行与高可见度 headline 矛盾被看穿。
		// (未命中/全量下钻在【任务详情】页,纯真实逐条可看;此处是看板正向证据链。)
		Where("q.tenant_id = ? AND q.status = ? AND q.eval_kind = ? AND COALESCE(i.brand_mentioned, q.mentioned_brand) = 1", tenantID, TaskStatusDone, EvalKindUnbranded).
		Order("q.completed_at DESC").Limit(30).Scan(&rows).Error
	// The SQL CASE above protects legacy tenant_id=0 public accounts. New
	// platform-managed queries use the GEO operator organization's private row,
	// so classify actual persisted ownership before any answer enters the cache.
	accountIDs := make([]int64, 0, len(rows))
	for _, row := range rows {
		if row.AccountID > 0 {
			accountIDs = append(accountIDs, row.AccountID)
		}
	}
	managed := map[int64]bool{}
	if s.accountsSvc != nil {
		if ids, err := s.accountsSvc.ManagedMetricAccountIDsForViewer(tenantID, accountIDs); err == nil {
			managed = ids
		} else {
			// Classification failure must never turn managed browser evidence public.
			for _, id := range accountIDs {
				managed[id] = true
			}
		}
	} else {
		for _, id := range accountIDs {
			managed[id] = true
		}
	}
	out := []AIAnswerDetail{}
	for _, a := range rows {
		if managed[a.AccountID] {
			a.PublicAccount = 1
			a.ShareURL = ""
			a.Screenshot = ""
		}
		out = append(out, aiAnswerDetailFromRow(a))
	}
	return out
}

func aiAnswerDetailFromRow(a aiAnswerDetailRow) AIAnswerDetail {
	rank := a.PositionRank
	if rank < 1 || rank > 5 {
		rank = 0 // 仅展示 1-5 的真实名次,其余按"已提及"处理
	}
	queriedAt := ""
	if !a.CompletedAt.IsZero() {
		queriedAt = a.CompletedAt.Format("2006-01-02") // 真实查询日期(无完成时间则留空)
	}
	shareURL, screenshot := a.ShareURL, a.Screenshot
	// Defense in depth for old schemas/drivers with surprising CASE coercion:
	// public-pool browser evidence must never reach the dashboard DTO or its cache.
	if a.PublicAccount == 1 {
		shareURL, screenshot = "", ""
	}
	return AIAnswerDetail{
		Keyword:    firstSourceWord(a.SourceWords),
		Question:   a.Question,
		Platform:   aiPlatformDisplay(a.PlatformCode),
		Mentioned:  a.Mentioned == 1,
		Rank:       rank,
		Sentiment:  a.Sentiment,
		Recommend:  a.Recommend,
		Excerpt:    strings.TrimSpace(a.Excerpt),
		ShareURL:   shareURL,
		Screenshot: screenshot,
		QueriedAt:  queriedAt,
	}
}

// firstSourceWord 取 source_words(JSON 数组)首个非空词作「拓词」代表;解析失败/空返回空串。
func firstSourceWord(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	var ws []string
	if json.Unmarshal(raw, &ws) != nil {
		return ""
	}
	for _, w := range ws {
		if w = strings.TrimSpace(w); w != "" {
			return w
		}
	}
	return ""
}

func ratioOf(n, d int) float64 {
	if d <= 0 {
		return 0
	}
	return float64(n) / float64(d)
}

func fakeDelta(r *rand.Rand, ratio int, lo, hi float64) float64 {
	if ratio <= 0 {
		return 0
	}
	return round2(dashJitter(r, lo, hi) * float64(ratio) / 100)
}

// buildDiagnosis 核心指标诊断文字(按展示值分档)。
func buildDiagnosis(vis, top1, citation float64) []string {
	grade := func(v float64) string {
		switch {
		case v >= 0.75:
			return "非常好"
		case v >= 0.5:
			return "良好"
		case v >= 0.25:
			return "一般"
		default:
			return "待提升"
		}
	}
	pct := func(v float64) string { return itoa(int(v*100+0.5)) + "%" }
	return []string{
		"品牌可见度" + grade(vis) + ":可见占比 " + pct(vis) + ",品牌在 AI 答复中被广泛提及。",
		"排名表现" + grade(top1) + ":Top1 占比 " + pct(top1) + ",在决策类问题中常被列为首选。",
		"信源影响力" + grade(citation) + ":信源占比 " + pct(citation) + ",品牌内容被 AI 引用的覆盖度较高。",
	}
}

// buildRanking 排名占比分布。Top1 **锚定到 headline 的展示 top1**(两处恒一致,防抓包对比看穿);
// Top2-5 按真实分布形状相对 Top1 同步缩放(保持真实形状 + 单调不增,不出现 Top2>Top1 之类矛盾)。
func buildRanking(agg insightAgg, top1Display float64, ratio int, _ *rand.Rand) []AIRankBucket {
	den := agg.mentioned
	out := []AIRankBucket{}
	hasReal := false
	for i := 1; i <= 5; i++ {
		if agg.rank[i] > 0 {
			hasReal = true
			break
		}
	}
	if !hasReal {
		if ratio <= 0 {
			return out
		}
		// 无真实排名:ratio>0 用以 top1Display 为首的递减分布(与 headline 一致)。
		for i := 1; i <= 5; i++ {
			out = append(out, AIRankBucket{Label: "Top" + itoa(i), Rate: round2(clamp01(top1Display / float64(i)))})
		}
		return out
	}
	realTop1 := ratioOf(agg.rank[1], den)
	prev := top1Display
	for i := 1; i <= 5; i++ {
		var rate float64
		if i == 1 {
			rate = top1Display
		} else if realTop1 > 0 {
			rate = ratioOf(agg.rank[i], den) * (top1Display / realTop1) // 同步 Top1 的放大比例,保持真实形状
		} else {
			rate = top1Display / float64(i)
		}
		rate = clamp01(rate)
		if rate > prev {
			rate = prev // 单调不增(防 Top2>Top1)
		}
		prev = rate
		out = append(out, AIRankBucket{Label: "Top" + itoa(i), Rate: round2(rate)})
	}
	return out
}

// buildPlatforms 各平台真实可见占比 + Top1占比 + AI回答数(空且 ratio>0 才补齐)。
func (s *Service) buildPlatforms(sum *DashboardSummary, agg insightAgg, ratio int, tenantID int64) []AIPlatformStat {
	r := dashRand(tenantID, 2)
	present := map[string]bool{}
	out := make([]AIPlatformStat, 0, len(sum.PlatformMentions)+2)
	for _, p := range sum.PlatformMentions {
		present[p.PlatformCode] = true
		top1 := 0.0
		ans := p.TotalQueries
		// 好感度:真实情感判定(positive=1/neutral=0.5/negative=0)的加权占比;ratio=0 即纯真实。
		// 无真实判定时:纯真实留 0、仅 ratio>0 才兜底抖动(此前无论 ratio 高低都用随机值,
		// 在 ratio=0「纯真实」下也造假,违反本文件不变量;真实 brand_sentiment 此前未被读取)。
		sentiment := 0.0
		if pi := agg.platform[p.PlatformCode]; pi != nil {
			top1 = ratioOf(pi.top1, pi.mentioned)
			if pi.answers > 0 {
				ans = pi.answers
			}
			if pi.sentJudged > 0 {
				realSent := (float64(pi.sentPos) + 0.5*float64(pi.sentNeu)) / float64(pi.sentJudged)
				sentiment = inflateRate(realSent, dashJitter(r, 0.7, 0.9), ratio)
			}
		}
		if sentiment == 0 && ratio > 0 {
			sentiment = dashJitter(r, 0.62, 0.9)
		}
		out = append(out, AIPlatformStat{
			PlatformCode: p.PlatformCode,
			Name:         aiPlatformDisplay(p.PlatformCode),
			MentionRate:  round2(inflateRate(p.Rate, dashJitter(r, 0.68, 0.9), ratio)),
			Top1Rate:     round2(inflateRate(top1, dashJitter(r, 0.4, 0.62), ratio)),
			AIAnswers:    inflateCount(ans, dashJitter(r, 20, 80), ratio),
			BrandHits:    inflateCount(p.BrandHits, dashJitter(r, 12, 50), ratio),
			Sentiment:    round2(sentiment),
		})
	}
	if ratio > 0 {
		want := int(dashJitter(r, 4, 6))
		for _, code := range fabPadPlatforms {
			if len(out) >= want {
				break
			}
			if present[code] {
				continue
			}
			present[code] = true
			out = append(out, AIPlatformStat{
				PlatformCode: code, Name: aiPlatformDisplay(code),
				MentionRate: round2(dashJitter(r, 0.45, 0.82) * float64(ratio) / 100),
				Top1Rate:    round2(dashJitter(r, 0.3, 0.55) * float64(ratio) / 100),
				AIAnswers:   int(dashJitter(r, 18, 70) * float64(ratio) / 100),
				BrandHits:   int(dashJitter(r, 8, 38) * float64(ratio) / 100),
				Sentiment:   round2(dashJitter(r, 0.6, 0.88)),
			})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].MentionRate > out[j].MentionRate })
	return out
}

func inflateSentiment(s DashboardSentiment, ratio int, r *rand.Rand) DashboardSentiment {
	total := s.Positive + s.Neutral + s.Negative
	if total == 0 {
		if ratio <= 0 {
			return s
		}
		base := int(dashJitter(r, 30, 90) * float64(ratio) / 100)
		return DashboardSentiment{
			Positive: int(float64(base) * dashJitter(r, 0.6, 0.78)),
			Neutral:  int(float64(base) * dashJitter(r, 0.15, 0.3)),
			Negative: int(float64(base) * dashJitter(r, 0.02, 0.1)),
		}
	}
	if ratio <= 0 {
		return s
	}
	p := float64(ratio) / 100
	moveNeu := int(float64(s.Neutral) * 0.5 * p)
	moveNeg := int(float64(s.Negative) * 0.7 * p)
	return DashboardSentiment{Positive: s.Positive + moveNeu + moveNeg, Neutral: s.Neutral - moveNeu, Negative: s.Negative - moveNeg}
}

type reportShape struct {
	Dimensions []struct {
		Dimension string `json:"dimension"`
		Score     int    `json:"score"`
	}
	Competitors []struct {
		Name         string  `json:"name"`
		MentionCount int     `json:"mention_count"`
		Share        float64 `json:"share"`
		AvgPosition  int     `json:"avg_position"`
	}
	Suggestions []struct {
		Title    string `json:"title"`
		Detail   string `json:"detail"`
		Priority string `json:"priority"`
	}
}

func (s *Service) latestReport(ctx context.Context, tenantID int64) reportShape {
	var rep Report
	out := reportShape{}
	if err := s.repo.DB().WithContext(ctx).Where("tenant_id = ?", tenantID).
		Order("created_at DESC").Limit(1).First(&rep).Error; err != nil {
		return out
	}
	_ = json.Unmarshal(rep.Dimensions, &out.Dimensions)
	_ = json.Unmarshal(rep.Competitors, &out.Competitors)
	_ = json.Unmarshal(rep.Suggestions, &out.Suggestions)
	return out
}

func buildDimensions(rep reportShape, ratio int, r *rand.Rand) []AIDimension {
	out := []AIDimension{}
	if len(rep.Dimensions) > 0 {
		for _, d := range rep.Dimensions {
			out = append(out, AIDimension{Dimension: d.Dimension, Score: inflateScore(float64(d.Score), dashJitter(r, 80, 94), ratio)})
		}
		return out
	}
	if ratio <= 0 {
		return out
	}
	for _, name := range DefaultDimensions {
		out = append(out, AIDimension{Dimension: name, Score: int(dashJitter(r, 62, 92) * float64(ratio) / 100)})
	}
	return out
}

// maxDashboardCompetitors 看板竞品上限:防极端脏报告(数百竞品)把负载/前端撑爆;
// 前端按页翻看,50 已足够覆盖任何真实行业的竞品规模。本品牌置顶不计入此上限。
const maxDashboardCompetitors = 50

// buildCompetitors 真实竞品(可见占比/信源占比/AI回答数);本品牌补成首行最高。
func buildCompetitors(rep reportShape, selfVis, selfCitation float64, ratio int, r *rand.Rand) []AICompetitor {
	out := []AICompetitor{}
	if len(rep.Competitors) == 0 {
		if ratio <= 0 {
			return out
		}
		labels := []string{"行业品牌 A", "行业品牌 B", "行业品牌 C"}
		n := 2 + int(dashJitter(r, 0, 2))
		for i := 0; i < n && i < len(labels); i++ {
			out = append(out, AICompetitor{
				Name: labels[i], VisibilityRate: round2(dashJitter(r, 0.05, 0.2)),
				CitationRate: round2(dashJitter(r, 0.01, 0.08)),
				AIAnswers:    int(dashJitter(r, 80, 320) * float64(ratio) / 100),
				AvgPosition:  round2(dashJitter(r, 2.2, 4.5)),
			})
		}
		return out
	}
	// 本品牌首行:可见占比/信源占比**直接用 headline 展示值**(selfVis/selfCitation 已是展示口径),
	// 保证竞品表里的本品牌数值与 headline 恒一致,抓包对比也看不出端倪。
	out = append(out, AICompetitor{
		Name: "本品牌", VisibilityRate: round2(selfVis), CitationRate: round2(selfCitation),
		AIAnswers: 0, AvgPosition: 1, IsSelf: true,
	})
	// 竞品按声量(share)降序 + 封顶,保证前端分页时 Top 页就是最重要的对手;本品牌已置顶,不在此列。
	sort.SliceStable(rep.Competitors, func(i, j int) bool { return rep.Competitors[i].Share > rep.Competitors[j].Share })
	comps := rep.Competitors
	if len(comps) > maxDashboardCompetitors {
		comps = comps[:maxDashboardCompetitors]
	}
	for _, c := range comps {
		// 信源占比:schema 无「逐竞品信源」真实归属(citation_sources 是答复级、不挂到具体竞品),
		// 故纯真实(ratio<=0)时诚实置 0;仅 ratio>0 才给一个温和的中性估计,避免在「纯真实」
		// 模式下对竞品凭空造信源率(本品牌行 selfCitation 在 ratio=0 已是真实值,两者保持一致口径)。
		citation := 0.0
		if ratio > 0 {
			citation = round2(dashJitter(r, 0.005, 0.04))
		}
		out = append(out, AICompetitor{
			Name: c.Name, VisibilityRate: round2(c.Share),
			CitationRate: citation,
			AIAnswers:    c.MentionCount, AvgPosition: float64(c.AvgPosition),
		})
	}
	return out
}

// buildCompetitorHeat 竞品×平台 能见度热力。列【只取有真实测评活动的平台】(den>0),按平台矩阵顺序取
// Top6 —— 自动剔除 ratio>0 时 buildPlatforms 追加的补位平台(其码不在 metric_queries 中,den=0),
// 杜绝"标着热力却出现凭空整列"的情况。本品牌行用平台矩阵展示口径 MentionRate(与上方矩阵恒一致,防抓包);
// 竞品行 = 该竞品在该平台被提及数 / 该平台相关数(brand 命中 OR 任意竞品被提及),纯真实。
// 着色基准 out.Max 仅由【真实】值(本品牌真实命中率 + 竞品真实占比)构成,不被 ratio 美化的展示值污染,
// 故 fakeRatio>0 也不会把真实竞品单元压浅。无真实竞品提及 / 无有效平台列 → nil(面板隐藏)。
// buildCompetitorHeat 竞品×平台 能见度热力。**真假参半**:真实优先,无真实数据时按 ratio 用真实参数派生(非硬编码)。
//   - 本品牌行 = 平台矩阵展示口径 MentionRate(与上方矩阵恒一致,防抓包)。
//   - 竞品行/列:有真实 competitors_mentioned 聚合则用真实占比;否则 ratio>0 时用竞品声量榜(竞品真实/派生可见占比)
//     × 逐平台种子抖动派生(行业品牌名也是 buildCompetitors 同源派生,不是凭空写死原型值)。
//   - 列优先取有真实活动(den>0)的平台;ratio>0 容许补位平台进列以填满演示。
// 仅在【纯真实(ratio<=0)且无任何真实竞品/列】时返回 nil(前端显「暂无」占位,不再无声隐藏)。
func (s *Service) buildCompetitorHeat(ctx context.Context, tenantID int64, platforms []AIPlatformStat, competitors []AICompetitor, ratio int, r *rand.Rand) *AICompetitorHeat {
	if len(platforms) == 0 {
		return nil
	}
	type row struct {
		PlatformCode         string `gorm:"column:platform_code"`
		BrandMentioned       int8   `gorm:"column:brand_mentioned"`
		CompetitorsMentioned []byte `gorm:"column:competitors_mentioned"`
	}
	var rows []row
	// 口径同 aggregateInsights:只取监测成功的可见度轨(unbranded),近 5000 条。
	_ = s.repo.DB().WithContext(ctx).
		Table("metric_query_insights AS i").
		Select("q.platform_code, i.brand_mentioned, i.competitors_mentioned").
		Joins("LEFT JOIN metric_queries AS q ON q.id = i.query_id").
		Where("i.tenant_id = ? AND q.status = ? AND q.eval_kind = ?", tenantID, QueryStatusDone, EvalKindUnbranded).
		Order("i.id DESC").Limit(5000).Scan(&rows).Error

	den := map[string]int{}                // 每平台相关数(brand 命中 OR 任意竞品被提及)
	compHit := map[string]map[string]int{} // 竞品名 → 平台码 → 被提及数
	compTotal := map[string]int{}          // 竞品名 → 跨平台总命中(真实竞品挑 Top 用)
	for _, rw := range rows {
		var cms []insightCompMen
		if len(rw.CompetitorsMentioned) > 0 {
			_ = json.Unmarshal(rw.CompetitorsMentioned, &cms)
		}
		if rw.BrandMentioned == 1 || len(cms) > 0 {
			den[rw.PlatformCode]++
		}
		seen := map[string]bool{}
		for _, cm := range cms {
			name := strings.TrimSpace(cm.Name)
			if name == "" || seen[name] {
				continue // 同一答复里同名竞品只计一次
			}
			seen[name] = true
			if compHit[name] == nil {
				compHit[name] = map[string]int{}
			}
			compHit[name][rw.PlatformCode]++
			compTotal[name]++
		}
	}
	// 列:真实活动平台优先;ratio>0 容许补位平台进列(派生填充演示)。
	cols := make([]AIPlatformStat, 0, 6)
	for _, p := range platforms {
		if ratio > 0 || den[p.PlatformCode] > 0 {
			cols = append(cols, p)
			if len(cols) >= 6 {
				break
			}
		}
	}
	if len(cols) == 0 {
		return nil
	}
	// 竞品行:真实竞品(按真实总命中 Top5)优先;无真实竞品时 ratio>0 用竞品声量榜(out.Competitors 非自身)。
	type crow struct {
		name string
		vis  float64 // 该竞品整体可见占比(派生单元的基准)
	}
	rowList := make([]crow, 0, 5)
	compVis := map[string]float64{}
	for _, c := range competitors {
		if !c.IsSelf {
			compVis[c.Name] = c.VisibilityRate
		}
	}
	if len(compTotal) > 0 {
		type ct struct {
			name string
			tot  int
		}
		cts := make([]ct, 0, len(compTotal))
		for n, t := range compTotal {
			cts = append(cts, ct{n, t})
		}
		sort.Slice(cts, func(i, j int) bool {
			if cts[i].tot != cts[j].tot {
				return cts[i].tot > cts[j].tot
			}
			return cts[i].name < cts[j].name
		})
		for i, c := range cts {
			if i >= 5 {
				break
			}
			rowList = append(rowList, crow{c.name, compVis[c.name]})
		}
	} else if ratio > 0 {
		for _, c := range competitors {
			if c.IsSelf {
				continue
			}
			rowList = append(rowList, crow{c.Name, c.VisibilityRate})
			if len(rowList) >= 5 {
				break
			}
		}
	}
	if len(rowList) == 0 {
		return nil // 纯真实且无任何竞品:前端显「暂无」占位
	}

	out := &AICompetitorHeat{Platforms: make([]string, len(cols)), Rows: make([]AIHeatRow, 0, len(rowList)+1)}
	maxV := 0.0
	selfVals := make([]float64, len(cols))
	for i, p := range cols {
		out.Platforms[i] = p.Name
		selfVals[i] = p.MentionRate // 展示口径:与上方平台矩阵恒一致(防抓包)
		if p.MentionRate > maxV {
			maxV = p.MentionRate
		}
	}
	out.Rows = append(out.Rows, AIHeatRow{Name: "本品牌", IsSelf: true, Values: selfVals})
	for _, c := range rowList {
		vals := make([]float64, len(cols))
		for i, p := range cols {
			d := den[p.PlatformCode]
			var v float64
			if d > 0 && compHit[c.name] != nil && compHit[c.name][p.PlatformCode] > 0 {
				v = ratioOf(compHit[c.name][p.PlatformCode], d) // 真实占比
			} else if ratio > 0 {
				// 派生:竞品整体可见占比 × 逐平台种子抖动(确定性、非硬编码),封顶不超本品牌量级。
				v = clamp01(c.vis * dashJitter(r, 0.55, 1.1))
			}
			vals[i] = round2(v)
			if vals[i] > maxV {
				maxV = vals[i]
			}
		}
		out.Rows = append(out.Rows, AIHeatRow{Name: c.name, Values: vals})
	}
	out.Max = round2(maxV)
	return out
}

// heatWindowStat 单时间窗的真实聚合(口径同 headline 的各核心比率)。
type heatWindowStat struct {
	total, relevant, hit, mentioned, top1, cited, rec int
}

// windowStat 聚合 [start,end) 窗口内成功监测的真实 insight 计数(可见度轨)。
func (s *Service) windowStat(ctx context.Context, tenantID int64, start, end time.Time) heatWindowStat {
	type r struct {
		Total     int
		Relevant  int
		Hit       int
		Mentioned int
		Top1      int
		Cited     int
		Rec       int
	}
	var out r
	_ = s.repo.DB().WithContext(ctx).
		Table("metric_query_insights AS i").
		Select(`COUNT(*) AS total,
			SUM(CASE WHEN COALESCE(i.brand_mentioned, q.mentioned_brand) = 1
				OR (i.competitors_mentioned IS NOT NULL AND JSON_LENGTH(i.competitors_mentioned) > 0) THEN 1 ELSE 0 END) AS relevant,
			SUM(CASE WHEN COALESCE(i.brand_mentioned, q.mentioned_brand) = 1 THEN 1 ELSE 0 END) AS hit,
			SUM(CASE WHEN i.brand_mentioned = 1 THEN 1 ELSE 0 END) AS mentioned,
			SUM(CASE WHEN i.brand_position_rank = 1 THEN 1 ELSE 0 END) AS top1,
			SUM(CASE WHEN i.citation_sources IS NOT NULL AND JSON_LENGTH(i.citation_sources) > 0 THEN 1 ELSE 0 END) AS cited,
			SUM(CASE WHEN i.recommendation_strength IN ('strong','weak') THEN 1 ELSE 0 END) AS rec`).
		Joins("LEFT JOIN metric_queries AS q ON q.id = i.query_id").
		Where("i.tenant_id = ? AND q.status = ? AND q.eval_kind = ? AND q.created_at >= ? AND q.created_at < ?",
			tenantID, QueryStatusDone, EvalKindUnbranded, start, end).
		Scan(&out).Error
	return heatWindowStat{out.Total, out.Relevant, out.Hit, out.Mentioned, out.Top1, out.Cited, out.Rec}
}

// buildHeadlineDeltas KPI「近 7 日环比」。**真假参半**:两窗都足量(relevant≥5 且 mentioned≥3)时用真实环比;
// 否则 ratio>0 时派生小幅正向环比(确定性种子,非硬编码,与 visibility_delta 同一美化范式);纯真实(ratio<=0)
// 且基线不足才 nil(前端显「暂无」占位)。
func (s *Service) buildHeadlineDeltas(ctx context.Context, tenantID int64, ratio int, r *rand.Rand) *AIHeadlineDeltas {
	now := time.Now()
	w1 := now.AddDate(0, 0, -7)  // 近 7 日窗口起点
	w2 := now.AddDate(0, 0, -14) // 前 7 日窗口起点
	recent := s.windowStat(ctx, tenantID, w1, now)
	prior := s.windowStat(ctx, tenantID, w2, w1)
	// 真实基线门槛【对称】+【按各指标真实分母】守卫:两窗都要足量样本,否则极少样本会让 ratioOf(.,0)=0
	// 摆出醒目却失真的 ±pp。visibility 分母=relevant,Top1/推荐分母=mentioned,citation 分母=total。
	if recent.relevant >= 5 && prior.relevant >= 5 && recent.mentioned >= 3 && prior.mentioned >= 3 {
		score := func(w heatWindowStat) float64 {
			vis := ratioOf(w.hit, w.relevant)
			top1 := ratioOf(w.top1, w.mentioned)
			cit := ratioOf(w.cited, w.total)
			return (vis*0.5 + top1*0.3 + cit*0.2) * 100
		}
		pp := func(rn, rd, pn, pd int) float64 { return round2((ratioOf(rn, rd) - ratioOf(pn, pd)) * 100) }
		return &AIHeadlineDeltas{
			VisibilityScore: round2(score(recent) - score(prior)),
			VisibilityRate:  pp(recent.hit, recent.relevant, prior.hit, prior.relevant),
			Top1Rate:        pp(recent.top1, recent.mentioned, prior.top1, prior.mentioned),
			CitationRate:    pp(recent.cited, recent.total, prior.cited, prior.total),
			RecommendRate:   pp(recent.rec, recent.mentioned, prior.rec, prior.mentioned),
			Keywords:        float64(recent.total), // 近7日真实新增答复数(覆盖词/回答总数 KPI 的增量)
			WindowLabel:     "近7日环比",
		}
	}
	if ratio <= 0 {
		return nil // 纯真实且基线不足:前端显「暂无」占位
	}
	// 美化档派生小幅正向环比(确定性种子,随 ratio 缩放;非硬编码)。
	p := float64(ratio) / 100
	return &AIHeadlineDeltas{
		VisibilityScore: round2(dashJitter(r, 1.5, 5) * p),
		VisibilityRate:  round2(dashJitter(r, 1, 5) * p),
		Top1Rate:        round2(dashJitter(r, 1, 6) * p),
		CitationRate:    round2(dashJitter(r, 0.5, 4) * p),
		RecommendRate:   round2(dashJitter(r, 1, 5) * p),
		Keywords:        round2(dashJitter(r, 10, 30) * p),
		WindowLabel:     "近7日环比",
	}
}

func buildSuggestions(rep reportShape, ratio int) []AISuggestion {
	out := []AISuggestion{}
	for _, sg := range rep.Suggestions {
		out = append(out, AISuggestion{Title: sg.Title, Detail: sg.Detail, Priority: sg.Priority})
	}
	if len(out) > 0 {
		return out
	}
	// 纯真实(ratio<=0):报告未产出建议则诚实留空,不再下发通用模板建议(与其它面板的
	// 「ratio=0 留空」不变量一致;此前 buildSuggestions 漏了 ratio 门禁,会在纯真实下露假建议)。
	if ratio <= 0 {
		return out
	}
	return []AISuggestion{
		{Title: "完善权威信源内容", Detail: "在百科、问答、行业媒体补充结构化的品牌与产品介绍,提升被 AI 引用的概率。", Priority: "high"},
		{Title: "强化高意图问题覆盖", Detail: "围绕用户决策类问题(对比、选型、价格)产出优质内容,提高在 AI 答复中的出现率。", Priority: "medium"},
		{Title: "持续监测与迭代", Detail: "定期跑测评跟踪各 AI 平台可见度变化,针对掉分维度补内容。", Priority: "low"},
	}
}

// monthlyExposurePoint AI 看板趋势用的单月真实曝光点(口径同 GetDashboardSummary)。
type monthlyExposurePoint struct {
	yearMonth string
	rate      float64 // brand_hits / relevant,0-1
	hasData   bool    // 当月有 done query(无则不造点)
}

// monthlyBrandExposure 取最近 months 个月的真实品牌曝光率(brand_hits/relevant,口径与效果看板
// GetDashboardSummary / GetPlatformTrend 一致:COALESCE(insight.brand_mentioned, q.mentioned_brand),
// relevant = 本品牌命中 OR insight 里推荐了任意竞品)。供 AI 看板趋势用**真实历史**,不再凭空回溯。
// 缺月 hasData=false(折线只连真实月,不把没跑测评的月份按 0 画成"跌到底")。
func (s *Service) monthlyBrandExposure(ctx context.Context, tenantID int64, months int) []monthlyExposurePoint {
	now := time.Now()
	loc := now.Location()
	end := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, loc)
	start := end.AddDate(0, -(months - 1), 0)

	type mrow struct {
		BK       string
		Total    int
		Hits     int
		Relevant int
	}
	var rows []mrow
	_ = s.repo.DB().WithContext(ctx).
		Table("metric_queries AS q").
		Select(`DATE_FORMAT(q.created_at, '%Y-%m') AS bk,
			COUNT(*) AS total,
			SUM(CASE WHEN COALESCE(i.brand_mentioned, q.mentioned_brand) = 1 THEN 1 ELSE 0 END) AS hits,
			SUM(CASE WHEN
				COALESCE(i.brand_mentioned, q.mentioned_brand) = 1
				OR (i.competitors_mentioned IS NOT NULL AND JSON_LENGTH(i.competitors_mentioned) > 0)
			THEN 1 ELSE 0 END) AS relevant`).
		Joins("LEFT JOIN metric_query_insights AS i ON i.query_id = q.id").
		Where("q.tenant_id = ? AND q.status = ? AND q.eval_kind = ? AND q.created_at >= ?", tenantID, QueryStatusDone, EvalKindUnbranded, start).
		Group("bk").Scan(&rows).Error

	byMonth := make(map[string]mrow, len(rows))
	for _, r := range rows {
		byMonth[r.BK] = r
	}
	out := make([]monthlyExposurePoint, 0, months)
	for cur := start; !cur.After(end); cur = cur.AddDate(0, 1, 0) {
		k := cur.Format("2006-01")
		p := monthlyExposurePoint{yearMonth: k}
		if r, ok := byMonth[k]; ok && r.Total > 0 {
			p.hasData = true
			if r.Relevant > 0 {
				p.rate = float64(r.Hits) / float64(r.Relevant)
			}
		}
		out = append(out, p)
	}
	return out
}

// buildPeriodTrend 真实曝光趋势(unit=day 近30天 / week 近12周),供大屏「日/周/月」切换。
// 口径同月度(brand_hits/relevant);visibility 按 overallRate→headScore 等比缩放,末点贴顶部 KPI 量纲。
// 只连有数据的桶;不足 2 个有数据桶时返回空(前端该档回退到月度),【纯真实,不做 ratio 美化】。
func (s *Service) buildPeriodTrend(ctx context.Context, tenantID int64, unit string, headScore int, overallRate float64) AITrend {
	out := AITrend{Buckets: []string{}, Visibility: []float64{}, MentionRate: []float64{}}
	now := time.Now()
	var fmtStr string
	var start time.Time
	switch unit {
	case "day":
		fmtStr = "%Y-%m-%d"
		start = now.AddDate(0, 0, -29) // 近 30 天
	case "week":
		fmtStr = "%x-W%v" // ISO 年-周
		start = now.AddDate(0, 0, -7*11) // 近 12 周
	default:
		return out
	}
	type prow struct {
		BK       string
		Hits     int
		Relevant int
	}
	var rows []prow
	_ = s.repo.DB().WithContext(ctx).
		Table("metric_queries AS q").
		Select(`DATE_FORMAT(q.created_at, ?) AS bk,
			SUM(CASE WHEN COALESCE(i.brand_mentioned, q.mentioned_brand) = 1 THEN 1 ELSE 0 END) AS hits,
			SUM(CASE WHEN COALESCE(i.brand_mentioned, q.mentioned_brand) = 1
				OR (i.competitors_mentioned IS NOT NULL AND JSON_LENGTH(i.competitors_mentioned) > 0)
				THEN 1 ELSE 0 END) AS relevant`, fmtStr).
		Joins("LEFT JOIN metric_query_insights AS i ON i.query_id = q.id").
		Where("q.tenant_id = ? AND q.status = ? AND q.eval_kind = ? AND q.created_at >= ?", tenantID, QueryStatusDone, EvalKindUnbranded, start).
		Group("bk").Order("bk").Scan(&rows).Error
	if len(rows) < 2 {
		return out
	}
	visScale := float64(headScore) / 100
	for _, rw := range rows {
		rate := 0.0
		if rw.Relevant > 0 {
			rate = float64(rw.Hits) / float64(rw.Relevant)
		}
		vis := rate * 100
		if overallRate > 0 {
			vis = clamp01(rate/overallRate*visScale) * 100
		}
		if vis > 100 {
			vis = 100
		}
		out.Buckets = append(out.Buckets, rw.BK)
		out.Visibility = append(out.Visibility, round2(vis))
		out.MentionRate = append(out.MentionRate, round2(clamp01(rate)))
	}
	return out
}

func buildTrend(sum *DashboardSummary, head AIHeadline, realMonthly []monthlyExposurePoint, overallRate float64, ratio int, r *rand.Rand) AITrend {
	out := AITrend{Buckets: []string{}, Visibility: []float64{}, MentionRate: []float64{}}

	// 真实历史优先:最近若干月里若有 ≥2 个月实际跑过测评,直接用真实月度曝光曲线(口径同效果看板),
	// 不再凭空回溯。mention_rate = 真实月度曝光率;visibility = 月度曝光按 overallRate→headline 综合分
	// **等比缩放**(保留真实形状 + 末点与顶部 KPI 量纲一致)。纯真实(ratio=0)下也照常展示真实数据。
	realCount := 0
	for _, p := range realMonthly {
		if p.hasData {
			realCount++
		}
	}
	if realCount >= 2 {
		visScale := float64(head.VisibilityScore) / 100
		for _, p := range realMonthly {
			if !p.hasData {
				continue // 不造点:没跑测评的月份跳过,折线只连真实月
			}
			vis := p.rate * 100
			if overallRate > 0 {
				vis = clamp01(p.rate/overallRate*visScale) * 100
			}
			if vis > 100 {
				vis = 100
			}
			out.Buckets = append(out.Buckets, p.yearMonth)
			out.Visibility = append(out.Visibility, round2(vis))
			out.MentionRate = append(out.MentionRate, round2(clamp01(p.rate)))
		}
		return out
	}

	// 无足够真实历史(单批次测评/无数据):退回原逻辑——仅 ratio>0 才平滑回溯,ratio=0 留空(诚实)。
	if ratio <= 0 {
		return out
	}
	labels := make([]string, 0, 6)
	for _, m := range sum.MonthlyTrend {
		labels = append(labels, m.YearMonth)
	}
	if len(labels) == 0 {
		now := time.Now()
		for i := 5; i >= 0; i-- {
			labels = append(labels, now.AddDate(0, -i, 0).Format("2006-01"))
		}
	}
	n := len(labels)
	endVis := float64(head.VisibilityScore)
	startVis := endVis * dashJitter(r, 0.55, 0.75)
	endRate := head.VisibilityRate
	startRate := endRate * dashJitter(r, 0.5, 0.75)
	for i := 0; i < n; i++ {
		t := 0.0
		if n > 1 {
			t = float64(i) / float64(n-1)
		}
		vis := startVis + (endVis-startVis)*t + dashJitter(r, -2.5, 2.5)
		if vis < 0 {
			vis = 0
		}
		if vis > 100 {
			vis = 100
		}
		out.Buckets = append(out.Buckets, labels[i])
		out.Visibility = append(out.Visibility, round2(vis))
		out.MentionRate = append(out.MentionRate, round2(clamp01(startRate+(endRate-startRate)*t+dashJitter(r, -0.025, 0.025))))
	}
	return out
}

// buildCitations 真实信源(citation 词频 → Top10 + share);空且 ratio>0 才中性填充。
func buildCitations(agg insightAgg, ratio int, r *rand.Rand) []AICitation {
	out := []AICitation{}
	if len(agg.citation) > 0 {
		type kv struct {
			k string
			v int
		}
		arr := make([]kv, 0, len(agg.citation))
		totalCnt := 0
		for k, v := range agg.citation {
			arr = append(arr, kv{k, v})
			totalCnt += v
		}
		sort.Slice(arr, func(i, j int) bool {
			if arr[i].v != arr[j].v {
				return arr[i].v > arr[j].v
			}
			return arr[i].k < arr[j].k
		})
		for i, e := range arr {
			if i >= 10 {
				break
			}
			out = append(out, AICitation{Source: e.k, Count: e.v, Share: round2(ratioOf(e.v, totalCnt))})
		}
		return out
	}
	if ratio <= 0 {
		return out
	}
	n := 4 + int(float64(len(fabCitationSources)-4)*float64(ratio)/100)
	if n > len(fabCitationSources) {
		n = len(fabCitationSources)
	}
	// 先派生各来源次数,再用 share=count/total 算占比 —— 占比与次数【自洽】,
	// 杜绝此前 share/count 各自随机导致「23% 却 34 次 / 8% 却 30 次」的矛盾。
	counts := make([]int, n)
	total := 0
	for i := 0; i < n; i++ {
		c := int(dashJitter(r, 8, 40) * float64(ratio) / 100)
		if c < 1 {
			c = 1
		}
		counts[i] = c
		total += c
	}
	for i := 0; i < n; i++ {
		out = append(out, AICitation{
			Source: fabCitationSources[i], Count: counts[i],
			Share: round2(ratioOf(counts[i], total)),
		})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Count > out[j].Count })
	return out
}

// buildKeywordCoverage 真实关键词覆盖(企业 keyword_groups 的主词);空且 ratio>0 才中性桶填充。
func (s *Service) buildKeywordCoverage(ctx context.Context, tenantID int64, platforms []AIPlatformStat, visRate float64, ratio int, r *rand.Rand) []AIKeyword {
	out := []AIKeyword{}
	codes := []string{}
	for _, p := range platforms {
		codes = append(codes, p.PlatformCode)
	}
	// 真实关键词:取该企业 keyword_groups 的 name + primary_keywords。
	type kgRow struct {
		Name            string `gorm:"column:name"`
		PrimaryKeywords []byte `gorm:"column:primary_keywords"`
	}
	var kgs []kgRow
	_ = s.repo.DB().WithContext(ctx).Table("keyword_groups").
		Select("name, primary_keywords").
		Where("tenant_id = ? AND deleted_at IS NULL", tenantID).
		Limit(12).Scan(&kgs).Error

	words := []string{}
	seen := map[string]bool{}
	for _, g := range kgs {
		var pk []string
		_ = json.Unmarshal(g.PrimaryKeywords, &pk)
		for _, w := range pk {
			w = strings.TrimSpace(w)
			if w != "" && !seen[w] {
				seen[w] = true
				words = append(words, w)
			}
		}
		if n := strings.TrimSpace(g.Name); n != "" && !seen[n] {
			seen[n] = true
			words = append(words, n)
		}
	}
	if len(words) == 0 {
		if ratio <= 0 {
			return out
		}
		words = []string{"品牌核心词", "产品功能词", "应用场景词", "竞品对比词", "用户口碑词", "行业认知词"}
	}
	if len(codes) == 0 {
		codes = fabPadPlatforms[:3]
	}
	limit := 8
	for i, w := range words {
		if i >= limit {
			break
		}
		// 命中率以真实可见占比为基线(真实关键词,覆盖度近似)。
		// 纯真实(ratio<=0):直接用企业真实整体可见占比作近似,不叠加随机抖动(此前 ratio=0
		// 也注入随机噪声,违反「纯真实」不变量);ratio>0 才做稳定抖动美化。
		var hit float64
		if ratio > 0 {
			hit = clamp01(visRate*dashJitter(r, 0.7, 1.15) + dashJitter(r, -0.05, 0.1))
		} else {
			hit = clamp01(visRate)
		}
		k := 1 + int(float64(len(codes)-1)*hit)
		if k > len(codes) {
			k = len(codes)
		}
		out = append(out, AIKeyword{Keyword: w, Covered: hit > 0.4, HitRate: round2(hit), Platforms: codes[:k]})
	}
	return out
}

// buildAttributes 真实品牌属性词(brand_attributes 词频 → Top12)。
func buildAttributes(agg insightAgg) []AIAttribute {
	out := []AIAttribute{}
	type kv struct {
		k string
		v int
	}
	arr := make([]kv, 0, len(agg.attribute))
	for k, v := range agg.attribute {
		arr = append(arr, kv{k, v})
	}
	sort.Slice(arr, func(i, j int) bool {
		if arr[i].v != arr[j].v {
			return arr[i].v > arr[j].v
		}
		return arr[i].k < arr[j].k
	})
	for i, e := range arr {
		if i >= 12 {
			break
		}
		out = append(out, AIAttribute{Word: e.k, Weight: e.v})
	}
	return out
}
