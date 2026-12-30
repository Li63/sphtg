package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

// ToolContext carries request-scoped execution state for an MCP tool invocation.
type ToolContext struct {
	Ctx        context.Context
	SrcReq     *http.Request
	Dispatcher *Dispatcher
	IsReadOnly bool
}

// ToolDef defines a server-side executable MCP tool.
type ToolDef struct {
	Name        string
	Module      string
	ReadOnly    bool
	Description string
	InputSchema map[string]any
	Annotations ToolAnnotations
	Execute     func(tctx ToolContext, args map[string]any) CallToolResult
}

// ToWire converts a ToolDef to the MCP wire Tool representation.
func (d *ToolDef) ToWire() Tool {
	ann := d.Annotations
	return Tool{
		Name:        d.Name,
		Description: d.Description,
		InputSchema: d.InputSchema,
		Annotations: &ann,
	}
}

// ToolRegistry manages Layer 1 domain tools and Layer 2 meta tools.
type ToolRegistry struct {
	ordered []*ToolDef
	byName  map[string]*ToolDef
}

// NewToolRegistry builds the default registry of Layer 1 + Layer 2 MCP tools.
func NewToolRegistry() *ToolRegistry {
	defs := buildAllToolDefs()
	reg := &ToolRegistry{
		ordered: defs,
		byName:  make(map[string]*ToolDef, len(defs)),
	}
	for _, d := range defs {
		reg.byName[d.Name] = d
	}
	return reg
}

// ListTools returns wire tools filtered by optional modules list and read-only role.
// Layer 2 `meta` tools are always included regardless of module filter.
func (r *ToolRegistry) ListTools(modules []string, isReadOnly bool) []Tool {
	modSet := make(map[string]struct{}, len(modules))
	for _, m := range modules {
		if trimmed := strings.ToLower(strings.TrimSpace(m)); trimmed != "" {
			modSet[trimmed] = struct{}{}
		}
	}

	out := make([]Tool, 0, len(r.ordered))
	for _, d := range r.ordered {
		if isReadOnly && !d.ReadOnly {
			continue
		}
		if len(modSet) > 0 && d.Module != "meta" {
			if _, ok := modSet[d.Module]; !ok {
				continue
			}
		}
		out = append(out, d.ToWire())
	}
	return out
}

// GetTool looks up a tool by name.
func (r *ToolRegistry) GetTool(name string) (*ToolDef, bool) {
	d, ok := r.byName[name]
	return d, ok
}

// ExecuteTool validates permissions and executes the named tool.
func (r *ToolRegistry) ExecuteTool(tctx ToolContext, name string, args map[string]any) (CallToolResult, bool) {
	def, ok := r.byName[name]
	if !ok {
		return CallToolResult{}, false
	}
	if tctx.IsReadOnly && !def.ReadOnly {
		return errorToolResult(fmt.Sprintf("permission denied: tool %q requires org_admin role (current user is read-only org_user)", name)), true
	}
	if args == nil {
		args = map[string]any{}
	}
	return def.Execute(tctx, args), true
}

func boolPtr(v bool) *bool { return &v }

func annReadOnly() ToolAnnotations {
	return ToolAnnotations{
		ReadOnlyHint:    boolPtr(true),
		DestructiveHint: boolPtr(false),
		IdempotentHint:  boolPtr(true),
		OpenWorldHint:   boolPtr(false),
	}
}

func annWrite(destructive, idempotent, openWorld bool) ToolAnnotations {
	return ToolAnnotations{
		ReadOnlyHint:    boolPtr(false),
		DestructiveHint: boolPtr(destructive),
		IdempotentHint:  boolPtr(idempotent),
		OpenWorldHint:   boolPtr(openWorld),
	}
}

func schemaObj(props map[string]any, required ...string) map[string]any {
	if props == nil {
		props = map[string]any{}
	}
	s := map[string]any{
		"type":       "object",
		"properties": props,
	}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func propString(desc string) map[string]any {
	return map[string]any{"type": "string", "description": desc}
}

func propInt(desc string) map[string]any {
	return map[string]any{"type": "integer", "description": desc}
}

func propBool(desc string) map[string]any {
	return map[string]any{"type": "boolean", "description": desc}
}

func propIntArray(desc string) map[string]any {
	return map[string]any{
		"type":        "array",
		"description": desc,
		"items":       map[string]any{"type": "integer"},
	}
}

func propStringArray(desc string) map[string]any {
	return map[string]any{
		"type":        "array",
		"description": desc,
		"items":       map[string]any{"type": "string"},
	}
}

func propObject(desc string) map[string]any {
	return map[string]any{"type": "object", "description": desc}
}

func okToolResult(text string) CallToolResult {
	return CallToolResult{
		Content: []ContentItem{{Type: "text", Text: text}},
		IsError: false,
	}
}

func errorToolResult(msg string) CallToolResult {
	return CallToolResult{
		Content: []ContentItem{{Type: "text", Text: msg}},
		IsError: true,
	}
}

func jsonToolResult(v any) CallToolResult {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return errorToolResult("failed to marshal response: " + err.Error())
	}
	return okToolResult(string(raw))
}

func formatHTTPResult(status int, body []byte, err error) CallToolResult {
	if err != nil {
		return errorToolResult(err.Error())
	}
	text := strings.TrimSpace(string(body))
	if text == "" {
		text = fmt.Sprintf(`{"status":%d}`, status)
	}
	if status >= 400 {
		return CallToolResult{
			Content: []ContentItem{{
				Type: "text",
				Text: fmt.Sprintf("HTTP %d error from portal API:\n%s", status, text),
			}},
			IsError: true,
		}
	}
	return okToolResult(text)
}

func argString(args map[string]any, key string) string {
	v, ok := args[key]
	if !ok || v == nil {
		return ""
	}
	switch s := v.(type) {
	case string:
		return strings.TrimSpace(s)
	case float64:
		return strconv.FormatInt(int64(s), 10)
	case int:
		return strconv.Itoa(s)
	case int64:
		return strconv.FormatInt(s, 10)
	case json.Number:
		return s.String()
	default:
		return strings.TrimSpace(fmt.Sprintf("%v", v))
	}
}

func argInt64(args map[string]any, key string) (int64, bool) {
	v, ok := args[key]
	if !ok || v == nil {
		return 0, false
	}
	switch n := v.(type) {
	case float64:
		return int64(n), true
	case int:
		return int64(n), true
	case int64:
		return n, true
	case json.Number:
		i, err := n.Int64()
		return i, err == nil
	case string:
		i, err := strconv.ParseInt(strings.TrimSpace(n), 10, 64)
		return i, err == nil
	default:
		return 0, false
	}
}

func requirePositiveID(args map[string]any, key string) (string, error) {
	id, ok := argInt64(args, key)
	if !ok || id <= 0 {
		return "", fmt.Errorf("invalid or missing positive integer parameter %q", key)
	}
	return strconv.FormatInt(id, 10), nil
}

func paginationQuery(args map[string]any, extraKeys ...string) map[string]string {
	q := map[string]string{}
	if page, ok := argInt64(args, "page"); ok && page > 0 {
		q["page"] = strconv.FormatInt(page, 10)
	}
	if ps, ok := argInt64(args, "page_size"); ok && ps > 0 {
		q["page_size"] = strconv.FormatInt(ps, 10)
	}
	for _, k := range extraKeys {
		if v := argString(args, k); v != "" {
			q[k] = v
		}
	}
	return q
}

func bodyWithoutKeys(args map[string]any, exclude ...string) map[string]any {
	skip := make(map[string]struct{}, len(exclude))
	for _, k := range exclude {
		skip[k] = struct{}{}
	}
	out := make(map[string]any, len(args))
	for k, v := range args {
		if _, banned := skip[k]; banned {
			continue
		}
		out[k] = v
	}
	return out
}

func buildAllToolDefs() []*ToolDef {
	return []*ToolDef{
		// ════════════════════════════════════════════════════════════════
		// Module: workspace (5 tools)
		// ════════════════════════════════════════════════════════════════
		{
			Name:        "get_portal_me",
			Module:      "workspace",
			ReadOnly:    true,
			Description: "获取当前登录用户信息、角色与企业功能开关状态 (GET /me)。",
			InputSchema: schemaObj(nil),
			Annotations: annReadOnly(),
			Execute: func(tctx ToolContext, args map[string]any) CallToolResult {
				status, body, err := tctx.Dispatcher.CallPortal(tctx.Ctx, tctx.SrcReq, http.MethodGet, "/me", nil, nil, "")
				return formatHTTPResult(status, body, err)
			},
		},
		{
			Name:        "get_org_profile",
			Module:      "workspace",
			ReadOnly:    true,
			Description: "获取当前企业档案、行业描述与实名认证状态 (GET /org/me)。",
			InputSchema: schemaObj(nil),
			Annotations: annReadOnly(),
			Execute: func(tctx ToolContext, args map[string]any) CallToolResult {
				status, body, err := tctx.Dispatcher.CallPortal(tctx.Ctx, tctx.SrcReq, http.MethodGet, "/org/me", nil, nil, "")
				return formatHTTPResult(status, body, err)
			},
		},
		{
			Name:        "get_dashboard_overview",
			Module:      "workspace",
			ReadOnly:    true,
			Description: "获取门户首页工作台全景概览(知识库、文章、发布与算力指标) (GET /dashboard/home-overview)。",
			InputSchema: schemaObj(nil),
			Annotations: annReadOnly(),
			Execute: func(tctx ToolContext, args map[string]any) CallToolResult {
				status, body, err := tctx.Dispatcher.CallPortal(tctx.Ctx, tctx.SrcReq, http.MethodGet, "/dashboard/home-overview", nil, nil, "")
				return formatHTTPResult(status, body, err)
			},
		},
		{
			Name:        "get_wallet_summary",
			Module:      "workspace",
			ReadOnly:    true,
			Description: "查询企业钱包余额与可用算力值概览 (GET /wallet)。注: org_user 受只读策略限制无法访问敏感钱包接口。",
			InputSchema: schemaObj(nil),
			Annotations: annReadOnly(),
			Execute: func(tctx ToolContext, args map[string]any) CallToolResult {
				status, body, err := tctx.Dispatcher.CallPortal(tctx.Ctx, tctx.SrcReq, http.MethodGet, "/wallet", nil, nil, "")
				return formatHTTPResult(status, body, err)
			},
		},
		{
			Name:        "get_ai_readiness",
			Module:      "workspace",
			ReadOnly:    true,
			Description: "检查企业资料与知识库是否满足 AI 创作/建站就绪条件 (GET /ai-helpers/readiness)。",
			InputSchema: schemaObj(nil),
			Annotations: annReadOnly(),
			Execute: func(tctx ToolContext, args map[string]any) CallToolResult {
				status, body, err := tctx.Dispatcher.CallPortal(tctx.Ctx, tctx.SrcReq, http.MethodGet, "/ai-helpers/readiness", nil, nil, "")
				return formatHTTPResult(status, body, err)
			},
		},

		// ════════════════════════════════════════════════════════════════
		// Module: knowledge (6 tools)
		// ════════════════════════════════════════════════════════════════
		{
			Name:        "list_knowledge",
			Module:      "knowledge",
			ReadOnly:    true,
			Description: "分页列出企业知识库条目，支持按关键词和分类筛选 (GET /knowledge)。",
			InputSchema: schemaObj(map[string]any{
				"page":        propInt("页码，从 1 开始"),
				"page_size":   propInt("每页条数，默认 20"),
				"keyword":     propString("标题或内容搜索关键词"),
				"category_id": propInt("知识库分类 ID"),
			}),
			Annotations: annReadOnly(),
			Execute: func(tctx ToolContext, args map[string]any) CallToolResult {
				q := paginationQuery(args, "keyword", "category_id")
				status, body, err := tctx.Dispatcher.CallPortal(tctx.Ctx, tctx.SrcReq, http.MethodGet, "/knowledge", q, nil, "")
				return formatHTTPResult(status, body, err)
			},
		},
		{
			Name:        "search_knowledge",
			Module:      "knowledge",
			ReadOnly:    true,
			Description: "对企业知识库执行语义检索(向量+关键词召回)，适合创作前查证企业事实 (POST /knowledge/search)。",
			InputSchema: schemaObj(map[string]any{
				"query":       propString("检索问题或关键词"),
				"top_k":       propInt("返回最相关的条数，默认 5"),
				"category_id": propInt("可选，限定在指定知识库分类内检索"),
			}, "query"),
			Annotations: annReadOnly(),
			Execute: func(tctx ToolContext, args map[string]any) CallToolResult {
				if argString(args, "query") == "" {
					return errorToolResult("query is required")
				}
				status, body, err := tctx.Dispatcher.CallPortal(tctx.Ctx, tctx.SrcReq, http.MethodPost, "/knowledge/search", nil, args, "")
				return formatHTTPResult(status, body, err)
			},
		},
		{
			Name:        "create_knowledge",
			Module:      "knowledge",
			ReadOnly:    false,
			Description: "创建一条新的企业知识库文本语料 (POST /knowledge)。",
			InputSchema: schemaObj(map[string]any{
				"title":       propString("知识条目标题"),
				"content":     propString("知识条目正文内容"),
				"category_id": propInt("可选，知识库分类 ID"),
				"visibility":  propString("可选，可见性"),
			}, "title", "content"),
			Annotations: annWrite(false, false, false),
			Execute: func(tctx ToolContext, args map[string]any) CallToolResult {
				if argString(args, "title") == "" || argString(args, "content") == "" {
					return errorToolResult("title and content are required")
				}
				status, body, err := tctx.Dispatcher.CallPortal(tctx.Ctx, tctx.SrcReq, http.MethodPost, "/knowledge", nil, args, "")
				return formatHTTPResult(status, body, err)
			},
		},
		{
			Name:        "import_knowledge_url",
			Module:      "knowledge",
			ReadOnly:    false,
			Description: "抓取外部网页正文并导入为企业知识库条目 (POST /knowledge/import-url)。",
			InputSchema: schemaObj(map[string]any{
				"url":         propString("要抓取导入的网页 URL"),
				"title":       propString("可选，自定义条目标题"),
				"category_id": propInt("可选，导入目标分类 ID"),
			}, "url"),
			Annotations: annWrite(false, false, true),
			Execute: func(tctx ToolContext, args map[string]any) CallToolResult {
				if argString(args, "url") == "" {
					return errorToolResult("url is required")
				}
				status, body, err := tctx.Dispatcher.CallPortal(tctx.Ctx, tctx.SrcReq, http.MethodPost, "/knowledge/import-url", nil, args, "")
				return formatHTTPResult(status, body, err)
			},
		},
		{
			Name:        "list_keyword_groups",
			Module:      "knowledge",
			ReadOnly:    true,
			Description: "查询企业的关键词矩阵词组列表 (GET /keyword-groups)。",
			InputSchema: schemaObj(map[string]any{
				"page":      propInt("页码"),
				"page_size": propInt("每页条数"),
				"keyword":   propString("筛选词组名称"),
			}),
			Annotations: annReadOnly(),
			Execute: func(tctx ToolContext, args map[string]any) CallToolResult {
				q := paginationQuery(args, "keyword")
				status, body, err := tctx.Dispatcher.CallPortal(tctx.Ctx, tctx.SrcReq, http.MethodGet, "/keyword-groups", q, nil, "")
				return formatHTTPResult(status, body, err)
			},
		},
		{
			Name:        "create_keyword_group",
			Module:      "knowledge",
			ReadOnly:    false,
			Description: "新建关键词矩阵词组，供文章生成与 GEO 测效果使用 (POST /keyword-groups)。",
			InputSchema: schemaObj(map[string]any{
				"name":         propString("词组名称"),
				"core_words":   propStringArray("核心词列表"),
				"region_words": propStringArray("可选，地域词列表"),
				"intent_words": propStringArray("可选，意图/后缀词列表"),
			}, "name"),
			Annotations: annWrite(false, false, false),
			Execute: func(tctx ToolContext, args map[string]any) CallToolResult {
				if argString(args, "name") == "" {
					return errorToolResult("name is required")
				}
				status, body, err := tctx.Dispatcher.CallPortal(tctx.Ctx, tctx.SrcReq, http.MethodPost, "/keyword-groups", nil, args, "")
				return formatHTTPResult(status, body, err)
			},
		},

		// ════════════════════════════════════════════════════════════════
		// Module: articles (9 tools)
		// ════════════════════════════════════════════════════════════════
		{
			Name:        "list_articles",
			Module:      "articles",
			ReadOnly:    true,
			Description: "分页查询企业文章列表，支持按状态、分类、关键词筛选 (GET /articles)。",
			InputSchema: schemaObj(map[string]any{
				"page":        propInt("页码"),
				"page_size":   propInt("每页条数"),
				"status":      propString("文章状态过滤(如 draft/pending/approved/published)"),
				"keyword":     propString("标题搜索关键词"),
				"category_id": propInt("文章分类 ID"),
			}),
			Annotations: annReadOnly(),
			Execute: func(tctx ToolContext, args map[string]any) CallToolResult {
				q := paginationQuery(args, "status", "keyword", "category_id")
				status, body, err := tctx.Dispatcher.CallPortal(tctx.Ctx, tctx.SrcReq, http.MethodGet, "/articles", q, nil, "")
				return formatHTTPResult(status, body, err)
			},
		},
		{
			Name:        "get_article",
			Module:      "articles",
			ReadOnly:    true,
			Description: "按 ID 获取文章详情、正文内容、封面图与审核状态 (GET /articles/:id)。",
			InputSchema: schemaObj(map[string]any{
				"id": propInt("文章 ID"),
			}, "id"),
			Annotations: annReadOnly(),
			Execute: func(tctx ToolContext, args map[string]any) CallToolResult {
				id, err := requirePositiveID(args, "id")
				if err != nil {
					return errorToolResult(err.Error())
				}
				status, body, err := tctx.Dispatcher.CallPortal(tctx.Ctx, tctx.SrcReq, http.MethodGet, "/articles/"+id, nil, nil, "")
				return formatHTTPResult(status, body, err)
			},
		},
		{
			Name:        "create_article",
			Module:      "articles",
			ReadOnly:    false,
			Description: "创建一篇新的文章草稿 (POST /articles)。",
			InputSchema: schemaObj(map[string]any{
				"title":       propString("文章标题"),
				"content":     propString("文章正文(Markdown 或 HTML)"),
				"summary":     propString("可选，文章摘要"),
				"category_id": propInt("可选，文章分类 ID"),
				"cover_url":   propString("可选，封面图 URL"),
			}, "title", "content"),
			Annotations: annWrite(false, false, false),
			Execute: func(tctx ToolContext, args map[string]any) CallToolResult {
				if argString(args, "title") == "" || argString(args, "content") == "" {
					return errorToolResult("title and content are required")
				}
				status, body, err := tctx.Dispatcher.CallPortal(tctx.Ctx, tctx.SrcReq, http.MethodPost, "/articles", nil, args, "")
				return formatHTTPResult(status, body, err)
			},
		},
		{
			Name:        "update_article",
			Module:      "articles",
			ReadOnly:    false,
			Description: "修改已有文章的标题、正文、摘要或分类。如需在正文内插图，可先用 list_gallery_images / register_gallery_image_url 获取企业图库 URL 后以 Markdown `![说明](url)` 或 HTML `<img src=\"url\" />` 写入正文，或直接调用 auto_inline_article_images 自动插图 (PUT /articles/:id)。",
			InputSchema: schemaObj(map[string]any{
				"id":          propInt("文章 ID"),
				"title":       propString("文章标题"),
				"content":     propString("文章正文(支持 Markdown/HTML 及图库图片插入)"),
				"summary":     propString("可选，文章摘要"),
				"category_id": propInt("可选，文章分类 ID"),
				"cover_url":   propString("可选，封面图 URL"),
			}, "id"),
			Annotations: annWrite(false, true, false),
			Execute: func(tctx ToolContext, args map[string]any) CallToolResult {
				id, err := requirePositiveID(args, "id")
				if err != nil {
					return errorToolResult(err.Error())
				}
				payload := bodyWithoutKeys(args, "id")
				status, body, err := tctx.Dispatcher.CallPortal(tctx.Ctx, tctx.SrcReq, http.MethodPut, "/articles/"+id, nil, payload, "")
				return formatHTTPResult(status, body, err)
			},
		},
		{
			Name:        "auto_inline_article_images",
			Module:      "articles",
			ReadOnly:    false,
			Description: "为指定文章自动插入正文配图(支持 image_source='gallery' 从企业图库选图，或 'ai' AI 生图；提交后请用 check_articles_image_status 确认配图就绪再发布) (POST /articles/:id/auto-inline-images)。",
			InputSchema: schemaObj(map[string]any{
				"id":                  propInt("文章 ID"),
				"count":               propInt("可选，插图数量(默认 4)"),
				"image_source":        propString("可选，配图来源: 'gallery'(企业图库选图，不消耗AI生图额度) 或 'ai'(AI自动生图，默认)"),
				"gallery_category_id": propInt("可选，当 image_source='gallery' 时指定图库分类 ID(0 表示默认/全部)"),
			}, "id"),
			Annotations: annWrite(false, false, false),
			Execute: func(tctx ToolContext, args map[string]any) CallToolResult {
				id, err := requirePositiveID(args, "id")
				if err != nil {
					return errorToolResult(err.Error())
				}
				payload := bodyWithoutKeys(args, "id")
				status, body, err := tctx.Dispatcher.CallPortal(tctx.Ctx, tctx.SrcReq, http.MethodPost, "/articles/"+id+"/auto-inline-images", nil, payload, "")
				return formatHTTPResult(status, body, err)
			},
		},
		{
			Name:        "set_article_cover",
			Module:      "articles",
			ReadOnly:    false,
			Description: "为指定文章设置封面图 URL(建议优先选用 list_gallery_images 或 register_gallery_image_url 返回的本机图库 URL) (POST /articles/:id/cover)。",
			InputSchema: schemaObj(map[string]any{
				"id":        propInt("文章 ID"),
				"cover_url": propString("封面图 URL"),
			}, "id", "cover_url"),
			Annotations: annWrite(false, true, false),
			Execute: func(tctx ToolContext, args map[string]any) CallToolResult {
				id, err := requirePositiveID(args, "id")
				if err != nil {
					return errorToolResult(err.Error())
				}
				coverURL := argString(args, "cover_url")
				if coverURL == "" {
					return errorToolResult("cover_url is required")
				}
				status, body, err := tctx.Dispatcher.CallPortal(tctx.Ctx, tctx.SrcReq, http.MethodPost, "/articles/"+id+"/cover", nil, map[string]any{"cover_url": coverURL}, "")
				return formatHTTPResult(status, body, err)
			},
		},
		{
			Name:        "submit_article_review",
			Module:      "articles",
			ReadOnly:    false,
			Description: "将草稿文章提交审核(审核流程中 draft -> pending，提交后再调用 approve_article 通过审核) (POST /articles/:id/submit)。",
			InputSchema: schemaObj(map[string]any{
				"id": propInt("文章 ID"),
			}, "id"),
			Annotations: annWrite(false, true, false),
			Execute: func(tctx ToolContext, args map[string]any) CallToolResult {
				id, err := requirePositiveID(args, "id")
				if err != nil {
					return errorToolResult(err.Error())
				}
				status, body, err := tctx.Dispatcher.CallPortal(tctx.Ctx, tctx.SrcReq, http.MethodPost, "/articles/"+id+"/submit", nil, nil, "")
				return formatHTTPResult(status, body, err)
			},
		},
		{
			Name:        "generate_article_async",
			Module:      "articles",
			ReadOnly:    false,
			Description: "提交后台异步 AI 文章生成任务(消耗算力值，建议提供 idempotency_key 防止重复扣费) (POST /articles/generate-async)。",
			InputSchema: schemaObj(map[string]any{
				"keyword":          propString("核心关键词或主题"),
				"title":            propString("可选，指定文章标题"),
				"keyword_group_id": propInt("可选，关联关键词词组 ID"),
				"prompt_id":        propInt("可选，提示词模板 ID"),
				"rule_template_id": propInt("可选，文章规则模板 ID"),
				"category_id":      propInt("可选，文章分类 ID"),
				"auto_cover":       propBool("可选，是否自动配封面图"),
				"idempotency_key":  propString("可选，幂等请求键(如 gen-article-20260501-01)，防止重试重复扣费"),
			}),
			Annotations: annWrite(false, true, false),
			Execute: func(tctx ToolContext, args map[string]any) CallToolResult {
				idemKey := argString(args, "idempotency_key")
				payload := bodyWithoutKeys(args, "idempotency_key")
				status, body, err := tctx.Dispatcher.CallPortal(tctx.Ctx, tctx.SrcReq, http.MethodPost, "/articles/generate-async", nil, payload, idemKey)
				return formatHTTPResult(status, body, err)
			},
		},
		{
			Name:        "approve_article",
			Module:      "articles",
			ReadOnly:    false,
			Description: "审核通过指定文章，使其进入可发布状态 (POST /articles/:id/approve)。",
			InputSchema: schemaObj(map[string]any{
				"id": propInt("文章 ID"),
			}, "id"),
			Annotations: annWrite(false, true, false),
			Execute: func(tctx ToolContext, args map[string]any) CallToolResult {
				id, err := requirePositiveID(args, "id")
				if err != nil {
					return errorToolResult(err.Error())
				}
				status, body, err := tctx.Dispatcher.CallPortal(tctx.Ctx, tctx.SrcReq, http.MethodPost, "/articles/"+id+"/approve", nil, nil, "")
				return formatHTTPResult(status, body, err)
			},
		},
		{
			Name:        "check_articles_image_status",
			Module:      "articles",
			ReadOnly:    true,
			Description: "批量检查文章配图任务是否已全部就绪(发布前门禁核验) (GET /articles/image-status)。",
			InputSchema: schemaObj(map[string]any{
				"ids": propString("逗号分隔的文章 ID 列表，例如 '101,102'"),
			}, "ids"),
			Annotations: annReadOnly(),
			Execute: func(tctx ToolContext, args map[string]any) CallToolResult {
				ids := argString(args, "ids")
				if ids == "" {
					return errorToolResult("ids is required")
				}
				status, body, err := tctx.Dispatcher.CallPortal(tctx.Ctx, tctx.SrcReq, http.MethodGet, "/articles/image-status", map[string]string{"ids": ids}, nil, "")
				return formatHTTPResult(status, body, err)
			},
		},
		{
			Name:        "list_batch_tasks",
			Module:      "articles",
			ReadOnly:    true,
			Description: "查询批量文章生成与分发任务列表 (GET /batch-tasks)。",
			InputSchema: schemaObj(map[string]any{
				"page":      propInt("页码"),
				"page_size": propInt("每页条数"),
				"status":    propString("可选，任务状态"),
			}),
			Annotations: annReadOnly(),
			Execute: func(tctx ToolContext, args map[string]any) CallToolResult {
				q := paginationQuery(args, "status")
				status, body, err := tctx.Dispatcher.CallPortal(tctx.Ctx, tctx.SrcReq, http.MethodGet, "/batch-tasks", q, nil, "")
				return formatHTTPResult(status, body, err)
			},
		},
		{
			Name:        "get_batch_task",
			Module:      "articles",
			ReadOnly:    true,
			Description: "获取单条批量任务的执行进度与产出文章列表 (GET /batch-tasks/:id)。",
			InputSchema: schemaObj(map[string]any{
				"id": propInt("批量任务 ID"),
			}, "id"),
			Annotations: annReadOnly(),
			Execute: func(tctx ToolContext, args map[string]any) CallToolResult {
				id, err := requirePositiveID(args, "id")
				if err != nil {
					return errorToolResult(err.Error())
				}
				status, body, err := tctx.Dispatcher.CallPortal(tctx.Ctx, tctx.SrcReq, http.MethodGet, "/batch-tasks/"+id, nil, nil, "")
				return formatHTTPResult(status, body, err)
			},
		},

		// ════════════════════════════════════════════════════════════════
		// Module: gallery (4 tools)
		// ════════════════════════════════════════════════════════════════
		{
			Name:        "list_gallery_images",
			Module:      "gallery",
			ReadOnly:    true,
			Description: "分页查询企业图库图片素材，支持按分类或关键词过滤 (GET /gallery)。",
			InputSchema: schemaObj(map[string]any{
				"page":        propInt("页码"),
				"page_size":   propInt("每页条数"),
				"category_id": propInt("图库分类 ID"),
				"keyword":     propString("图片名称或标注关键词"),
			}),
			Annotations: annReadOnly(),
			Execute: func(tctx ToolContext, args map[string]any) CallToolResult {
				q := paginationQuery(args, "category_id", "keyword")
				status, body, err := tctx.Dispatcher.CallPortal(tctx.Ctx, tctx.SrcReq, http.MethodGet, "/gallery", q, nil, "")
				return formatHTTPResult(status, body, err)
			},
		},
		{
			Name:        "register_gallery_image_url",
			Module:      "gallery",
			ReadOnly:    false,
			Description: "通过远程图片 URL 登记保存到企业图库 (POST /gallery/register-url)。",
			InputSchema: schemaObj(map[string]any{
				"url":         propString("图片 URL"),
				"name":        propString("可选，图片名称"),
				"category_id": propInt("可选，图库分类 ID"),
			}, "url"),
			Annotations: annWrite(false, false, true),
			Execute: func(tctx ToolContext, args map[string]any) CallToolResult {
				if argString(args, "url") == "" {
					return errorToolResult("url is required")
				}
				status, body, err := tctx.Dispatcher.CallPortal(tctx.Ctx, tctx.SrcReq, http.MethodPost, "/gallery/register-url", nil, args, "")
				return formatHTTPResult(status, body, err)
			},
		},
		{
			Name:        "submit_ai_image_job",
			Module:      "gallery",
			ReadOnly:    false,
			Description: "提交异步 AI 生图任务(消耗算力值，建议传 idempotency_key 防重复提交) (POST /gallery/ai-image-jobs)。",
			InputSchema: schemaObj(map[string]any{
				"prompt":          propString("生图提示词描述"),
				"style":           propString("可选，画面风格"),
				"size":            propString("可选，尺寸比例"),
				"category_id":     propInt("可选，归档图库分类 ID"),
				"count":           propInt("可选，生成张数"),
				"idempotency_key": propString("可选，幂等请求键"),
			}, "prompt"),
			Annotations: annWrite(false, true, false),
			Execute: func(tctx ToolContext, args map[string]any) CallToolResult {
				if argString(args, "prompt") == "" {
					return errorToolResult("prompt is required")
				}
				idemKey := argString(args, "idempotency_key")
				payload := bodyWithoutKeys(args, "idempotency_key")
				status, body, err := tctx.Dispatcher.CallPortal(tctx.Ctx, tctx.SrcReq, http.MethodPost, "/gallery/ai-image-jobs", nil, payload, idemKey)
				return formatHTTPResult(status, body, err)
			},
		},
		{
			Name:        "get_ai_image_job",
			Module:      "gallery",
			ReadOnly:    true,
			Description: "查询异步 AI 生图任务的进度与生成图片结果 (GET /gallery/ai-image-jobs/:id)。",
			InputSchema: schemaObj(map[string]any{
				"id": propInt("生图任务 ID"),
			}, "id"),
			Annotations: annReadOnly(),
			Execute: func(tctx ToolContext, args map[string]any) CallToolResult {
				id, err := requirePositiveID(args, "id")
				if err != nil {
					return errorToolResult(err.Error())
				}
				status, body, err := tctx.Dispatcher.CallPortal(tctx.Ctx, tctx.SrcReq, http.MethodGet, "/gallery/ai-image-jobs/"+id, nil, nil, "")
				return formatHTTPResult(status, body, err)
			},
		},

		// ════════════════════════════════════════════════════════════════
		// Module: publish (9 tools)
		// ════════════════════════════════════════════════════════════════
		{
			Name:        "list_selfmedia_accounts",
			Module:      "publish",
			ReadOnly:    true,
			Description: "列出企业已绑定的自媒体发布账号及登录健康状态 (GET /selfmedia/accounts)。",
			InputSchema: schemaObj(map[string]any{
				"platform": propString("可选，按平台代码筛选"),
				"status":   propString("可选，按账号状态筛选"),
			}),
			Annotations: annReadOnly(),
			Execute: func(tctx ToolContext, args map[string]any) CallToolResult {
				q := paginationQuery(args, "platform", "status")
				status, body, err := tctx.Dispatcher.CallPortal(tctx.Ctx, tctx.SrcReq, http.MethodGet, "/selfmedia/accounts", q, nil, "")
				return formatHTTPResult(status, body, err)
			},
		},
		{
			Name:        "check_selfmedia_account_health",
			Module:      "publish",
			ReadOnly:    false,
			Description: "主动检测指定自媒体账号的登录态/Cookie 是否健康有效(发文前推荐先核验) (POST /selfmedia/accounts/:id/check)。",
			InputSchema: schemaObj(map[string]any{
				"account_id": propInt("自媒体账号 ID"),
			}, "account_id"),
			Annotations: annWrite(false, true, true),
			Execute: func(tctx ToolContext, args map[string]any) CallToolResult {
				accountID, err := requirePositiveID(args, "account_id")
				if err != nil {
					return errorToolResult(err.Error())
				}
				status, body, err := tctx.Dispatcher.CallPortal(tctx.Ctx, tctx.SrcReq, http.MethodPost, "/selfmedia/accounts/"+accountID+"/check", nil, nil, "")
				return formatHTTPResult(status, body, err)
			},
		},
		{
			Name:        "list_selfmedia_records",
			Module:      "publish",
			ReadOnly:    true,
			Description: "查询自媒体发布记录。发起任何真实发布前务必调用此工具确认该文章未在目标账号发布过 (GET /selfmedia/records)。",
			InputSchema: schemaObj(map[string]any{
				"page":       propInt("页码"),
				"page_size":  propInt("每页条数"),
				"status":     propString("可选，状态过滤(pending/running/success/failed/unknown)"),
				"platform":   propString("可选，平台代码"),
				"article_id": propInt("可选，按文章 ID 过滤查重"),
				"account_id": propInt("可选，按账号 ID 过滤查重"),
			}),
			Annotations: annReadOnly(),
			Execute: func(tctx ToolContext, args map[string]any) CallToolResult {
				q := paginationQuery(args, "status", "platform", "article_id", "account_id")
				status, body, err := tctx.Dispatcher.CallPortal(tctx.Ctx, tctx.SrcReq, http.MethodGet, "/selfmedia/records", q, nil, "")
				return formatHTTPResult(status, body, err)
			},
		},
		{
			Name:        "get_selfmedia_record",
			Module:      "publish",
			ReadOnly:    true,
			Description: "查询单条自媒体发布记录的实时状态、发布结果链接(post_url)与失败诊断信息 (GET /selfmedia/records/:id)。",
			InputSchema: schemaObj(map[string]any{
				"record_id": propInt("发布记录 ID"),
			}, "record_id"),
			Annotations: annReadOnly(),
			Execute: func(tctx ToolContext, args map[string]any) CallToolResult {
				recordID, err := requirePositiveID(args, "record_id")
				if err != nil {
					return errorToolResult(err.Error())
				}
				status, body, err := tctx.Dispatcher.CallPortal(tctx.Ctx, tctx.SrcReq, http.MethodGet, "/selfmedia/records/"+recordID, nil, nil, "")
				return formatHTTPResult(status, body, err)
			},
		},
		{
			Name:        "dry_run_selfmedia_publish",
			Module:      "publish",
			ReadOnly:    false,
			Description: "对指定自媒体账号执行安全试跑填表(停在最终提交按钮之前，不会真实对外发文) (POST /selfmedia/accounts/:id/dry-run)。",
			InputSchema: schemaObj(map[string]any{
				"account_id": propInt("自媒体账号 ID"),
				"article_id": propInt("要测试填表的文章 ID"),
			}, "account_id", "article_id"),
			Annotations: annWrite(false, false, true),
			Execute: func(tctx ToolContext, args map[string]any) CallToolResult {
				accountID, err := requirePositiveID(args, "account_id")
				if err != nil {
					return errorToolResult(err.Error())
				}
				payload := bodyWithoutKeys(args, "account_id")
				status, body, err := tctx.Dispatcher.CallPortal(tctx.Ctx, tctx.SrcReq, http.MethodPost, "/selfmedia/accounts/"+accountID+"/dry-run", nil, payload, "")
				return formatHTTPResult(status, body, err)
			},
		},
		{
			Name:        "dispatch_selfmedia_publish",
			Module:      "publish",
			ReadOnly:    false,
			Description: "[高风险/不可逆外部操作] 派发自媒体真实发文任务。调用前必须: (1)先查 list_selfmedia_records 确认未发过; (2)先核验文章配图就绪; (3)务必传入唯一 idempotency_key 防止重复发文 (POST /selfmedia/dispatch)。",
			InputSchema: schemaObj(map[string]any{
				"article_ids":     propIntArray("要发布的文章 ID 列表"),
				"account_ids":     propIntArray("目标自媒体账号 ID 列表"),
				"schedule_at":     propString("可选，定时发布时间(RFC3339)"),
				"idempotency_key": propString("强烈建议传入唯一幂等键(如 sm-pub-art101-acc5)，防止网络重试导致重复发文"),
			}, "article_ids", "account_ids"),
			Annotations: annWrite(true, true, true),
			Execute: func(tctx ToolContext, args map[string]any) CallToolResult {
				idemKey := argString(args, "idempotency_key")
				payload := bodyWithoutKeys(args, "idempotency_key")
				status, body, err := tctx.Dispatcher.CallPortal(tctx.Ctx, tctx.SrcReq, http.MethodPost, "/selfmedia/dispatch", nil, payload, idemKey)
				return formatHTTPResult(status, body, err)
			},
		},
		{
			Name:        "list_customsite_sites",
			Module:      "publish",
			ReadOnly:    true,
			Description: "列出企业已接入的自定义站点(WordPress / CMS / Webhook) (GET /customsite/sites)。",
			InputSchema: schemaObj(nil),
			Annotations: annReadOnly(),
			Execute: func(tctx ToolContext, args map[string]any) CallToolResult {
				status, body, err := tctx.Dispatcher.CallPortal(tctx.Ctx, tctx.SrcReq, http.MethodGet, "/customsite/sites", nil, nil, "")
				return formatHTTPResult(status, body, err)
			},
		},
		{
			Name:        "dispatch_customsite_publish",
			Module:      "publish",
			ReadOnly:    false,
			Description: "[高风险/不可逆外部操作] 将文章直发至企业自定义站点(WP/CMS/Webhook)。请务必传入 idempotency_key 防止重复推送 (POST /customsite/dispatch)。",
			InputSchema: schemaObj(map[string]any{
				"article_ids":     propIntArray("要发布的文章 ID 列表"),
				"site_ids":        propIntArray("目标自定义站点 ID 列表"),
				"idempotency_key": propString("强烈建议传入唯一幂等键，防止重复推送"),
			}, "article_ids", "site_ids"),
			Annotations: annWrite(true, true, true),
			Execute: func(tctx ToolContext, args map[string]any) CallToolResult {
				idemKey := argString(args, "idempotency_key")
				payload := bodyWithoutKeys(args, "idempotency_key")
				status, body, err := tctx.Dispatcher.CallPortal(tctx.Ctx, tctx.SrcReq, http.MethodPost, "/customsite/dispatch", nil, payload, idemKey)
				return formatHTTPResult(status, body, err)
			},
		},
		{
			Name:        "list_media_square_resources",
			Module:      "publish",
			ReadOnly:    true,
			Description: "检索媒体广场软文投放媒体资源与报价 (GET /media-square/resources)。",
			InputSchema: schemaObj(map[string]any{
				"page":      propInt("页码"),
				"page_size": propInt("每页条数"),
				"keyword":   propString("媒体名称关键词"),
				"category":  propString("媒体分类"),
			}),
			Annotations: annReadOnly(),
			Execute: func(tctx ToolContext, args map[string]any) CallToolResult {
				q := paginationQuery(args, "keyword", "category")
				status, body, err := tctx.Dispatcher.CallPortal(tctx.Ctx, tctx.SrcReq, http.MethodGet, "/media-square/resources", q, nil, "")
				return formatHTTPResult(status, body, err)
			},
		},
		{
			Name:        "place_media_square_order",
			Module:      "publish",
			ReadOnly:    false,
			Description: "[高风险/不可逆扣费与对外发文] 在媒体广场提交软文投放订单，将直接扣减企业钱包余额并推送外部媒体。必须先确认用户授权并传入唯一 idempotency_key (POST /media-square/orders)。",
			InputSchema: schemaObj(map[string]any{
				"article_id":      propInt("要投放的文章 ID"),
				"resource_ids":    propIntArray("选中的媒体资源 ID 列表"),
				"remark":          propString("可选，投放备注"),
				"idempotency_key": propString("强烈建议传入唯一幂等键，防止重复扣费下单"),
			}, "article_id", "resource_ids"),
			Annotations: annWrite(true, true, true),
			Execute: func(tctx ToolContext, args map[string]any) CallToolResult {
				idemKey := argString(args, "idempotency_key")
				payload := bodyWithoutKeys(args, "idempotency_key")
				status, body, err := tctx.Dispatcher.CallPortal(tctx.Ctx, tctx.SrcReq, http.MethodPost, "/media-square/orders", nil, payload, idemKey)
				return formatHTTPResult(status, body, err)
			},
		},
		{
			Name:        "list_station_group_subsites",
			Module:      "publish",
			ReadOnly:    true,
			Description: "查询分配给当前企业的站群子站列表 (GET /station-group/subsites)。",
			InputSchema: schemaObj(nil),
			Annotations: annReadOnly(),
			Execute: func(tctx ToolContext, args map[string]any) CallToolResult {
				status, body, err := tctx.Dispatcher.CallPortal(tctx.Ctx, tctx.SrcReq, http.MethodGet, "/station-group/subsites", nil, nil, "")
				return formatHTTPResult(status, body, err)
			},
		},

		// ════════════════════════════════════════════════════════════════
		// Module: sites (4 tools)
		// ════════════════════════════════════════════════════════════════
		{
			Name:        "list_sites",
			Module:      "sites",
			ReadOnly:    true,
			Description: "查询企业 AI 官网站点列表与发布状态 (GET /sites)。",
			InputSchema: schemaObj(nil),
			Annotations: annReadOnly(),
			Execute: func(tctx ToolContext, args map[string]any) CallToolResult {
				status, body, err := tctx.Dispatcher.CallPortal(tctx.Ctx, tctx.SrcReq, http.MethodGet, "/sites", nil, nil, "")
				return formatHTTPResult(status, body, err)
			},
		},
		{
			Name:        "list_site_pages",
			Module:      "sites",
			ReadOnly:    true,
			Description: "查询指定企业 AI 官网的页面列表与路由结构 (GET /sites/:id/pages)。",
			InputSchema: schemaObj(map[string]any{
				"site_id": propInt("官网站点 ID"),
			}, "site_id"),
			Annotations: annReadOnly(),
			Execute: func(tctx ToolContext, args map[string]any) CallToolResult {
				siteID, err := requirePositiveID(args, "site_id")
				if err != nil {
					return errorToolResult(err.Error())
				}
				status, body, err := tctx.Dispatcher.CallPortal(tctx.Ctx, tctx.SrcReq, http.MethodGet, "/sites/"+siteID+"/pages", nil, nil, "")
				return formatHTTPResult(status, body, err)
			},
		},
		{
			Name:        "list_leads",
			Module:      "sites",
			ReadOnly:    true,
			Description: "查询企业 AI 官网捕获的访客留资线索列表 (GET /leads)。",
			InputSchema: schemaObj(map[string]any{
				"page":      propInt("页码"),
				"page_size": propInt("每页条数"),
				"status":    propString("可选，线索跟进状态"),
				"keyword":   propString("可选，姓名/电话/内容搜索"),
			}),
			Annotations: annReadOnly(),
			Execute: func(tctx ToolContext, args map[string]any) CallToolResult {
				q := paginationQuery(args, "status", "keyword")
				status, body, err := tctx.Dispatcher.CallPortal(tctx.Ctx, tctx.SrcReq, http.MethodGet, "/leads", q, nil, "")
				return formatHTTPResult(status, body, err)
			},
		},
		{
			Name:        "list_chat_sessions",
			Module:      "sites",
			ReadOnly:    true,
			Description: "查询官网 AI 客服的访客对话会话列表 (GET /chat-sessions)。",
			InputSchema: schemaObj(map[string]any{
				"page":      propInt("页码"),
				"page_size": propInt("每页条数"),
			}),
			Annotations: annReadOnly(),
			Execute: func(tctx ToolContext, args map[string]any) CallToolResult {
				q := paginationQuery(args)
				status, body, err := tctx.Dispatcher.CallPortal(tctx.Ctx, tctx.SrcReq, http.MethodGet, "/chat-sessions", q, nil, "")
				return formatHTTPResult(status, body, err)
			},
		},

		// ════════════════════════════════════════════════════════════════
		// Module: metric (5 tools)
		// ════════════════════════════════════════════════════════════════
		{
			Name:        "get_metric_dashboard_summary",
			Module:      "metric",
			ReadOnly:    true,
			Description: "获取 GEO AI 测效果看板核心指标汇总(品牌提及率、首推率、引用信源占比) (GET /metric/dashboard/summary)。",
			InputSchema: schemaObj(map[string]any{
				"days":     propInt("可选，统计天数窗口(如 7/30)"),
				"platform": propString("可选，按 AI 平台筛选"),
			}),
			Annotations: annReadOnly(),
			Execute: func(tctx ToolContext, args map[string]any) CallToolResult {
				q := paginationQuery(args, "days", "platform")
				status, body, err := tctx.Dispatcher.CallPortal(tctx.Ctx, tctx.SrcReq, http.MethodGet, "/metric/dashboard/summary", q, nil, "")
				return formatHTTPResult(status, body, err)
			},
		},
		{
			Name:        "get_metric_platform_trend",
			Module:      "metric",
			ReadOnly:    true,
			Description: "获取各 AI 搜索平台(豆包/DeepSeek/Kimi/元宝等)品牌可见度趋势曲线 (GET /metric/dashboard/platform-trend)。",
			InputSchema: schemaObj(map[string]any{
				"days": propInt("可选，统计天数窗口"),
			}),
			Annotations: annReadOnly(),
			Execute: func(tctx ToolContext, args map[string]any) CallToolResult {
				q := paginationQuery(args, "days")
				status, body, err := tctx.Dispatcher.CallPortal(tctx.Ctx, tctx.SrcReq, http.MethodGet, "/metric/dashboard/platform-trend", q, nil, "")
				return formatHTTPResult(status, body, err)
			},
		},
		{
			Name:        "list_metric_tasks",
			Module:      "metric",
			ReadOnly:    true,
			Description: "查询企业 GEO AI 测效果评测任务列表 (GET /metric/tasks)。",
			InputSchema: schemaObj(map[string]any{
				"page":      propInt("页码"),
				"page_size": propInt("每页条数"),
				"status":    propString("可选，任务状态过滤"),
			}),
			Annotations: annReadOnly(),
			Execute: func(tctx ToolContext, args map[string]any) CallToolResult {
				q := paginationQuery(args, "status")
				status, body, err := tctx.Dispatcher.CallPortal(tctx.Ctx, tctx.SrcReq, http.MethodGet, "/metric/tasks", q, nil, "")
				return formatHTTPResult(status, body, err)
			},
		},
		{
			Name:        "get_metric_task",
			Module:      "metric",
			ReadOnly:    true,
			Description: "获取单个 GEO 测效果评测任务的详细得分与逐题问答表现 (GET /metric/tasks/:id)。",
			InputSchema: schemaObj(map[string]any{
				"id": propInt("评测任务 ID"),
			}, "id"),
			Annotations: annReadOnly(),
			Execute: func(tctx ToolContext, args map[string]any) CallToolResult {
				id, err := requirePositiveID(args, "id")
				if err != nil {
					return errorToolResult(err.Error())
				}
				status, body, err := tctx.Dispatcher.CallPortal(tctx.Ctx, tctx.SrcReq, http.MethodGet, "/metric/tasks/"+id, nil, nil, "")
				return formatHTTPResult(status, body, err)
			},
		},
		{
			Name:        "create_metric_task",
			Module:      "metric",
			ReadOnly:    false,
			Description: "创建新的 GEO AI 测效果评测任务(不会自动启动扣费，建议传 idempotency_key) (POST /metric/tasks)。",
			InputSchema: schemaObj(map[string]any{
				"name":            propString("任务名称"),
				"brand_name":      propString("主测品牌名称"),
				"competitors":     propStringArray("可选，竞品品牌列表"),
				"platforms":       propStringArray("可选，目标 AI 平台代码列表"),
				"questions":       propStringArray("可选，自定义测试问题列表"),
				"idempotency_key": propString("可选，幂等请求键"),
			}, "name", "brand_name"),
			Annotations: annWrite(false, true, false),
			Execute: func(tctx ToolContext, args map[string]any) CallToolResult {
				if argString(args, "name") == "" || argString(args, "brand_name") == "" {
					return errorToolResult("name and brand_name are required")
				}
				idemKey := argString(args, "idempotency_key")
				payload := bodyWithoutKeys(args, "idempotency_key")
				status, body, err := tctx.Dispatcher.CallPortal(tctx.Ctx, tctx.SrcReq, http.MethodPost, "/metric/tasks", nil, payload, idemKey)
				return formatHTTPResult(status, body, err)
			},
		},

		// ════════════════════════════════════════════════════════════════
		// Module: meta (Layer 2 dynamic discovery & controlled caller — always enabled)
		// ════════════════════════════════════════════════════════════════
		{
			Name:        "portal_discover_endpoints",
			Module:      "meta",
			ReadOnly:    true,
			Description: "动态检索 GEO 企业门户全部 REST API 目录(涵盖 20 个模块)。当 Layer 1 语义工具未覆盖某个长尾接口时，先用此工具查出准确的 method/path/参数提示，再配合 portal_call_api 调用。",
			InputSchema: schemaObj(map[string]any{
				"module":  propString("可选，按模块过滤(workspace/org_members/knowledge/keywords/templates/articles/batch/gallery/selfmedia/media_square/customsite/station_group/automation/sites/leads_chat/metric/douyin_life/wallet/wechat_ops/desktop)"),
				"keyword": propString("可选，按路径或中文功能描述模糊检索"),
				"method":  propString("可选，按 HTTP 方法过滤(GET/POST/PUT/PATCH/DELETE)"),
				"limit":   propInt("可选，最大返回条数，默认 30，上限 100"),
			}),
			Annotations: annReadOnly(),
			Execute: func(tctx ToolContext, args map[string]any) CallToolResult {
				limit := 30
				if v, ok := argInt64(args, "limit"); ok && v > 0 {
					limit = int(v)
				}
				entries := SearchCatalog(
					argString(args, "module"),
					argString(args, "keyword"),
					argString(args, "method"),
					tctx.IsReadOnly,
					limit,
				)
				return jsonToolResult(map[string]any{
					"count":     len(entries),
					"read_only": tctx.IsReadOnly,
					"endpoints": entries,
				})
			},
		},
		{
			Name:        "portal_call_api",
			Module:      "meta",
			ReadOnly:    true, // Exposed to org_user for read-only GET calls; write methods blocked below + by PortalReadOnlyGuard.
			Description: "受控调用任意企业门户 API (/api/v1/portal/*)。禁止访问 /api-keys 及交互式 WebSocket viewer 端点；写操作受角色权限与租户门禁约束，高风险写操作请务必传 idempotency_key。",
			InputSchema: schemaObj(map[string]any{
				"method":          propString("HTTP 方法: GET, POST, PUT, PATCH, DELETE"),
				"path":            propString("相对 /api/v1/portal 的路径，例如 '/articles/123' 或 '/prompts'"),
				"query":           propObject("可选，URL 查询参数键值对(字符串值)"),
				"body":            propObject("可选，JSON 请求体对象"),
				"idempotency_key": propString("可选，高风险写操作的幂等请求键"),
			}, "method", "path"),
			Annotations: annWrite(true, false, true),
			Execute: func(tctx ToolContext, args map[string]any) CallToolResult {
				method := strings.ToUpper(argString(args, "method"))
				path := argString(args, "path")
				if method == "" || path == "" {
					return errorToolResult("method and path are required")
				}
				if tctx.IsReadOnly && method != http.MethodGet && method != http.MethodHead {
					return errorToolResult(fmt.Sprintf("permission denied: read-only member (org_user) cannot execute %s via portal_call_api", method))
				}

				var query map[string]string
				if rawQ, ok := args["query"].(map[string]any); ok && len(rawQ) > 0 {
					query = make(map[string]string, len(rawQ))
					for k, v := range rawQ {
						if v == nil {
							continue
						}
						query[k] = fmt.Sprintf("%v", v)
					}
				}

				var reqBody any
				if b, ok := args["body"]; ok && b != nil {
					reqBody = b
				}
				idemKey := argString(args, "idempotency_key")

				status, body, err := tctx.Dispatcher.CallPortal(tctx.Ctx, tctx.SrcReq, method, path, query, reqBody, idemKey)
				return formatHTTPResult(status, body, err)
			},
		},
	}
}
