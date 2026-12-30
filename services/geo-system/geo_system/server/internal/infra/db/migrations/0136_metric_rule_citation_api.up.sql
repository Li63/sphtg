-- ============================================================================
-- 0136 · AI 测评「网络层信源抽取」(citation_api)。
--
-- 动机:个别平台(腾讯元宝)联网搜索的信源**真实 URL 不在 DOM**(引用列表 .hyc-...ref-list 只渲染
-- 源名/图标,URL 在 JS 状态、点击时才取),DOM 抽取(citation_selectors)拿不到。但信源完整地走
-- 对话流 API(POST /api/chat/<id>,SSE):data:{"type":"searchGuid","docs":[{url,title,...}]}。
-- 故新增 citation_api:配了它,prober 抓该 API 响应体,按 docs 数组解析出 {link,title} 信源,
-- 作为 DOM 抽取(citation_selectors)拿不到时的网络层来源。
--
-- metric_rules.citation_api JSON DSL:
--   { url_pattern, format(sse/jsonl/json), type_path, type_value, docs_path, url_field, title_field }
-- 留空 = 不启用(走 DOM citation_selectors)。⚠ 仅 Python 引擎支持(go-rod 不抓响应体)。
-- ============================================================================
ALTER TABLE `metric_rules`
  ADD COLUMN `citation_api` JSON
    COMMENT '网络层信源抽取DSL{url_pattern,format,type_path,type_value,docs_path,url_field,title_field};留空=走DOM citation_selectors' AFTER `answer_api`;
