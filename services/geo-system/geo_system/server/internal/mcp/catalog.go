package mcp

import "strings"

// EndpointEntry describes a single Portal API endpoint exposed for dynamic discovery.
type EndpointEntry struct {
	Method          string `json:"method"`
	Path            string `json:"path"`
	Module          string `json:"module"`
	Summary         string `json:"summary"`
	ReadOnly        bool   `json:"read_only"`
	RiskLevel       string `json:"risk_level"` // "low", "medium", "high"
	InteractiveOnly bool   `json:"interactive_only,omitempty"`
	ParamsHint      string `json:"params_hint,omitempty"`
}

var portalEndpointCatalog = []EndpointEntry{
	// ── workspace ──
	{Method: "GET", Path: "/me", Module: "workspace", Summary: "获取当前登录用户信息与功能开关", ReadOnly: true, RiskLevel: "low"},
	{Method: "GET", Path: "/org/me", Module: "workspace", Summary: "获取当前企业资料与认证状态", ReadOnly: true, RiskLevel: "low"},
	{Method: "PUT", Path: "/org/me", Module: "workspace", Summary: "更新企业基础资料", ReadOnly: false, RiskLevel: "medium", ParamsHint: "body: name, industry, description, logo_url, contact_*"},
	{Method: "POST", Path: "/org/me/cert", Module: "workspace", Summary: "提交企业实名认证资料", ReadOnly: false, RiskLevel: "high", ParamsHint: "body: cert_payload"},
	{Method: "POST", Path: "/cert/upload", Module: "workspace", Summary: "上传企业认证证件图片(multipart)", ReadOnly: false, RiskLevel: "medium", InteractiveOnly: true, ParamsHint: "multipart/form-data: file"},
	{Method: "GET", Path: "/dashboard/summary", Module: "workspace", Summary: "获取首页核心 KPI 汇总(知识库/文章/累计发布)", ReadOnly: true, RiskLevel: "low"},
	{Method: "GET", Path: "/dashboard/home-overview", Module: "workspace", Summary: "获取门户首页完整工作台概览", ReadOnly: true, RiskLevel: "low"},
	{Method: "GET", Path: "/announcements", Module: "workspace", Summary: "获取企业可见公告收件箱", ReadOnly: true, RiskLevel: "low"},
	{Method: "POST", Path: "/announcements/:id/popped", Module: "workspace", Summary: "标记公告已弹窗", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "POST", Path: "/announcements/:id/dismiss", Module: "workspace", Summary: "关闭/不再提示指定公告", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "GET", Path: "/llm-models", Module: "workspace", Summary: "查询平台可选 LLM 模型列表", ReadOnly: true, RiskLevel: "low"},
	{Method: "POST", Path: "/llm-model", Module: "workspace", Summary: "切换企业默认选用的 LLM 模型", ReadOnly: false, RiskLevel: "medium", ParamsHint: "body: model_id (0=平台默认)"},
	{Method: "GET", Path: "/ai-helpers/readiness", Module: "workspace", Summary: "检查企业资料与知识库 AI 就绪度", ReadOnly: true, RiskLevel: "low"},
	{Method: "POST", Path: "/ai-helpers/business-hint", Module: "workspace", Summary: "AI 生成企业业务线索短文案", ReadOnly: false, RiskLevel: "low", ParamsHint: "body: context/hint"},
	{Method: "GET", Path: "/me/storefront-status", Module: "workspace", Summary: "探测 AI 官网功能开通状态与 CNAME 靶点", ReadOnly: true, RiskLevel: "low"},

	// ── org_members ──
	{Method: "GET", Path: "/users", Module: "org_members", Summary: "查询企业成员列表", ReadOnly: true, RiskLevel: "low"},
	{Method: "POST", Path: "/users", Module: "org_members", Summary: "创建企业成员账号", ReadOnly: false, RiskLevel: "high", ParamsHint: "body: username, password, role, nickname"},
	{Method: "PATCH", Path: "/users/:id/status", Module: "org_members", Summary: "启用或停用企业成员", ReadOnly: false, RiskLevel: "high", ParamsHint: "path: id; body: status"},
	{Method: "POST", Path: "/users/:id/reset-password", Module: "org_members", Summary: "重置企业成员密码", ReadOnly: false, RiskLevel: "high", ParamsHint: "path: id; body: password"},

	// ── knowledge ──
	{Method: "GET", Path: "/knowledge", Module: "knowledge", Summary: "分页查询企业知识库条目", ReadOnly: true, RiskLevel: "low", ParamsHint: "query: page, page_size, keyword, category_id"},
	{Method: "POST", Path: "/knowledge", Module: "knowledge", Summary: "创建知识库文本条目", ReadOnly: false, RiskLevel: "low", ParamsHint: "body: title, content, category_id, visibility"},
	{Method: "POST", Path: "/knowledge/seed-defaults", Module: "knowledge", Summary: "一键初始化默认知识库模板", ReadOnly: false, RiskLevel: "low"},
	{Method: "POST", Path: "/knowledge/upload", Module: "knowledge", Summary: "上传文档导入知识库(multipart)", ReadOnly: false, RiskLevel: "medium", InteractiveOnly: true, ParamsHint: "multipart/form-data: file, category_id"},
	{Method: "POST", Path: "/knowledge/import-url", Module: "knowledge", Summary: "抓取网页正文导入知识库", ReadOnly: false, RiskLevel: "medium", ParamsHint: "body: url, category_id, title"},
	{Method: "GET", Path: "/knowledge/:id", Module: "knowledge", Summary: "获取单条知识库详情", ReadOnly: true, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "PUT", Path: "/knowledge/:id", Module: "knowledge", Summary: "更新知识库条目", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id; body: title, content, category_id"},
	{Method: "PATCH", Path: "/knowledge/:id/visibility", Module: "knowledge", Summary: "修改知识库条目可见性", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id; body: visibility"},
	{Method: "DELETE", Path: "/knowledge/:id", Module: "knowledge", Summary: "删除单条知识库条目", ReadOnly: false, RiskLevel: "medium", ParamsHint: "path: id"},
	{Method: "POST", Path: "/knowledge/bulk-delete", Module: "knowledge", Summary: "批量删除知识库条目", ReadOnly: false, RiskLevel: "high", ParamsHint: "body: ids[]"},
	{Method: "POST", Path: "/knowledge/move-category", Module: "knowledge", Summary: "批量移动知识库分类", ReadOnly: false, RiskLevel: "low", ParamsHint: "body: ids[], category_id"},
	{Method: "POST", Path: "/knowledge/search", Module: "knowledge", Summary: "语义检索企业知识库(向量+关键词召回)", ReadOnly: true, RiskLevel: "low", ParamsHint: "body: query, top_k, category_id"},
	{Method: "POST", Path: "/knowledge/rebuild", Module: "knowledge", Summary: "异步重建知识库向量索引", ReadOnly: false, RiskLevel: "medium"},
	{Method: "GET", Path: "/knowledge/rebuild/status", Module: "knowledge", Summary: "查询知识库向量重建进度", ReadOnly: true, RiskLevel: "low"},
	{Method: "GET", Path: "/knowledge/eval-cases", Module: "knowledge", Summary: "列出知识库召回评测用例", ReadOnly: true, RiskLevel: "low"},
	{Method: "POST", Path: "/knowledge/eval-cases", Module: "knowledge", Summary: "保存知识库召回评测用例", ReadOnly: false, RiskLevel: "low"},
	{Method: "DELETE", Path: "/knowledge/eval-cases/:id", Module: "knowledge", Summary: "删除知识库召回评测用例", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "POST", Path: "/knowledge/eval-run", Module: "knowledge", Summary: "运行知识库召回评测", ReadOnly: false, RiskLevel: "low"},
	{Method: "GET", Path: "/knowledge-categories", Module: "knowledge", Summary: "列出知识库分类", ReadOnly: true, RiskLevel: "low"},
	{Method: "POST", Path: "/knowledge-categories", Module: "knowledge", Summary: "新建知识库分类", ReadOnly: false, RiskLevel: "low", ParamsHint: "body: name"},
	{Method: "PUT", Path: "/knowledge-categories/:id", Module: "knowledge", Summary: "修改知识库分类", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id; body: name"},
	{Method: "DELETE", Path: "/knowledge-categories/:id", Module: "knowledge", Summary: "删除知识库分类", ReadOnly: false, RiskLevel: "medium", ParamsHint: "path: id"},
	{Method: "GET", Path: "/knowledge/questionnaire", Module: "knowledge", Summary: "获取当前企业知识库问卷", ReadOnly: true, RiskLevel: "low"},
	{Method: "GET", Path: "/knowledge/questionnaire/history", Module: "knowledge", Summary: "获取知识库问卷历史记录", ReadOnly: true, RiskLevel: "low"},
	{Method: "GET", Path: "/knowledge/questionnaire/:id", Module: "knowledge", Summary: "获取指定知识库问卷详情", ReadOnly: true, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "POST", Path: "/knowledge/questionnaire/renew", Module: "knowledge", Summary: "新建一轮知识库问卷", ReadOnly: false, RiskLevel: "low"},
	{Method: "PUT", Path: "/knowledge/questionnaire/:id/answers", Module: "knowledge", Summary: "保存问卷回答", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id; body: answers"},
	{Method: "POST", Path: "/knowledge/questionnaire/:id/optional-questions", Module: "knowledge", Summary: "AI 生成问卷补充选答题", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "POST", Path: "/knowledge/questionnaire/:id/submit", Module: "knowledge", Summary: "提交知识库问卷", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "POST", Path: "/knowledge/questionnaire/:id/assemble", Module: "knowledge", Summary: "AI 按问卷拼装知识草稿", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "PUT", Path: "/knowledge/questionnaire/:id/drafts", Module: "knowledge", Summary: "保存问卷生成的知识草稿", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id; body: drafts"},
	{Method: "POST", Path: "/knowledge/questionnaire/:id/confirm", Module: "knowledge", Summary: "确认问卷草稿并正式入库", ReadOnly: false, RiskLevel: "medium", ParamsHint: "path: id"},

	// ── keywords ──
	{Method: "GET", Path: "/keyword-groups", Module: "keywords", Summary: "查询关键词矩阵词组列表", ReadOnly: true, RiskLevel: "low", ParamsHint: "query: page, page_size, keyword"},
	{Method: "POST", Path: "/keyword-groups", Module: "keywords", Summary: "创建关键词矩阵词组", ReadOnly: false, RiskLevel: "low", ParamsHint: "body: name, core_words, region_words, intent_words"},
	{Method: "GET", Path: "/keyword-groups/:id", Module: "keywords", Summary: "获取关键词词组详情", ReadOnly: true, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "PUT", Path: "/keyword-groups/:id", Module: "keywords", Summary: "更新关键词词组", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "DELETE", Path: "/keyword-groups/:id", Module: "keywords", Summary: "删除关键词词组", ReadOnly: false, RiskLevel: "medium", ParamsHint: "path: id"},
	{Method: "POST", Path: "/keyword-groups/bulk-delete", Module: "keywords", Summary: "批量删除关键词词组", ReadOnly: false, RiskLevel: "high", ParamsHint: "body: ids[]"},
	{Method: "POST", Path: "/keyword-groups/:id/expand", Module: "keywords", Summary: "触发关键词词组 AI 拓词", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "POST", Path: "/keyword-groups/:id/refresh-expand", Module: "keywords", Summary: "重新刷新关键词词组拓词结果", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "GET", Path: "/keyword-groups/:id/expand-status", Module: "keywords", Summary: "查询关键词拓词任务状态", ReadOnly: true, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "POST", Path: "/keyword-groups/ai-generate", Module: "keywords", Summary: "AI 一键生成关键词词组", ReadOnly: false, RiskLevel: "low", ParamsHint: "body: prompt/business_desc"},
	{Method: "GET", Path: "/keyword-targets", Module: "keywords", Summary: "查询关键词覆盖目标列表", ReadOnly: true, RiskLevel: "low"},
	{Method: "POST", Path: "/keyword-targets", Module: "keywords", Summary: "创建单条关键词覆盖目标", ReadOnly: false, RiskLevel: "low"},
	{Method: "POST", Path: "/keyword-targets/batch", Module: "keywords", Summary: "批量创建关键词覆盖目标", ReadOnly: false, RiskLevel: "low"},
	{Method: "PUT", Path: "/keyword-targets/:id", Module: "keywords", Summary: "更新关键词覆盖目标", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "DELETE", Path: "/keyword-targets/:id", Module: "keywords", Summary: "删除关键词覆盖目标", ReadOnly: false, RiskLevel: "medium", ParamsHint: "path: id"},
	{Method: "POST", Path: "/keyword-targets/bulk-delete", Module: "keywords", Summary: "批量删除关键词覆盖目标", ReadOnly: false, RiskLevel: "high", ParamsHint: "body: ids[]"},
	{Method: "POST", Path: "/keyword-targets/generate", Module: "keywords", Summary: "AI 生成关键词覆盖目标", ReadOnly: false, RiskLevel: "low"},

	// ── templates ──
	{Method: "GET", Path: "/prompts", Module: "templates", Summary: "列出企业提示词模板", ReadOnly: true, RiskLevel: "low"},
	{Method: "POST", Path: "/prompts", Module: "templates", Summary: "创建提示词模板", ReadOnly: false, RiskLevel: "low"},
	{Method: "POST", Path: "/prompts/ai-generate", Module: "templates", Summary: "AI 生成提示词模板", ReadOnly: false, RiskLevel: "low"},
	{Method: "GET", Path: "/prompts/marketplace", Module: "templates", Summary: "浏览系统提示词模板广场", ReadOnly: true, RiskLevel: "low"},
	{Method: "GET", Path: "/prompts/marketplace-categories", Module: "templates", Summary: "查询模板广场分类", ReadOnly: true, RiskLevel: "low"},
	{Method: "GET", Path: "/prompts/shared-categories", Module: "templates", Summary: "查询共享提示词分类", ReadOnly: true, RiskLevel: "low"},
	{Method: "POST", Path: "/prompts/copy-from-marketplace", Module: "templates", Summary: "从模板广场复制到企业", ReadOnly: false, RiskLevel: "low"},
	{Method: "GET", Path: "/prompts/:id", Module: "templates", Summary: "获取提示词模板详情", ReadOnly: true, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "PUT", Path: "/prompts/:id", Module: "templates", Summary: "更新提示词模板", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "PATCH", Path: "/prompts/:id/enabled", Module: "templates", Summary: "启停提示词模板", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id; body: enabled"},
	{Method: "DELETE", Path: "/prompts/:id", Module: "templates", Summary: "删除提示词模板", ReadOnly: false, RiskLevel: "medium", ParamsHint: "path: id"},
	{Method: "POST", Path: "/prompts/bulk-delete", Module: "templates", Summary: "批量删除提示词模板", ReadOnly: false, RiskLevel: "high", ParamsHint: "body: ids[]"},
	{Method: "GET", Path: "/prompt-categories", Module: "templates", Summary: "查询提示词分类字典", ReadOnly: true, RiskLevel: "low"},
	{Method: "POST", Path: "/prompt-categories", Module: "templates", Summary: "创建提示词分类", ReadOnly: false, RiskLevel: "low"},
	{Method: "PUT", Path: "/prompt-categories/:id", Module: "templates", Summary: "重命名提示词分类", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "DELETE", Path: "/prompt-categories/:id", Module: "templates", Summary: "删除提示词分类", ReadOnly: false, RiskLevel: "medium", ParamsHint: "path: id"},
	{Method: "GET", Path: "/conversion-goals", Module: "templates", Summary: "查询转化目标列表", ReadOnly: true, RiskLevel: "low"},
	{Method: "POST", Path: "/conversion-goals", Module: "templates", Summary: "创建转化目标", ReadOnly: false, RiskLevel: "low"},
	{Method: "PUT", Path: "/conversion-goals/:id", Module: "templates", Summary: "更新转化目标", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "DELETE", Path: "/conversion-goals/:id", Module: "templates", Summary: "删除转化目标", ReadOnly: false, RiskLevel: "medium", ParamsHint: "path: id"},
	{Method: "POST", Path: "/conversion-goals/bulk-delete", Module: "templates", Summary: "批量删除转化目标", ReadOnly: false, RiskLevel: "high"},
	{Method: "POST", Path: "/conversion-goals/generate", Module: "templates", Summary: "AI 生成转化目标", ReadOnly: false, RiskLevel: "low"},
	{Method: "GET", Path: "/sensitive-templates", Module: "templates", Summary: "查询敏感话术禁用词模板列表", ReadOnly: true, RiskLevel: "low"},
	{Method: "POST", Path: "/sensitive-templates", Module: "templates", Summary: "创建敏感话术模板", ReadOnly: false, RiskLevel: "low"},
	{Method: "PUT", Path: "/sensitive-templates/:id", Module: "templates", Summary: "更新敏感话术模板", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "DELETE", Path: "/sensitive-templates/:id", Module: "templates", Summary: "删除敏感话术模板", ReadOnly: false, RiskLevel: "medium", ParamsHint: "path: id"},
	{Method: "GET", Path: "/article-rule-templates", Module: "templates", Summary: "查询文章规则模板列表", ReadOnly: true, RiskLevel: "low"},
	{Method: "POST", Path: "/article-rule-templates", Module: "templates", Summary: "创建文章规则模板", ReadOnly: false, RiskLevel: "low"},
	{Method: "PUT", Path: "/article-rule-templates/:id", Module: "templates", Summary: "更新文章规则模板", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "DELETE", Path: "/article-rule-templates/:id", Module: "templates", Summary: "删除文章规则模板", ReadOnly: false, RiskLevel: "medium", ParamsHint: "path: id"},
	{Method: "POST", Path: "/article-rule-categories", Module: "templates", Summary: "创建文章规则自定义分类", ReadOnly: false, RiskLevel: "low"},
	{Method: "PUT", Path: "/article-rule-categories/:id", Module: "templates", Summary: "重命名文章规则自定义分类", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "DELETE", Path: "/article-rule-categories/:id", Module: "templates", Summary: "删除文章规则自定义分类", ReadOnly: false, RiskLevel: "medium", ParamsHint: "path: id"},

	// ── articles ──
	{Method: "GET", Path: "/articles", Module: "articles", Summary: "分页查询文章列表(支持状态/分类/关键词筛选)", ReadOnly: true, RiskLevel: "low", ParamsHint: "query: page, page_size, status, keyword, category_id"},
	{Method: "POST", Path: "/articles", Module: "articles", Summary: "创建新文章草稿", ReadOnly: false, RiskLevel: "low", ParamsHint: "body: title, content, summary, category_id, cover_url"},
	{Method: "GET", Path: "/articles/:id", Module: "articles", Summary: "获取文章完整内容与状态", ReadOnly: true, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "PUT", Path: "/articles/:id", Module: "articles", Summary: "编辑更新文章内容", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id; body: title, content, summary, category_id"},
	{Method: "DELETE", Path: "/articles/:id", Module: "articles", Summary: "删除指定文章", ReadOnly: false, RiskLevel: "medium", ParamsHint: "path: id"},
	{Method: "POST", Path: "/articles/bulk-delete", Module: "articles", Summary: "批量删除文章", ReadOnly: false, RiskLevel: "high", ParamsHint: "body: ids[]"},
	{Method: "POST", Path: "/articles/set-category", Module: "articles", Summary: "批量设置文章分类", ReadOnly: false, RiskLevel: "low", ParamsHint: "body: ids[], category_id"},
	{Method: "POST", Path: "/articles/:id/confirm-generation", Module: "articles", Summary: "确认异步生成的文章内容", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "POST", Path: "/articles/:id/cover", Module: "articles", Summary: "设置文章封面图", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id; body: cover_url"},
	{Method: "POST", Path: "/articles/:id/summary", Module: "articles", Summary: "设置文章摘要", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id; body: summary"},
	{Method: "POST", Path: "/articles/:id/submit", Module: "articles", Summary: "提交文章审核", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "POST", Path: "/articles/:id/approve", Module: "articles", Summary: "审核通过文章(变为可发布状态)", ReadOnly: false, RiskLevel: "medium", ParamsHint: "path: id"},
	{Method: "POST", Path: "/articles/:id/reject", Module: "articles", Summary: "驳回文章审核", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id; body: reason"},
	{Method: "POST", Path: "/articles/:id/revert", Module: "articles", Summary: "撤回文章至草稿", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "POST", Path: "/articles/:id/auto-inline-images", Module: "articles", Summary: "为文章自动匹配并插入正文配图", ReadOnly: false, RiskLevel: "medium", ParamsHint: "path: id"},
	{Method: "GET", Path: "/articles/generation-capabilities", Module: "articles", Summary: "查询文章生成能力与可用配置", ReadOnly: true, RiskLevel: "low"},
	{Method: "POST", Path: "/articles/generate", Module: "articles", Summary: "SSE 流式生成文章(非 JSON,建议改用 generate-async)", ReadOnly: false, RiskLevel: "medium", InteractiveOnly: true},
	{Method: "POST", Path: "/articles/generate-async", Module: "articles", Summary: "提交后台异步 AI 文章生成任务(推荐)", ReadOnly: false, RiskLevel: "medium", ParamsHint: "body: keyword/title, keyword_group_id, prompt_id, rule_template_id, auto_cover"},
	{Method: "POST", Path: "/articles/ai-generate-title", Module: "articles", Summary: "AI 生成文章备选标题", ReadOnly: false, RiskLevel: "low", ParamsHint: "body: keyword, topic"},
	{Method: "GET", Path: "/articles/image-status", Module: "articles", Summary: "批量查询文章配图就绪状态(发布前门禁检查)", ReadOnly: true, RiskLevel: "low", ParamsHint: "query: ids (逗号分隔)"},
	{Method: "GET", Path: "/article-conversion-templates", Module: "articles", Summary: "查询文章转化模板列表", ReadOnly: true, RiskLevel: "low"},
	{Method: "POST", Path: "/articles/:id/short-video-script/generate", Module: "articles", Summary: "基于文章生成短视频口播脚本", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "GET", Path: "/articles/:id/short-video-script", Module: "articles", Summary: "获取文章关联的短视频脚本", ReadOnly: true, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "PUT", Path: "/articles/:id/short-video-script", Module: "articles", Summary: "更新文章短视频脚本", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "POST", Path: "/articles/shares", Module: "articles", Summary: "创建临时文章预览分享链接", ReadOnly: false, RiskLevel: "low", ParamsHint: "body: article_ids[]"},
	{Method: "GET", Path: "/articles/shares", Module: "articles", Summary: "查询已创建的文章分享链接列表", ReadOnly: true, RiskLevel: "low"},
	{Method: "GET", Path: "/article-categories", Module: "articles", Summary: "列出文章分类", ReadOnly: true, RiskLevel: "low"},
	{Method: "POST", Path: "/article-categories", Module: "articles", Summary: "新建文章分类", ReadOnly: false, RiskLevel: "low", ParamsHint: "body: name"},
	{Method: "PUT", Path: "/article-categories/:id", Module: "articles", Summary: "更新文章分类", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id; body: name"},
	{Method: "DELETE", Path: "/article-categories/:id", Module: "articles", Summary: "删除文章分类", ReadOnly: false, RiskLevel: "medium", ParamsHint: "path: id"},

	// ── batch ──
	{Method: "GET", Path: "/batch-tasks", Module: "batch", Summary: "查询批量生成/发布任务列表", ReadOnly: true, RiskLevel: "low", ParamsHint: "query: page, page_size, status"},
	{Method: "POST", Path: "/batch-tasks", Module: "batch", Summary: "创建批量文章生成任务", ReadOnly: false, RiskLevel: "high", ParamsHint: "body: keyword_group_id, count, prompt_id, auto_publish 等"},
	{Method: "POST", Path: "/batch-tasks/bulk", Module: "batch", Summary: "批量提交多个批量生成任务", ReadOnly: false, RiskLevel: "high"},
	{Method: "GET", Path: "/batch-tasks/:id", Module: "batch", Summary: "获取批量任务进度与明细", ReadOnly: true, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "GET", Path: "/batch-tasks/:id/publish-detail", Module: "batch", Summary: "获取批量任务的发布明细", ReadOnly: true, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "POST", Path: "/batch-tasks/:id/cancel", Module: "batch", Summary: "取消运行中或排队中的批量任务", ReadOnly: false, RiskLevel: "medium", ParamsHint: "path: id"},

	// ── gallery ──
	{Method: "GET", Path: "/gallery", Module: "gallery", Summary: "分页查询企业图库素材", ReadOnly: true, RiskLevel: "low", ParamsHint: "query: page, page_size, category_id, keyword"},
	{Method: "POST", Path: "/gallery/upload", Module: "gallery", Summary: "上传本地图片到图库(multipart)", ReadOnly: false, RiskLevel: "low", InteractiveOnly: true, ParamsHint: "multipart/form-data: file, category_id"},
	{Method: "POST", Path: "/gallery/register-url", Module: "gallery", Summary: "通过远程图片 URL 登记到图库", ReadOnly: false, RiskLevel: "low", ParamsHint: "body: url, name, category_id"},
	{Method: "PATCH", Path: "/gallery/:id/name", Module: "gallery", Summary: "重命名图库图片", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id; body: name"},
	{Method: "POST", Path: "/gallery/:id/annotate", Module: "gallery", Summary: "触发多模态 AI 图片自动标注", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "PUT", Path: "/gallery/:id/annotation", Module: "gallery", Summary: "人工保存/修改图片标注描述", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id; body: annotation"},
	{Method: "PUT", Path: "/gallery/auto-annotate", Module: "gallery", Summary: "设置图库上传后自动标注开关", ReadOnly: false, RiskLevel: "low", ParamsHint: "body: enabled"},
	{Method: "POST", Path: "/gallery/rebuild-embeddings", Module: "gallery", Summary: "重建智能选图语义向量", ReadOnly: false, RiskLevel: "medium"},
	{Method: "DELETE", Path: "/gallery/:id", Module: "gallery", Summary: "删除图库图片", ReadOnly: false, RiskLevel: "medium", ParamsHint: "path: id"},
	{Method: "POST", Path: "/gallery/bulk-delete", Module: "gallery", Summary: "批量删除图库图片", ReadOnly: false, RiskLevel: "high", ParamsHint: "body: ids[]"},
	{Method: "POST", Path: "/gallery/move-category", Module: "gallery", Summary: "批量移动图库图片分类", ReadOnly: false, RiskLevel: "low", ParamsHint: "body: ids[], category_id"},
	{Method: "GET", Path: "/image-categories", Module: "gallery", Summary: "列出图库分类", ReadOnly: true, RiskLevel: "low"},
	{Method: "POST", Path: "/image-categories", Module: "gallery", Summary: "创建图库分类", ReadOnly: false, RiskLevel: "low", ParamsHint: "body: name"},
	{Method: "PUT", Path: "/image-categories/:id", Module: "gallery", Summary: "修改图库分类", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id; body: name"},
	{Method: "DELETE", Path: "/image-categories/:id", Module: "gallery", Summary: "删除图库分类", ReadOnly: false, RiskLevel: "medium", ParamsHint: "path: id"},
	{Method: "POST", Path: "/gallery/ai-image-jobs", Module: "gallery", Summary: "提交异步 AI 生图任务", ReadOnly: false, RiskLevel: "medium", ParamsHint: "body: prompt, style, size, category_id, count"},
	{Method: "GET", Path: "/gallery/ai-image-jobs", Module: "gallery", Summary: "查询 AI 生图任务列表", ReadOnly: true, RiskLevel: "low", ParamsHint: "query: page, page_size, status"},
	{Method: "GET", Path: "/gallery/ai-image-jobs/:id", Module: "gallery", Summary: "查询单条 AI 生图任务状态与结果", ReadOnly: true, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "POST", Path: "/gallery/ai-image-jobs/:id/cancel", Module: "gallery", Summary: "取消排队中的 AI 生图任务", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id"},

	// ── selfmedia ──
	{Method: "GET", Path: "/selfmedia/platforms", Module: "selfmedia", Summary: "查询支持的自媒体发布平台列表", ReadOnly: true, RiskLevel: "low"},
	{Method: "GET", Path: "/selfmedia/accounts", Module: "selfmedia", Summary: "查询企业已绑定的自媒体发布账号", ReadOnly: true, RiskLevel: "low", ParamsHint: "query: platform, status"},
	{Method: "POST", Path: "/selfmedia/accounts/by-cookie", Module: "selfmedia", Summary: "通过 Cookie 文本添加自媒体账号", ReadOnly: false, RiskLevel: "medium", ParamsHint: "body: platform, cookie, name"},
	{Method: "DELETE", Path: "/selfmedia/accounts/:id", Module: "selfmedia", Summary: "删除自媒体账号", ReadOnly: false, RiskLevel: "high", ParamsHint: "path: id"},
	{Method: "POST", Path: "/selfmedia/accounts/:id/check", Module: "selfmedia", Summary: "检测自媒体账号登录态健康度", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "PUT", Path: "/selfmedia/accounts/:id/daily-limit", Module: "selfmedia", Summary: "设置自媒体账号每日发布上限", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id; body: daily_limit"},
	{Method: "PUT", Path: "/selfmedia/accounts/:id/name", Module: "selfmedia", Summary: "修改自媒体账号备注名", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id; body: name"},
	{Method: "PUT", Path: "/selfmedia/accounts/:id/publish-config", Module: "selfmedia", Summary: "保存账号板块/分类等非敏感发布参数", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id; body: publish_config"},
	{Method: "GET", Path: "/selfmedia/accounts/:id/config-options", Module: "selfmedia", Summary: "获取平台动态分类/地区配置选项", ReadOnly: true, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "POST", Path: "/selfmedia/accounts/:id/dry-run", Module: "selfmedia", Summary: "真站试跑填表(停在最终提交前,不实际发文)", ReadOnly: false, RiskLevel: "medium", ParamsHint: "path: id; body: article_id"},
	{Method: "POST", Path: "/selfmedia/accounts/:id/acceptance-publish", Module: "selfmedia", Summary: "待开放平台单次真发验收(不可逆对外发文)", ReadOnly: false, RiskLevel: "high", ParamsHint: "path: id; body: article_id"},
	{Method: "POST", Path: "/selfmedia/dispatch", Module: "selfmedia", Summary: "选文派发自媒体发布任务(高风险不可逆对外发文,务必先查重并传 Idempotency-Key)", ReadOnly: false, RiskLevel: "high", ParamsHint: "body: article_ids[], account_ids[], schedule_at 等"},
	{Method: "GET", Path: "/selfmedia/settings", Module: "selfmedia", Summary: "读取企业自媒体发布设置(含文章去重模式)", ReadOnly: true, RiskLevel: "low"},
	{Method: "PUT", Path: "/selfmedia/settings", Module: "selfmedia", Summary: "修改企业自媒体发布设置", ReadOnly: false, RiskLevel: "medium"},
	{Method: "GET", Path: "/selfmedia/records", Module: "selfmedia", Summary: "查询自媒体发布记录(发布前必查防重复发文)", ReadOnly: true, RiskLevel: "low", ParamsHint: "query: page, page_size, status, platform, article_id, account_id"},
	{Method: "GET", Path: "/selfmedia/records/:id", Module: "selfmedia", Summary: "获取单条自媒体发布记录详情", ReadOnly: true, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "POST", Path: "/selfmedia/records/cancel-pending", Module: "selfmedia", Summary: "批量取消排队中的自媒体发布任务", ReadOnly: false, RiskLevel: "medium"},
	{Method: "POST", Path: "/selfmedia/records/batch-delete", Module: "selfmedia", Summary: "批量删除或中断自媒体发布记录", ReadOnly: false, RiskLevel: "high"},
	{Method: "POST", Path: "/selfmedia/records/delete-failed", Module: "selfmedia", Summary: "一键删除全部失败的自媒体发布记录", ReadOnly: false, RiskLevel: "medium"},
	{Method: "POST", Path: "/selfmedia/records/:id/retry", Module: "selfmedia", Summary: "重试失败的自媒体发布记录(需先确认远端未收稿)", ReadOnly: false, RiskLevel: "high", ParamsHint: "path: id"},
	{Method: "POST", Path: "/selfmedia/records/:id/manual-review", Module: "selfmedia", Summary: "提交未知回执的人工核验结论", ReadOnly: false, RiskLevel: "high", ParamsHint: "path: id"},
	{Method: "POST", Path: "/selfmedia/records/:id/manual-retry", Module: "selfmedia", Summary: "人工核验后触发安全重试", ReadOnly: false, RiskLevel: "high", ParamsHint: "path: id"},
	{Method: "GET", Path: "/selfmedia/records/:id/pre-submit-recovery", Module: "selfmedia", Summary: "查看桌面端预提交恢复状态", ReadOnly: true, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "POST", Path: "/selfmedia/records/:id/pre-submit-review", Module: "selfmedia", Summary: "审核桌面端预提交恢复", ReadOnly: false, RiskLevel: "high", ParamsHint: "path: id"},
	{Method: "POST", Path: "/selfmedia/records/:id/pre-submit-retry", Module: "selfmedia", Summary: "重试桌面端预提交记录", ReadOnly: false, RiskLevel: "high", ParamsHint: "path: id"},
	{Method: "PATCH", Path: "/selfmedia/records/:id/execution-channel", Module: "selfmedia", Summary: "切换发布记录执行通道(云端/桌面)", ReadOnly: false, RiskLevel: "medium", ParamsHint: "path: id"},
	{Method: "DELETE", Path: "/selfmedia/records/:id", Module: "selfmedia", Summary: "删除单条排队中或失败的发布记录", ReadOnly: false, RiskLevel: "medium", ParamsHint: "path: id"},
	{Method: "POST", Path: "/selfmedia/login-sessions", Module: "selfmedia", Summary: "创建自媒体扫码交互式登录会话(需前端浏览器画面)", ReadOnly: false, RiskLevel: "medium", InteractiveOnly: true},
	{Method: "GET", Path: "/selfmedia/login-sessions/:id", Module: "selfmedia", Summary: "查询自媒体登录会话状态", ReadOnly: true, RiskLevel: "low", InteractiveOnly: true, ParamsHint: "path: id"},
	{Method: "GET", Path: "/selfmedia/login-sessions/:id/viewer", Module: "selfmedia", Summary: "自媒体登录实时浏览器 WebSocket(MCP 禁止访问)", ReadOnly: true, RiskLevel: "low", InteractiveOnly: true},
	{Method: "GET", Path: "/selfmedia/records/:id/viewer", Module: "selfmedia", Summary: "自媒体发文实时画面 WebSocket(MCP 禁止访问)", ReadOnly: true, RiskLevel: "low", InteractiveOnly: true},
	{Method: "GET", Path: "/selfmedia/browser-sessions/:id/viewer", Module: "selfmedia", Summary: "自媒体手动浏览器 WebSocket(MCP 禁止访问)", ReadOnly: true, RiskLevel: "low", InteractiveOnly: true},

	// ── media_square ──
	{Method: "GET", Path: "/media-square/providers", Module: "media_square", Summary: "查询媒体广场可用供应商", ReadOnly: true, RiskLevel: "low"},
	{Method: "GET", Path: "/media-square/resources", Module: "media_square", Summary: "检索媒体广场软文投放媒体资源", ReadOnly: true, RiskLevel: "low", ParamsHint: "query: page, page_size, keyword, category, price_min, price_max"},
	{Method: "GET", Path: "/media-square/facets", Module: "media_square", Summary: "获取媒体广场筛选维度(分类/收录/权重)", ReadOnly: true, RiskLevel: "low"},
	{Method: "GET", Path: "/media-square/resources/:id", Module: "media_square", Summary: "获取单个媒体资源详情与报价", ReadOnly: true, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "POST", Path: "/media-square/orders", Module: "media_square", Summary: "媒体广场下投放单(高风险:对外发文且扣费,务必传 Idempotency-Key)", ReadOnly: false, RiskLevel: "high", ParamsHint: "body: article_id, resource_ids[], remark"},
	{Method: "GET", Path: "/media-square/orders", Module: "media_square", Summary: "查询媒体广场投放订单列表", ReadOnly: true, RiskLevel: "low", ParamsHint: "query: page, page_size, status"},
	{Method: "POST", Path: "/media-square/orders/export", Module: "media_square", Summary: "导出媒体广场订单报表", ReadOnly: true, RiskLevel: "low"},
	{Method: "POST", Path: "/media-square/orders/:id/refund", Module: "media_square", Summary: "申请媒体广场订单退款/撤单", ReadOnly: false, RiskLevel: "high", ParamsHint: "path: id"},
	{Method: "POST", Path: "/media-square/orders/:id/rewrite", Module: "media_square", Summary: "申请媒体广场订单改稿", ReadOnly: false, RiskLevel: "medium", ParamsHint: "path: id"},
	{Method: "GET", Path: "/media-square/orders/:id/rewrite", Module: "media_square", Summary: "查询媒体广场订单改稿记录", ReadOnly: true, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "POST", Path: "/media-square/orders/:id/refresh", Module: "media_square", Summary: "主动刷新媒体广场订单发稿状态", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id"},

	// ── customsite ──
	{Method: "GET", Path: "/customsite/sites", Module: "customsite", Summary: "查询企业配置的自定义站点列表(WP/CMS/Webhook)", ReadOnly: true, RiskLevel: "low"},
	{Method: "POST", Path: "/customsite/sites", Module: "customsite", Summary: "新建自定义站点接入配置", ReadOnly: false, RiskLevel: "medium"},
	{Method: "PUT", Path: "/customsite/sites/:id", Module: "customsite", Summary: "更新自定义站点配置", ReadOnly: false, RiskLevel: "medium", ParamsHint: "path: id"},
	{Method: "DELETE", Path: "/customsite/sites/:id", Module: "customsite", Summary: "删除自定义站点", ReadOnly: false, RiskLevel: "high", ParamsHint: "path: id"},
	{Method: "PATCH", Path: "/customsite/sites/:id/enabled", Module: "customsite", Summary: "启停自定义站点", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id; body: enabled"},
	{Method: "POST", Path: "/customsite/sites/:id/test", Module: "customsite", Summary: "测试自定义站点连通性与栏目拉取", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "POST", Path: "/customsite/sites/:id/test-publish", Module: "customsite", Summary: "向自定义站点发送草稿测试文", ReadOnly: false, RiskLevel: "medium", ParamsHint: "path: id"},
	{Method: "GET", Path: "/customsite/sites/:id/plugin", Module: "customsite", Summary: "下载自定义站点 CMS 接入插件包", ReadOnly: true, RiskLevel: "medium", ParamsHint: "path: id"},
	{Method: "POST", Path: "/customsite/dispatch", Module: "customsite", Summary: "选文直发至自定义站点(高风险对外发文,务必传 Idempotency-Key)", ReadOnly: false, RiskLevel: "high", ParamsHint: "body: article_ids[], site_ids[]"},
	{Method: "GET", Path: "/customsite/records", Module: "customsite", Summary: "查询自定义站点发布记录", ReadOnly: true, RiskLevel: "low", ParamsHint: "query: page, page_size, status, site_id"},
	{Method: "POST", Path: "/customsite/records/:id/retry", Module: "customsite", Summary: "重试失败的自定义站点发布记录", ReadOnly: false, RiskLevel: "high", ParamsHint: "path: id"},

	// ── station_group ──
	{Method: "GET", Path: "/station-group/subsites", Module: "station_group", Summary: "查询分配给本企业的站群子站列表", ReadOnly: true, RiskLevel: "low"},
	{Method: "POST", Path: "/station-group/publish", Module: "station_group", Summary: "单次站群直发(高风险对外发文,务必传 Idempotency-Key)", ReadOnly: false, RiskLevel: "high"},
	{Method: "POST", Path: "/station-group/tasks", Module: "station_group", Summary: "创建站群批量分发任务(高风险,务必传 Idempotency-Key)", ReadOnly: false, RiskLevel: "high"},
	{Method: "GET", Path: "/station-group/tasks", Module: "station_group", Summary: "查询站群分发任务列表", ReadOnly: true, RiskLevel: "low"},
	{Method: "GET", Path: "/station-group/tasks/:id", Module: "station_group", Summary: "获取站群分发任务详情", ReadOnly: true, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "POST", Path: "/station-group/tasks/:id/cancel", Module: "station_group", Summary: "取消站群分发任务", ReadOnly: false, RiskLevel: "medium", ParamsHint: "path: id"},
	{Method: "POST", Path: "/station-group/tasks/:id/retry", Module: "station_group", Summary: "重试站群分发任务", ReadOnly: false, RiskLevel: "high", ParamsHint: "path: id"},
	{Method: "POST", Path: "/station-group/tasks/:id/items/:itemID/retry", Module: "station_group", Summary: "重试站群分发任务中的单条子项", ReadOnly: false, RiskLevel: "high", ParamsHint: "path: id, itemID"},
	{Method: "GET", Path: "/station-group/stats", Module: "station_group", Summary: "获取站群发布统计汇总", ReadOnly: true, RiskLevel: "low"},

	// ── automation ──
	{Method: "GET", Path: "/automation-templates", Module: "automation", Summary: "查询企业自动发文任务模板列表", ReadOnly: true, RiskLevel: "low"},
	{Method: "POST", Path: "/automation-templates", Module: "automation", Summary: "创建自动任务模板", ReadOnly: false, RiskLevel: "medium"},
	{Method: "PUT", Path: "/automation-templates/:id", Module: "automation", Summary: "更新自动任务模板", ReadOnly: false, RiskLevel: "medium", ParamsHint: "path: id"},
	{Method: "PATCH", Path: "/automation-templates/:id/enabled", Module: "automation", Summary: "启用或停用自动任务模板", ReadOnly: false, RiskLevel: "medium", ParamsHint: "path: id; body: enabled"},
	{Method: "DELETE", Path: "/automation-templates/:id", Module: "automation", Summary: "删除自动任务模板", ReadOnly: false, RiskLevel: "high", ParamsHint: "path: id"},
	{Method: "POST", Path: "/automation-templates/bulk-delete", Module: "automation", Summary: "批量删除自动任务模板", ReadOnly: false, RiskLevel: "high"},
	{Method: "POST", Path: "/automation-templates/bulk-enabled", Module: "automation", Summary: "批量启用或停用自动任务模板（仅审核通过的模板可启用）", ReadOnly: false, RiskLevel: "medium", ParamsHint: "body: ids[] (1-100), enabled (0/1)"},
	{Method: "POST", Path: "/automation-templates/bulk-run", Module: "automation", Summary: "批量立即执行审核通过的自动任务模板（可能联动发文）", ReadOnly: false, RiskLevel: "high", ParamsHint: "body: ids[] (1-100)"},
	{Method: "GET", Path: "/automation-templates/:id/runs", Module: "automation", Summary: "查询自动任务历史运行记录", ReadOnly: true, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "GET", Path: "/automation-templates/:id/artifacts", Module: "automation", Summary: "查询自动任务产出的文章与发布产物", ReadOnly: true, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "POST", Path: "/automation-templates/:id/run", Module: "automation", Summary: "手动触发执行一次自动任务(高风险可能联动发文)", ReadOnly: false, RiskLevel: "high", ParamsHint: "path: id"},

	// ── sites ──
	{Method: "GET", Path: "/sites", Module: "sites", Summary: "查询企业 AI 官网站点列表", ReadOnly: true, RiskLevel: "low"},
	{Method: "POST", Path: "/sites", Module: "sites", Summary: "创建企业 AI 官网站点", ReadOnly: false, RiskLevel: "medium"},
	{Method: "POST", Path: "/sites/ai-generate", Module: "sites", Summary: "AI 一键生成整站官网内容与布局", ReadOnly: false, RiskLevel: "medium"},
	{Method: "GET", Path: "/sites/:id", Module: "sites", Summary: "获取官网站点配置详情", ReadOnly: true, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "PUT", Path: "/sites/:id", Module: "sites", Summary: "更新官网站点基础配置", ReadOnly: false, RiskLevel: "medium", ParamsHint: "path: id"},
	{Method: "PATCH", Path: "/sites/:id/settings", Module: "sites", Summary: "部分更新官网风格/布局设置", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "POST", Path: "/sites/:id/publish", Module: "sites", Summary: "上线发布企业 AI 官网(需已通过企业认证)", ReadOnly: false, RiskLevel: "high", ParamsHint: "path: id"},
	{Method: "POST", Path: "/sites/:id/unpublish", Module: "sites", Summary: "下线暂停企业 AI 官网", ReadOnly: false, RiskLevel: "high", ParamsHint: "path: id"},
	{Method: "POST", Path: "/sites/:id/verify-domain", Module: "sites", Summary: "校验自有域名 CNAME 解析", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "GET", Path: "/sites/:id/tls-status", Module: "sites", Summary: "查询自有域名 HTTPS 证书签发状态", ReadOnly: true, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "POST", Path: "/sites/:id/preview-page", Module: "sites", Summary: "预览渲染官网单页 HTML", ReadOnly: true, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "GET", Path: "/sites/:id/pages", Module: "sites", Summary: "查询官网页面列表", ReadOnly: true, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "POST", Path: "/sites/:id/pages", Module: "sites", Summary: "新建官网页面", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "GET", Path: "/sites/:id/pages/:page_id", Module: "sites", Summary: "获取官网单个页面配置与区块内容", ReadOnly: true, RiskLevel: "low", ParamsHint: "path: id, page_id"},
	{Method: "PUT", Path: "/sites/:id/pages/:page_id", Module: "sites", Summary: "更新官网页面内容与 SEO", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id, page_id"},
	{Method: "DELETE", Path: "/sites/:id/pages/:page_id", Module: "sites", Summary: "删除官网页面", ReadOnly: false, RiskLevel: "medium", ParamsHint: "path: id, page_id"},
	{Method: "GET", Path: "/sites/:id/collections", Module: "sites", Summary: "查询官网文章集合列表", ReadOnly: true, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "POST", Path: "/sites/:id/collections", Module: "sites", Summary: "新建官网文章集合", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "PUT", Path: "/collections/:cid", Module: "sites", Summary: "更新官网文章集合", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: cid"},
	{Method: "DELETE", Path: "/collections/:cid", Module: "sites", Summary: "删除官网文章集合", ReadOnly: false, RiskLevel: "medium", ParamsHint: "path: cid"},
	{Method: "GET", Path: "/site-templates", Module: "sites", Summary: "列出官网行业模板", ReadOnly: true, RiskLevel: "low"},
	{Method: "GET", Path: "/block-schemas", Module: "sites", Summary: "列出官网区块 Schema 定义", ReadOnly: true, RiskLevel: "low"},
	{Method: "GET", Path: "/themes", Module: "sites", Summary: "列出官网配色与主题", ReadOnly: true, RiskLevel: "low"},
	{Method: "POST", Path: "/ai-helpers/site-copy", Module: "sites", Summary: "AI 生成官网单字段文案", ReadOnly: false, RiskLevel: "low"},
	{Method: "POST", Path: "/ai-helpers/site-fill-block", Module: "sites", Summary: "AI 一键填充官网区块内容", ReadOnly: false, RiskLevel: "low"},
	{Method: "POST", Path: "/ai-helpers/site-fill-list", Module: "sites", Summary: "AI 一键填充官网列表项", ReadOnly: false, RiskLevel: "low"},
	{Method: "POST", Path: "/ai-helpers/site-schema", Module: "sites", Summary: "AI 生成 schema.org JSON-LD 结构化数据", ReadOnly: false, RiskLevel: "low"},
	{Method: "POST", Path: "/ai-helpers/site-seo", Module: "sites", Summary: "AI 生成官网页面 SEO 标题与描述", ReadOnly: false, RiskLevel: "low"},
	{Method: "POST", Path: "/ai-helpers/site-layout", Module: "sites", Summary: "AI 生成整页区块布局", ReadOnly: false, RiskLevel: "low"},
	{Method: "POST", Path: "/ai-helpers/site-layout-hint", Module: "sites", Summary: "AI 起草整页布局业务描述", ReadOnly: false, RiskLevel: "low"},

	// ── leads_chat ──
	{Method: "GET", Path: "/leads", Module: "leads_chat", Summary: "查询官网留资线索列表", ReadOnly: true, RiskLevel: "low", ParamsHint: "query: page, page_size, status, keyword"},
	{Method: "GET", Path: "/leads/:id", Module: "leads_chat", Summary: "获取单条线索详情", ReadOnly: true, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "PATCH", Path: "/leads/:id", Module: "leads_chat", Summary: "更新线索跟进状态与备注", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id; body: status, note"},
	{Method: "GET", Path: "/sites/:id/chat-settings", Module: "leads_chat", Summary: "获取官网 AI 客服配置", ReadOnly: true, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "PUT", Path: "/sites/:id/chat-settings", Module: "leads_chat", Summary: "保存官网 AI 客服配置", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "POST", Path: "/sites/:id/chat-settings/generate-presets", Module: "leads_chat", Summary: "AI 生成客服快捷推荐问题", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "GET", Path: "/chat-sessions", Module: "leads_chat", Summary: "查询官网 AI 客服访客对话会话列表", ReadOnly: true, RiskLevel: "low", ParamsHint: "query: page, page_size"},
	{Method: "GET", Path: "/chat-sessions/:sid/messages", Module: "leads_chat", Summary: "获取指定客服会话的完整聊天记录", ReadOnly: true, RiskLevel: "low", ParamsHint: "path: sid"},

	// ── metric ──
	{Method: "GET", Path: "/metric/platforms", Module: "metric", Summary: "查询支持测效果的 AI 搜索引擎平台列表", ReadOnly: true, RiskLevel: "low"},
	{Method: "GET", Path: "/metric/keyword-pool-size", Module: "metric", Summary: "估算所选关键词矩阵的去重词池规模", ReadOnly: true, RiskLevel: "low"},
	{Method: "GET", Path: "/metric/dashboard/summary", Module: "metric", Summary: "获取 GEO 测效果看板核心指标汇总(提及率/首推率/信源)", ReadOnly: true, RiskLevel: "low", ParamsHint: "query: days, platform"},
	{Method: "GET", Path: "/metric/dashboard/platform-trend", Module: "metric", Summary: "获取各 AI 平台品牌可见度趋势曲线", ReadOnly: true, RiskLevel: "low", ParamsHint: "query: days"},
	{Method: "GET", Path: "/metric/dashboard/search-report", Module: "metric", Summary: "查询 GEO 搜索问答明细报表", ReadOnly: true, RiskLevel: "low", ParamsHint: "query: page, page_size, platform, mentioned"},
	{Method: "GET", Path: "/metric/dashboard/search-report/:id/voucher", Module: "metric", Summary: "获取单条问答的命中凭证详情", ReadOnly: true, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "GET", Path: "/metric/trend", Module: "metric", Summary: "获取历史评测任务趋势对比", ReadOnly: true, RiskLevel: "low"},
	{Method: "POST", Path: "/metric/ai-prefill", Module: "metric", Summary: "AI 预填评测任务的品牌/竞品/核心问题", ReadOnly: false, RiskLevel: "low"},
	{Method: "GET", Path: "/metric/tasks", Module: "metric", Summary: "查询 AI 测效果评测任务列表", ReadOnly: true, RiskLevel: "low", ParamsHint: "query: page, page_size, status"},
	{Method: "POST", Path: "/metric/tasks", Module: "metric", Summary: "创建 AI 测效果评测任务", ReadOnly: false, RiskLevel: "medium", ParamsHint: "body: name, brand_name, competitors[], platforms[], questions[]"},
	{Method: "GET", Path: "/metric/tasks/:id", Module: "metric", Summary: "获取评测任务详情、得分与逐问结果", ReadOnly: true, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "PUT", Path: "/metric/tasks/:id", Module: "metric", Summary: "更新未启动的评测任务", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "DELETE", Path: "/metric/tasks/:id", Module: "metric", Summary: "删除评测任务", ReadOnly: false, RiskLevel: "medium", ParamsHint: "path: id"},
	{Method: "PATCH", Path: "/metric/tasks/:id/archive", Module: "metric", Summary: "归档或取消归档评测任务", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "POST", Path: "/metric/tasks/:id/generate-questions", Module: "metric", Summary: "AI 为评测任务生成测试问题集", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "PUT", Path: "/metric/tasks/:id/questions", Module: "metric", Summary: "保存评测任务问题集", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id; body: questions[]"},
	{Method: "POST", Path: "/metric/tasks/:id/start", Module: "metric", Summary: "启动执行评测任务(消耗算力与平台配额)", ReadOnly: false, RiskLevel: "high", ParamsHint: "path: id"},
	{Method: "GET", Path: "/metric/tasks/:id/queries/:queryID/snapshots", Module: "metric", Summary: "查看单条评测问答的调试快照时间线", ReadOnly: true, RiskLevel: "low", ParamsHint: "path: id, queryID"},
	{Method: "GET", Path: "/metric/tasks/:id/queries/:queryID/insight", Module: "metric", Summary: "获取单条评测问答的 LLM 深度归因分析", ReadOnly: true, RiskLevel: "low", ParamsHint: "path: id, queryID"},
	{Method: "POST", Path: "/metric/tasks/:id/queries/:queryID/insight/rebuild", Module: "metric", Summary: "重跑单条评测问答的 LLM 归因分析", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id, queryID"},
	{Method: "GET", Path: "/metric/accounts", Module: "metric", Summary: "查询 AI 测评账号列表", ReadOnly: true, RiskLevel: "low"},
	{Method: "POST", Path: "/metric/accounts/by-cookie", Module: "metric", Summary: "通过 Cookie 添加 AI 测评账号", ReadOnly: false, RiskLevel: "medium"},
	{Method: "DELETE", Path: "/metric/accounts/:id", Module: "metric", Summary: "删除 AI 测评账号", ReadOnly: false, RiskLevel: "high", ParamsHint: "path: id"},
	{Method: "PUT", Path: "/metric/accounts/:id/name", Module: "metric", Summary: "重命名 AI 测评账号", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id; body: name"},
	{Method: "POST", Path: "/metric/accounts/:id/check", Module: "metric", Summary: "检测 AI 测评账号保活状态", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: id"},
	{Method: "GET", Path: "/metric/my-proxy", Module: "metric", Summary: "查看分配给企业的代理 IP 信息", ReadOnly: true, RiskLevel: "low"},
	{Method: "GET", Path: "/metric/my-automation", Module: "metric", Summary: "查询企业的自动定时评测配置", ReadOnly: true, RiskLevel: "low"},
	{Method: "POST", Path: "/metric/my-automation", Module: "metric", Summary: "保存企业的自动定时评测配置", ReadOnly: false, RiskLevel: "medium"},
	{Method: "GET", Path: "/metric/automation-templates", Module: "metric", Summary: "查询评测自动模板列表", ReadOnly: true, RiskLevel: "low"},
	{Method: "GET", Path: "/metric/publisher-branding", Module: "metric", Summary: "获取报告出品方品牌信息", ReadOnly: true, RiskLevel: "low"},
	{Method: "GET", Path: "/metric/login-sessions/:id/viewer", Module: "metric", Summary: "测评登录实时浏览器 WebSocket(MCP 禁止访问)", ReadOnly: true, RiskLevel: "low", InteractiveOnly: true},
	{Method: "GET", Path: "/metric/browser-sessions/:id/viewer", Module: "metric", Summary: "测评手动浏览器 WebSocket(MCP 禁止访问)", ReadOnly: true, RiskLevel: "low", InteractiveOnly: true},

	// ── douyin_life ──
	{Method: "GET", Path: "/douyin-life/binding", Module: "douyin_life", Summary: "查询抖音来客绑定状态", ReadOnly: true, RiskLevel: "low"},
	{Method: "GET", Path: "/douyin-life/overview", Module: "douyin_life", Summary: "获取抖音来客只读经营统计概览", ReadOnly: true, RiskLevel: "low"},
	{Method: "POST", Path: "/douyin-life/cookie-import", Module: "douyin_life", Summary: "通过 Cookie 导入抖音来客凭据", ReadOnly: false, RiskLevel: "medium"},
	{Method: "GET", Path: "/douyin-life/login-sessions/:id/viewer", Module: "douyin_life", Summary: "抖音来客扫码登录 WebSocket(MCP 禁止访问)", ReadOnly: true, RiskLevel: "low", InteractiveOnly: true},

	// ── wallet ──
	{Method: "GET", Path: "/wallet", Module: "wallet", Summary: "获取企业钱包余额与算力值概览", ReadOnly: true, RiskLevel: "low"},
	{Method: "GET", Path: "/wallet/transactions", Module: "wallet", Summary: "查询钱包与算力值消费流水", ReadOnly: true, RiskLevel: "low", ParamsHint: "query: page, page_size, type"},
	{Method: "POST", Path: "/wallet/buy-credits", Module: "wallet", Summary: "使用余额购买算力值(高风险扣费)", ReadOnly: false, RiskLevel: "high", ParamsHint: "body: package_id / amount"},
	{Method: "GET", Path: "/wallet/payment-methods", Module: "wallet", Summary: "查询可用充值支付方式", ReadOnly: true, RiskLevel: "low"},
	{Method: "POST", Path: "/wallet/recharge", Module: "wallet", Summary: "发起钱包充值下单(高风险)", ReadOnly: false, RiskLevel: "high"},
	{Method: "GET", Path: "/wallet/recharge-orders", Module: "wallet", Summary: "查询充值订单列表", ReadOnly: true, RiskLevel: "low"},
	{Method: "GET", Path: "/wallet/recharge-orders/:orderNo", Module: "wallet", Summary: "查询单笔充值订单状态", ReadOnly: true, RiskLevel: "low", ParamsHint: "path: orderNo"},
	{Method: "POST", Path: "/wallet/recharge-orders/:orderNo/sync", Module: "wallet", Summary: "主动同步查单充值结果", ReadOnly: false, RiskLevel: "low", ParamsHint: "path: orderNo"},

	// ── wechat_ops ──
	{Method: "GET", Path: "/biz-school", Module: "wechat_ops", Summary: "获取运营学堂商学院文章列表", ReadOnly: true, RiskLevel: "low"},
	{Method: "GET", Path: "/wechat-mp/bind-qrcode", Module: "wechat_ops", Summary: "获取关注上级公众号并绑定企业的带参二维码", ReadOnly: true, RiskLevel: "low"},
	{Method: "GET", Path: "/wechat-mp/push-prefs", Module: "wechat_ops", Summary: "获取企业公众号消息推送偏好", ReadOnly: true, RiskLevel: "low"},
	{Method: "PUT", Path: "/wechat-mp/push-prefs", Module: "wechat_ops", Summary: "更新企业公众号消息推送偏好", ReadOnly: false, RiskLevel: "low"},

	// ── desktop ──
	{Method: "GET", Path: "/desktop/devices", Module: "desktop", Summary: "查询已绑定的桌面端执行器设备列表", ReadOnly: true, RiskLevel: "low"},
	{Method: "DELETE", Path: "/desktop/devices/:id", Module: "desktop", Summary: "撤销/解绑指定桌面端设备", ReadOnly: false, RiskLevel: "high", ParamsHint: "path: id"},
}

// Catalog returns a copy of all cataloged portal endpoints.
func Catalog() []EndpointEntry {
	out := make([]EndpointEntry, len(portalEndpointCatalog))
	copy(out, portalEndpointCatalog)
	return out
}

// SearchCatalog filters the endpoint catalog by module, keyword, HTTP method, and read-only flag.
func SearchCatalog(module, keyword, method string, readOnlyOnly bool, limit int) []EndpointEntry {
	mod := strings.ToLower(strings.TrimSpace(module))
	kw := strings.ToLower(strings.TrimSpace(keyword))
	m := strings.ToUpper(strings.TrimSpace(method))

	if limit <= 0 {
		limit = 30
	}
	if limit > 100 {
		limit = 100
	}

	out := make([]EndpointEntry, 0, min(limit, len(portalEndpointCatalog)))
	for _, entry := range portalEndpointCatalog {
		if readOnlyOnly && !entry.ReadOnly {
			continue
		}
		if mod != "" && strings.ToLower(entry.Module) != mod {
			continue
		}
		if m != "" && entry.Method != m {
			continue
		}
		if kw != "" {
			haystack := strings.ToLower(entry.Path + " " + entry.Summary + " " + entry.Module + " " + entry.ParamsHint)
			if !strings.Contains(haystack, kw) {
				continue
			}
		}
		out = append(out, entry)
		if len(out) >= limit {
			break
		}
	}
	return out
}
