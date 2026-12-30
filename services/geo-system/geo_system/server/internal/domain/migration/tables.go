package migration

// 本文件是迁移的「表注册表」:精确编码每张【租户维度业务表】的
//   - PK / 是否自增(导入 node 时重分配自增 id,建 旧→新 映射)
//   - tenant 列(按代理名下企业 id 过滤);无 tenant 列的子表靠父表 id 过滤
//   - 需 idmap 重写的外键列(指向其它被迁表;0/缺失→0)
//   - 密文列(中心解密 → node 重加密)
//   - 导入 node 时强制覆盖的列(proxy_id→0、organizations 的归属/迁出态复位等)
//   - 额外 SQL 过滤(如 platform_accounts 排除公共池)
//
// 切片顺序 = 导入依赖顺序(父表先于子表),exporter/importer 都按此遍历。
//
// 不在本表的租户数据按 [[tenant-migration-to-node-plan]] 决策【不迁】:
//   钱包/算力/支付/分账(计费回中心)、proxy_pool/proxy_assignments/proxy_usage_snapshots(共享IP,node重建)、
//   metric_rules/platform_publish_rules(seed重建)、meiti 凭证/资源(中心专属)、
//   api_providers(tenant=0 平台池)、metric_login_sessions(临时会话,node重登)、
//   node_*/agent_brandings/审计/system_settings(中心专属)。

// FKRef 一个需重写的外键列 → 指向哪张被迁表(用其 idmap)。
type FKRef struct {
	Col      string
	RefTable string
}

// TableSpec 单表迁移规格。
type TableSpec struct {
	Table       string
	PK          string         // 主键列
	PKAutoInc   bool           // true=自增主键(导入重分配并建 idmap);false=主键即业务键(如 knowledge_vector_meta 的 tenant_id)
	TenantCol   string         // tenant 维度列(""=无,靠父表过滤);=PK 时表示该表本体就是 tenant(organizations)
	ParentTable string         // 仅 TenantCol=="" 时:父表名
	ParentCol   string         // 仅 TenantCol=="" 时:本表指向父表 PK 的列(导出按它 IN 父表已导出 id 过滤)
	FKs         []FKRef        // 需 idmap 重写的外键(含 tenant 列以外的指向被迁表的列)
	Secrets     []string       // 密文列:导出中心解密成明文入包,导入 node 重加密
	OmitColumns []string       // 服务端内部列:不写入企业可取得的迁移包
	Overrides   map[string]any // 导入 node 强制覆盖的列值(proxy_id→int64(0) 等)
	Filter      string         // 额外 SQL 过滤片段(AND 拼接,如 "is_public_pool = 0")
	Optional    bool           // 诊断/历史数据,允许跳过(默认仍导出)
}

// migrationTables 全部需迁表,顺序即导入依赖顺序。
var migrationTables = []TableSpec{
	// 1) 企业本体:其 id 即被迁 tenant_id。导入 node 复位归属/迁出态/部署位,org_type 锁 enterprise。
	// parent_agent_id 不在 Overrides:由 importer 动态设为本节点的 nodeAgentID(与 node 端新建企业一致),
	// 否则归属错乱、node 控制台按 owner 过滤时不可见。
	{Table: "organizations", PK: "id", PKAutoInc: true, TenantCol: "id",
		FKs:       []FKRef{{"cert_reviewer_id", "users"}}, // 审核人通常是超管(不迁)→ 落 0
		Overrides: map[string]any{"node_deploy_enabled": int64(0), "migration_status": "", "migrated_at": nil, "org_type": "enterprise", "metric_account_source": "tenant"}},

	// 2) 用户:tenant_id→organizations(隐式 tenant 重映射)。password_hash 同算法直接搬。
	{Table: "users", PK: "id", PKAutoInc: true, TenantCol: "tenant_id"},
	{Table: "user_login_history", PK: "id", PKAutoInc: true, TenantCol: "tenant_id",
		FKs: []FKRef{{"user_id", "users"}}, Optional: true},

	// 3) 字典/词条/分类(被后续表引用,顺序靠前)。
	{Table: "article_categories", PK: "id", PKAutoInc: true, TenantCol: "tenant_id", FKs: []FKRef{{"created_by", "users"}}},
	{Table: "keyword_groups", PK: "id", PKAutoInc: true, TenantCol: "tenant_id", FKs: []FKRef{{"created_by", "users"}}},
	{Table: "keyword_dictionary", PK: "id", PKAutoInc: true, TenantCol: "tenant_id"},
	{Table: "keyword_targets", PK: "id", PKAutoInc: true, TenantCol: "tenant_id", FKs: []FKRef{{"created_by", "users"}}},
	{Table: "conversion_goals", PK: "id", PKAutoInc: true, TenantCol: "tenant_id", FKs: []FKRef{{"created_by", "users"}}},

	// 4) AI 供应商(仅 tenant>0 自配;tenant=0 平台池被 IN 过滤天然排除)。密钥列重加密。
	{Table: "api_providers", PK: "id", PKAutoInc: true, TenantCol: "tenant_id", Secrets: []string{"api_key_cipher"}},
	{Table: "prompt_templates", PK: "id", PKAutoInc: true, TenantCol: "tenant_id", FKs: []FKRef{{"created_by", "users"}}},

	// 5) 知识库(向量本体在 chromem 外部文件,node 端按需重建)。
	// 知识库分类须在 knowledge_items 之前(后者 category_id 指向它),与 article_categories 同处理:
	// 迁移分类表 + 重写 knowledge_items.category_id,否则迁到 node 后分类悬空、知识条目丢分类。
	{Table: "knowledge_categories", PK: "id", PKAutoInc: true, TenantCol: "tenant_id", FKs: []FKRef{{"created_by", "users"}}},
	{Table: "knowledge_items", PK: "id", PKAutoInc: true, TenantCol: "tenant_id",
		FKs: []FKRef{{"created_by", "users"}, {"category_id", "knowledge_categories"}}},
	{Table: "knowledge_chunks", PK: "id", PKAutoInc: true, TenantCol: "tenant_id", FKs: []FKRef{{"item_id", "knowledge_items"}}},
	// 向量元数据:主键即 tenant_id(非自增),整行随 tenant 搬。
	{Table: "knowledge_vector_meta", PK: "tenant_id", PKAutoInc: false, TenantCol: "tenant_id"},
	{Table: "knowledge_eval_cases", PK: "id", PKAutoInc: true, TenantCol: "tenant_id", FKs: []FKRef{{"created_by", "users"}}},

	// 6) 媒体库 / 批量任务 / 文章 / 平台账号。
	{Table: "media_items", PK: "id", PKAutoInc: true, TenantCol: "tenant_id", FKs: []FKRef{{"created_by", "users"}}},
	{Table: "batch_tasks", PK: "id", PKAutoInc: true, TenantCol: "tenant_id",
		FKs:         []FKRef{{"keyword_group_id", "keyword_groups"}, {"created_by", "users"}, {"provider_id", "api_providers"}},
		OmitColumns: []string{"rewrite_prompt_content"}},
	{Table: "articles", PK: "id", PKAutoInc: true, TenantCol: "tenant_id",
		FKs: []FKRef{{"batch_task_id", "batch_tasks"}, {"category_id", "article_categories"}, {"reviewed_by", "users"}, {"created_by", "users"}, {"provider_id", "api_providers"}}},
	// 平台账号:cookie/敏感发布配置密文重加密;排除平台公共池账号。
	{Table: "platform_accounts", PK: "id", PKAutoInc: true, TenantCol: "tenant_id",
		FKs: []FKRef{{"created_by", "users"}}, Secrets: []string{"cookies_cipher", "sensitive_config_cipher"}, Filter: "is_public_pool = 0"},

	// 7) 主题 / 站点 / 自动发文模板 / 发布记录。
	{Table: "themes", PK: "id", PKAutoInc: true, TenantCol: "owner_tenant_id"},
	{Table: "sites", PK: "id", PKAutoInc: true, TenantCol: "tenant_id", FKs: []FKRef{{"theme_id", "themes"}, {"created_by", "users"}}},
	{Table: "automation_templates", PK: "id", PKAutoInc: true, TenantCol: "tenant_id",
		FKs: []FKRef{{"created_by", "users"}, {"reviewed_by", "users"}, {"keyword_group_id", "keyword_groups"}, {"provider_id", "api_providers"}}},
	// 发布记录:proxy_id 指向共享 IP 池(不迁)→ 置 0。
	{Table: "publish_records", PK: "id", PKAutoInc: true, TenantCol: "tenant_id",
		FKs:       []FKRef{{"article_id", "articles"}, {"account_id", "platform_accounts"}, {"automation_template_id", "automation_templates"}, {"reviewed_by", "users"}, {"created_by", "users"}},
		Overrides: map[string]any{"proxy_id": int64(0)}},
	// 真站验收一次性凭证必须随发布记录迁移，否则迁移后会失去“已经点击过”记忆。
	{Table: "selfmedia_acceptance_attempts", PK: "id", PKAutoInc: true, TenantCol: "tenant_id",
		FKs: []FKRef{{"account_id", "platform_accounts"}, {"article_id", "articles"}, {"record_id", "publish_records"}, {"created_by", "users"}}},

	// 8) 站点子内容(pages/logs 无 tenant_id,靠 site_id 过滤)。
	{Table: "pages", PK: "id", PKAutoInc: true, ParentTable: "sites", ParentCol: "site_id", FKs: []FKRef{{"site_id", "sites"}}},
	{Table: "article_collections", PK: "id", PKAutoInc: true, TenantCol: "tenant_id", FKs: []FKRef{{"site_id", "sites"}}},
	{Table: "site_publish_logs", PK: "id", PKAutoInc: true, ParentTable: "sites", ParentCol: "site_id",
		FKs: []FKRef{{"site_id", "sites"}, {"published_by", "users"}}, Optional: true},

	// 9) 留资 / AI 客服(leads 先于 chat_sessions:后者引用 lead_id)。
	{Table: "leads", PK: "id", PKAutoInc: true, TenantCol: "tenant_id",
		FKs: []FKRef{{"site_id", "sites"}, {"goal_id", "conversion_goals"}, {"assignee_id", "users"}}},
	{Table: "chat_settings", PK: "id", PKAutoInc: true, TenantCol: "tenant_id", FKs: []FKRef{{"site_id", "sites"}, {"conversion_goal_id", "conversion_goals"}}},
	{Table: "chat_sessions", PK: "id", PKAutoInc: true, TenantCol: "tenant_id", FKs: []FKRef{{"site_id", "sites"}, {"lead_id", "leads"}}},
	{Table: "chat_messages", PK: "id", PKAutoInc: true, ParentTable: "chat_sessions", ParentCol: "session_id", FKs: []FKRef{{"session_id", "chat_sessions"}}},

	// 10) AI 测评(task→question→query→insight/report;snapshots 为 debug 可选)。
	{Table: "metric_tasks", PK: "id", PKAutoInc: true, TenantCol: "tenant_id", FKs: []FKRef{{"created_by", "users"}, {"conversion_goal_id", "conversion_goals"}}},
	{Table: "metric_questions", PK: "id", PKAutoInc: true, TenantCol: "tenant_id", FKs: []FKRef{{"task_id", "metric_tasks"}}},
	{Table: "metric_queries", PK: "id", PKAutoInc: true, TenantCol: "tenant_id",
		FKs:       []FKRef{{"task_id", "metric_tasks"}, {"question_id", "metric_questions"}, {"account_id", "platform_accounts"}},
		Overrides: map[string]any{"proxy_id": int64(0)}},
	{Table: "metric_guided_snapshots", PK: "id", PKAutoInc: true, TenantCol: "tenant_id",
		FKs: []FKRef{{"task_id", "metric_tasks"}, {"query_id", "metric_queries"}, {"account_id", "platform_accounts"}}, Optional: true},
	{Table: "metric_query_insights", PK: "id", PKAutoInc: true, TenantCol: "tenant_id", FKs: []FKRef{{"query_id", "metric_queries"}, {"task_id", "metric_tasks"}}},
	{Table: "metric_reports", PK: "id", PKAutoInc: true, TenantCol: "tenant_id", FKs: []FKRef{{"task_id", "metric_tasks"}}},
	{Table: "metric_task_query_snapshots", PK: "id", PKAutoInc: true, ParentTable: "metric_tasks", ParentCol: "task_id",
		FKs: []FKRef{{"query_id", "metric_queries"}, {"task_id", "metric_tasks"}}, Optional: true},
	{Table: "metric_automation_templates", PK: "id", PKAutoInc: true, TenantCol: "tenant_id",
		FKs: []FKRef{{"created_by", "users"}, {"reviewed_by", "users"}, {"conversion_goal_id", "conversion_goals"}}},

	// 11) 生图任务 / 媒体广场改稿留言。
	{Table: "image_gen_jobs", PK: "id", PKAutoInc: true, TenantCol: "tenant_id", FKs: []FKRef{{"user_id", "users"}}},
	{Table: "meiti_rewrite_messages", PK: "id", PKAutoInc: true, TenantCol: "tenant_id", FKs: []FKRef{{"record_id", "publish_records"}}},
}

// storageColumns 各表里指向 storage 文件的列(导出随包,导入落 node 对应根目录)。
// 列值多为相对路径或 /uploads/ 前缀 URL,exporter 解析定位磁盘文件。
var storageColumns = map[string][]struct {
	Col  string
	Kind string
}{
	"organizations":  {{"logo_url", StorageUploads}},
	"articles":       {{"cover_url", StorageUploads}},
	"media_items":    {{"url", StorageUploads}, {"thumb_url", StorageUploads}},
	"image_gen_jobs": {{"result_url", StorageUploads}},
	"metric_queries": {{"screenshot_path", StorageMetric}},
}

// knownJSONIDRefs 仅作文档/告警:这些列是 JSON 内嵌 id 数组/多态引用,v1 不自动重映射,
// 迁移后由代理在 node 端复核(写入 manifest.UnresolvedLog 提示)。
var knownJSONIDRefs = map[string][]string{
	"batch_tasks":                 {"prompt_template_ids"},
	"automation_templates":        {"keyword_group_ids", "keyword_target_ids", "prompt_template_ids", "conversion_goal_ids", "target_account_ids", "media_square", "knowledge_item_ids"},
	"metric_tasks":                {"knowledge_base_ids", "keyword_group_ids"},
	"metric_automation_templates": {"knowledge_base_ids", "keyword_group_ids"},
	"knowledge_eval_cases":        {"expected_items"},
	"article_collections":         {"filter", "manual_ids"},
	"pages":                       {"layout"},
	"site_publish_logs":           {"snapshot"},
	"image_gen_jobs":              {"related_id"},
}
