package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

const (
	resourceOrgProfile        = "geo://org/profile"
	resourceDashboardOverview = "geo://dashboard/overview"
	resourceCatalogEndpoints  = "geo://catalog/endpoints"
)

// ListResources returns the static list of MCP resources exposed by the portal server.
func ListResources() []Resource {
	return []Resource{
		{
			URI:         resourceOrgProfile,
			Name:        "Organization Profile",
			Description: "当前企业档案、行业描述与实名认证状态 (GET /api/v1/portal/org/me)",
			MimeType:    "application/json",
		},
		{
			URI:         resourceDashboardOverview,
			Name:        "Dashboard Overview",
			Description: "门户首页工作台全景概览(知识库/文章/发布/算力指标) (GET /api/v1/portal/dashboard/home-overview)",
			MimeType:    "application/json",
		},
		{
			URI:         resourceCatalogEndpoints,
			Name:        "Portal API Endpoint Catalog",
			Description: "当前角色可访问的 GEO 企业门户 REST API 完整目录(JSON)",
			MimeType:    "application/json",
		},
	}
}

// ReadResource resolves a resource URI into its content payload.
func ReadResource(tctx ToolContext, uri string) (*ReadResourceResult, int, error) {
	switch strings.TrimSpace(uri) {
	case resourceOrgProfile:
		status, body, err := tctx.Dispatcher.CallPortal(tctx.Ctx, tctx.SrcReq, http.MethodGet, "/org/me", nil, nil, "")
		if err != nil {
			return nil, CodeInternalError, err
		}
		if status >= 400 {
			return nil, CodeInternalError, fmt.Errorf("portal /org/me returned HTTP %d: %s", status, strings.TrimSpace(string(body)))
		}
		return &ReadResourceResult{
			Contents: []ResourceContent{{
				URI:      resourceOrgProfile,
				MimeType: "application/json",
				Text:     string(body),
			}},
		}, 0, nil

	case resourceDashboardOverview:
		status, body, err := tctx.Dispatcher.CallPortal(tctx.Ctx, tctx.SrcReq, http.MethodGet, "/dashboard/home-overview", nil, nil, "")
		if err != nil {
			return nil, CodeInternalError, err
		}
		if status >= 400 {
			return nil, CodeInternalError, fmt.Errorf("portal /dashboard/home-overview returned HTTP %d: %s", status, strings.TrimSpace(string(body)))
		}
		return &ReadResourceResult{
			Contents: []ResourceContent{{
				URI:      resourceDashboardOverview,
				MimeType: "application/json",
				Text:     string(body),
			}},
		}, 0, nil

	case resourceCatalogEndpoints:
		all := Catalog()
		filtered := make([]EndpointEntry, 0, len(all))
		for _, e := range all {
			if tctx.IsReadOnly && !e.ReadOnly {
				continue
			}
			filtered = append(filtered, e)
		}
		raw, err := json.MarshalIndent(map[string]any{
			"read_only": tctx.IsReadOnly,
			"count":     len(filtered),
			"endpoints": filtered,
		}, "", "  ")
		if err != nil {
			return nil, CodeInternalError, err
		}
		return &ReadResourceResult{
			Contents: []ResourceContent{{
				URI:      resourceCatalogEndpoints,
				MimeType: "application/json",
				Text:     string(raw),
			}},
		}, 0, nil

	default:
		return nil, CodeInvalidParams, fmt.Errorf("unknown resource URI: %q", uri)
	}
}

// ListPrompts returns the MCP prompt templates exposed by the portal server.
func ListPrompts() []Prompt {
	return []Prompt{
		{
			Name:        "geo_content_pipeline",
			Description: "端到端 GEO 内容生产流水线：查企业资料与知识库事实 -> 选关键词词组 -> 异步生成文章 -> 核验配图与审核准备。",
			Arguments: []PromptArgument{
				{Name: "topic", Description: "本次内容生产的主题或核心关键词", Required: true},
				{Name: "keyword_group_id", Description: "可选，指定的关键词矩阵词组 ID", Required: false},
			},
		},
		{
			Name:        "geo_metric_checkup",
			Description: "GEO AI 搜索引擎品牌可见度体检：汇总看板提及率、首推率、分平台趋势与最近评测任务，输出优化建议。",
			Arguments: []PromptArgument{
				{Name: "focus_platform", Description: "可选，重点诊断的 AI 平台代码(如 doubao/deepseek/kimi/yuanbao)", Required: false},
			},
		},
		{
			Name:        "geo_safe_publish_check",
			Description: "对外发文前安全核验清单：校验文章内容、审核状态、配图就绪度、历史发布记录防重，以及确认幂等键与 dry-run 方案。",
			Arguments: []PromptArgument{
				{Name: "article_id", Description: "待发布的文章 ID", Required: true},
				{Name: "platform", Description: "可选，目标自媒体平台代码", Required: false},
			},
		},
		{
			Name:        "geo_write_illustrate_publish",
			Description: "全链路自媒体发文工作流：检索企业知识库 -> 写文章 -> 自动/手动正文插图与设封面 -> 配图就绪与审核 -> 核验自媒体账号 -> 安全发布与追踪。",
			Arguments: []PromptArgument{
				{Name: "topic", Description: "文章主题或核心关键词", Required: true},
				{Name: "platform", Description: "可选，目标自媒体平台代码或账号备注关键词", Required: false},
				{Name: "image_source", Description: "可选，插图来源: gallery(图库选图) 或 ai(AI生图)", Required: false},
			},
		},
	}
}

// GetPrompt expands a named prompt template with caller-provided arguments.
func GetPrompt(name string, args map[string]string) (*GetPromptResult, int, error) {
	switch strings.TrimSpace(name) {
	case "geo_content_pipeline":
		topic := strings.TrimSpace(args["topic"])
		if topic == "" {
			return nil, CodeInvalidParams, errors.New("prompt geo_content_pipeline requires argument 'topic'")
		}
		kwGroupNote := "如未指定词组，先调用 list_keyword_groups 选择最贴近主题的关键词矩阵词组。"
		if kgID := strings.TrimSpace(args["keyword_group_id"]); kgID != "" {
			kwGroupNote = fmt.Sprintf("本次已指定关键词词组 ID=%s，可直接引用该词组。", kgID)
		}
		text := fmt.Sprintf(`请按以下步骤执行 GEO 内容生产流水线（主题：%s）：
1. 调用 get_org_profile 和 search_knowledge（query=%q），获取企业真实业务卖点、产品参数与合规背书，严禁编造未经知识库证实的数据。
2. %s
3. 调用 generate_article_async 提交异步文章生成任务（请提供唯一 idempotency_key 防止重复扣费），或根据需要调用 create_article 起草结构化稿件。
4. 生成完成后，调用 get_article 检查内容质量，并调用 check_articles_image_status 核验配图就绪状态。
5. 输出文章摘要、核心 GEO 关键词覆盖情况，以及是否建议进入审核/发布阶段的结论（在未获用户明确确认前，不要执行真实对外发布）。`, topic, topic, kwGroupNote)
		return &GetPromptResult{
			Description: "GEO 内容生产流水线引导",
			Messages: []PromptMessage{{
				Role:    "user",
				Content: ContentItem{Type: "text", Text: text},
			}},
		}, 0, nil

	case "geo_metric_checkup":
		platform := strings.TrimSpace(args["focus_platform"])
		platformScope := "全部已接入 AI 搜索平台"
		if platform != "" {
			platformScope = fmt.Sprintf("重点聚焦平台 %q（同时参考全平台均值）", platform)
		}
		text := fmt.Sprintf(`请为当前企业执行一次 GEO AI 品牌可见度健康体检（范围：%s）：
1. 调用 get_metric_dashboard_summary 获取总体品牌提及率、首推率与引用信源概览。
2. 调用 get_metric_platform_trend 查看近期各平台可见度趋势波动。
3. 调用 list_metric_tasks 找出最近已完成的评测任务，并对最新任务调用 get_metric_task 深入查看低分问题与竞品占位情况。
4. 总结：(a) 核心优势平台与失分平台；(b) 竞品高频被推荐的原因；(c) 下一步建议补充的知识库语料与内容选题方向。`, platformScope)
		return &GetPromptResult{
			Description: "GEO AI 品牌可见度体检引导",
			Messages: []PromptMessage{{
				Role:    "user",
				Content: ContentItem{Type: "text", Text: text},
			}},
		}, 0, nil

	case "geo_safe_publish_check":
		articleID := strings.TrimSpace(args["article_id"])
		if articleID == "" {
			return nil, CodeInvalidParams, errors.New("prompt geo_safe_publish_check requires argument 'article_id'")
		}
		platform := strings.TrimSpace(args["platform"])
		platformFilter := "全部自媒体平台"
		if platform != "" {
			platformFilter = fmt.Sprintf("平台 %q", platform)
		}
		text := fmt.Sprintf(`请对文章 ID=%s 执行对外发布前的只读安全核验（目标：%s），在此步骤中不要触发真实发布：
1. 调用 get_article(id=%s) 检查文章标题、正文完整性及审核状态是否已通过。
2. 调用 check_articles_image_status(ids=%q) 确认封面与正文配图均已就绪。
3. 调用 list_selfmedia_accounts 检查目标账号登录态是否健康、未超每日上限。
4. 调用 list_selfmedia_records(article_id=%s) 检查该文章在目标账号下是否已存在 running / success / unknown 记录；凡已有此类记录必须阻断重复发布。
5. 汇总核验清单，如全部通过，向用户列出建议的 dry_run_selfmedia_publish 方案或拟执行的 dispatch_selfmedia_publish 参数（含唯一 idempotency_key），等待用户明确确认后再执行。`, articleID, platformFilter, articleID, articleID, articleID)
		return &GetPromptResult{
			Description: "对外发布前安全核验引导",
			Messages: []PromptMessage{{
				Role:    "user",
				Content: ContentItem{Type: "text", Text: text},
			}},
		}, 0, nil

	case "geo_write_illustrate_publish":
		topic := strings.TrimSpace(args["topic"])
		if topic == "" {
			return nil, CodeInvalidParams, errors.New("prompt geo_write_illustrate_publish requires argument 'topic'")
		}
		platform := strings.TrimSpace(args["platform"])
		if platform == "" {
			platform = "先列出所有可用自媒体账号并由用户/上下文选择"
		}
		imgSource := strings.TrimSpace(args["image_source"])
		if imgSource == "" {
			imgSource = "优先 gallery(企业图库)，图库为空再考虑 ai(AI生图)"
		}
		text := fmt.Sprintf(`请按以下端到端 SOP 完成「写文章 -> 文章内部插图 -> 自媒体账号发布」（主题：%s；目标账号/平台：%s；插图策略：%s）：
1. 【取事实】调用 get_org_profile 和 search_knowledge(query=%q) 获取企业真实资料，避免虚构数据。
2. 【写文章】调用 create_article 创建结构化高质量文章（或 generate_article_async 异步生成并用 get_batch_task 等待完成），记录返回的 article_id。
3. 【正文插图与封面】
   - 方式一（推荐）：调用 auto_inline_article_images(id=article_id, count=3, image_source=...) 自动完成正文插图；
   - 方式二（精准控制）：调用 list_gallery_images（或 register_gallery_image_url / submit_ai_image_job）获取企业图库图片 URL，再用 update_article 将图片插入正文对应段落，并调用 set_article_cover 设置封面图。
4. 【配图就绪与审核】
   - 调用 check_articles_image_status(ids=article_id) 确认所有配图已就绪；
   - 如文章处于 draft 状态，依次调用 submit_article_review(id=article_id) 和 approve_article(id=article_id) 使文章进入可发布状态。
5. 【账号核验与防重】
   - 调用 list_selfmedia_accounts 找到匹配的自媒体账号 ID，必要时调用 check_selfmedia_account_health(account_id=...) 确认登录态健康；
   - 调用 list_selfmedia_records(article_id=article_id, account_id=account_id) 确认从未对该账号提交过该文章。
6. 【发布与追踪】
   - 首次测试账号可先调用 dry_run_selfmedia_publish(account_id=..., article_id=...) 验证填表；
   - 真实发布时调用 dispatch_selfmedia_publish(article_ids=[article_id], account_ids=[account_id], idempotency_key="sm-art-<article_id>-acc-<account_id>")；
   - 调用 get_selfmedia_record(record_id=...) 追踪发布进度并向用户汇报结果链接或失败原因。`, topic, platform, imgSource, topic)
		return &GetPromptResult{
			Description: "写文章、插图并发布自媒体全链路 SOP",
			Messages: []PromptMessage{{
				Role:    "user",
				Content: ContentItem{Type: "text", Text: text},
			}},
		}, 0, nil

	default:
		return nil, CodeInvalidParams, fmt.Errorf("unknown prompt name: %q", name)
	}
}
