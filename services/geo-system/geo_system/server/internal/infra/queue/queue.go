// Package queue 是 Redis List 简易任务队列。
//
// 协议:
//
//	入队: LPUSH geo:queue:<name> <json payload>
//	消费: BRPOP geo:queue:<name> 0
//
// 不依赖 asynq 等重量级框架;Phase 2 只用到单生成 worker,Redis List 足够。
// 多 worker 并发消费时 BRPOP 本身就是 atomic 的。
package queue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/go-redis/redis/v8"
)

// Queue 名约定。
const (
	NameGenerate = "geo:queue:generate"
	NamePublish  = "geo:queue:publish" // Phase I 用
)

// GenerateJob 文章生成任务 payload。
//
// 每条 = 一篇待生成文章。批量任务把 N 个 GenerateJob 一起 LPUSH。
//
// ConversionGoalID / CategoryID / AutoCover / AutoInline 与单篇生成
// (ArticleHandler.GenerateStream) 语义一致;批量场景下这些字段在 batch 维度
// 统一,worker 消费时透传给 generation.Service 并在成功后触发对应 imagejob。
type GenerateJob struct {
	BatchTaskID    int64  `json:"batch_task_id"`
	TenantID       int64  `json:"tenant_id"`
	KeywordGroupID int64  `json:"keyword_group_id,omitempty"` // 生成来源矩阵id,落到 article.keyword_group_id
	Title          string `json:"title"`                      // 可选工作标题；worker 会由正文反推最终标题
	// 最终标题策略随任务快照传递；旧队列缺字段时均按 false 安全降级。
	BodyDrivenTitle   bool     `json:"body_driven_title,omitempty"`
	TitleAddTimeLabel bool     `json:"title_add_time_label,omitempty"`
	TitleOptimize     bool     `json:"title_optimize,omitempty"`
	TitleIncludeBrand bool     `json:"title_include_brand,omitempty"`
	Keywords          []string `json:"keywords,omitempty"`
	PromptTemplateID  int64    `json:"prompt_template_id"`
	PromptCode        string   `json:"prompt_code,omitempty"`
	ProviderID        int64    `json:"provider_id"`
	Model             string   `json:"model"`
	// Variables 模板 {{var}} 占位符的值;单篇后台生成透传,缺省为空(批量场景一般不用)。
	Variables map[string]string `json:"variables,omitempty"`
	UseRAG    bool              `json:"use_rag"`
	// TopK RAG 召回条数(0=用 generation 默认 5)。单篇后台生成与同步路径对齐透传。
	TopK int `json:"top_k,omitempty"`
	// KnowledgeItemIDs 手动选择的知识库 item id;空=自动检索全部(仍需 UseRAG=true)。
	KnowledgeItemIDs []int64 `json:"knowledge_item_ids,omitempty"`
	ConversionGoalID int64   `json:"conversion_goal_id,omitempty"`
	// IncludeContactInfo 文章是否带联系方式;false(默认)抑制联系方式泄露。
	IncludeContactInfo bool `json:"include_contact_info,omitempty"`
	// GenerateSummary 是否 AI 生成摘要(可选功能);false(默认)摘要为空,无机械兜底。
	GenerateSummary bool `json:"generate_summary,omitempty"`
	// SensitivePhrases 敏感话术禁用词(入队时已按所选模板展开合并;迁移0154)。
	// 存展开后的词表而非模板 id:worker 消费零查库,批量任务全批口径一致(入队时刻快照)。
	SensitivePhrases []string `json:"sensitive_phrases,omitempty"`
	// WordCountRange 生成字数范围(如 1500-2000);空=用 generation.DefaultWordCountRange。
	WordCountRange string `json:"word_count_range,omitempty"`
	CategoryID     int64  `json:"category_id,omitempty"`
	AutoCover      bool   `json:"auto_cover,omitempty"`
	AutoInline     bool   `json:"auto_inline,omitempty"`
	// OptimizeForLLM is set by single-background generation and explicitly
	// enabled batch tasks. Batch prompt content is stored once on batch_tasks,
	// never duplicated in each Redis payload.
	OptimizeForLLM bool `json:"optimize_for_llm,omitempty"`
	// 配图来源(封面 / 正文插图各自独立):"gallery"=从图库分类随机选已有图片,空/"ai"=AI 生图。
	// 与单篇生成同语义,批量维度全批统一。
	CoverImageSource        string `json:"cover_image_source,omitempty"`
	CoverGalleryCategoryID  int64  `json:"cover_gallery_category_id,omitempty"`
	InlineImageSource       string `json:"inline_image_source,omitempty"`
	InlineGalleryCategoryID int64  `json:"inline_gallery_category_id,omitempty"`
	// 面向客户语境(批量按所选矩阵透传):让文章站在细分行业客户视角写作。
	// 用基础类型而非 generation.TargetCustomerCtx,避免 queue(infra)→generation(domain) 反向依赖。
	TargetCustomerCategory   string    `json:"target_customer_category,omitempty"`
	TargetCustomerIndustries []string  `json:"target_customer_industries,omitempty"`
	TargetCustomerRegions    []string  `json:"target_customer_regions,omitempty"`
	TargetCustomerAnalysis   string    `json:"target_customer_analysis,omitempty"`
	AnalyzeTargetCustomer    bool      `json:"analyze_target_customer,omitempty"`
	CreatedBy                int64     `json:"created_by"`
	EnqueuedAt               time.Time `json:"enqueued_at"`
	// BillRefID 生成会话级稳定计费 id(入队时一次性生成,随 job 持久化)。
	// worker 据此让 中心 serve-time 预扣 / 成功本地扣费 fed 去重 / 失败退款 三处对齐;
	// 入队时固定 → 同一篇文章被重投/重试时复用同 ref → 中心幂等不双扣。
	BillRefID int64 `json:"bill_ref_id,omitempty"`
}

// Client 入队/出队封装。
type Client struct {
	rdb *redis.Client
}

func NewClient(rdb *redis.Client) *Client {
	return &Client{rdb: rdb}
}

// EnqueueGenerate 推送一批 GenerateJob。
//
// LPUSH 一次性多个元素是 atomic 的;批量入队不会被消费者切散。
func (c *Client) EnqueueGenerate(ctx context.Context, jobs []GenerateJob) error {
	if c.rdb == nil {
		return errors.New("redis client nil")
	}
	if len(jobs) == 0 {
		return nil
	}
	args := make([]any, 0, len(jobs))
	now := time.Now()
	for _, j := range jobs {
		if j.EnqueuedAt.IsZero() {
			j.EnqueuedAt = now
		}
		b, err := json.Marshal(j)
		if err != nil {
			return fmt.Errorf("marshal job: %w", err)
		}
		args = append(args, b)
	}
	return c.rdb.LPush(ctx, NameGenerate, args...).Err()
}

// BlockingPopGenerate 阻塞拉一条 GenerateJob。
//
// timeout=0 时 BRPOP 永久阻塞;通常 worker 用 5s 让 ctx.Done() 有窗口生效。
func (c *Client) BlockingPopGenerate(ctx context.Context, timeout time.Duration) (*GenerateJob, error) {
	if c.rdb == nil {
		return nil, errors.New("redis client nil")
	}
	res, err := c.rdb.BRPop(ctx, timeout, NameGenerate).Result()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return nil, nil // 超时无任务,非错误
		}
		return nil, err
	}
	if len(res) < 2 {
		return nil, errors.New("brpop returned <2 elements")
	}
	var job GenerateJob
	if err := json.Unmarshal([]byte(res[1]), &job); err != nil {
		return nil, fmt.Errorf("unmarshal job: %w", err)
	}
	return &job, nil
}

// Length 队列长度(运维 / 仪表盘用)。
func (c *Client) Length(ctx context.Context, name string) (int64, error) {
	if c.rdb == nil {
		return 0, errors.New("redis client nil")
	}
	return c.rdb.LLen(ctx, name).Result()
}
