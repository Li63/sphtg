-- ============================================================================
-- 0118 · AI 测评抓取「联网搜索信源」(报告信源追溯)。
--
-- 1) metric_rules.citation_selectors:抓取信源的 CSS 选择器数组(命中平台答复里的搜索结果卡片/
--    引用区)。留空=不抓信源。⚠ 各 LLM 平台「联网搜索引用」的真实 DOM 结构需【真站逆向】后由 admin
--    在规则里配置;内置规则暂留空(不臆造选择器,见「禁止假站自测」红线)。
-- 2) metric_queries.citations:抓到的真实信源链接 JSON 数组 [{link,title}],供报告信源追溯。
-- ============================================================================
ALTER TABLE `metric_rules`
  ADD COLUMN `citation_selectors` JSON
    COMMENT '抓取联网搜索信源的CSS选择器数组;留空=不抓;真实选择器需真站逆向后由admin配置' AFTER `share_config`;

ALTER TABLE `metric_queries`
  ADD COLUMN `citations` JSON
    COMMENT '答复的联网搜索信源[{link,title}],供报告信源追溯;配了规则citation_selectors才有' AFTER `retry_count`;
