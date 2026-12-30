-- ============================================================================
-- 0135 · AI 测评「网络层答案抽取」(answer_api)。
--
-- 动机:个别平台(纳米AI bot.n.cn)的答案由自定义渲染器(easy-render)绘制,**不进 light DOM**
-- (实测终态 0 DOM 文本 + 空白截图),但答案完整地走流式 API(POST /api/nami_ai/chat,SSE)。
-- DOM 抽取对这类平台无解,故新增 answer_api:配了它,prober 在答复期抓该 API 响应体并解析出答案,
-- 作为 DOM 抽取为空时的兜底(DOM 能抽到照旧走 DOM,行为零变)。
--
-- metric_rules.answer_api JSON DSL:
--   { url_pattern, format(sse/jsonl/json), text_path, type_path, type_value, prefer_longest }
-- 留空 = 不启用网络层抽取(绝大多数平台)。
-- ⚠ 截图/分享仍依赖 UI 渲染,纳米AI 这类空白页只能拿到答案文本(用于品牌命中/可见度分析)。
-- ============================================================================
ALTER TABLE `metric_rules`
  ADD COLUMN `answer_api` JSON
    COMMENT '网络层答案抽取DSL{url_pattern,format,text_path,type_path,type_value,prefer_longest};留空=不启用,走DOM抽取' AFTER `citation_selectors`;
