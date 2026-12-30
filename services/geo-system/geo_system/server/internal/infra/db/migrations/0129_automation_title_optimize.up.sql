-- ============================================================================
-- 0129 · automation_templates 新增标题处理两开关 title_add_time_label / title_optimize。
--
-- 根治 bug:自动任务过去直接拿「关键词矩阵展开首词(拓词原文)」当文章标题,既不加时间标签、
-- 也不做二次优化,导致标题就是裸长尾词(如「去XX医院种植牙」),且跨多次运行可能完全重复 ——
-- 与单篇/批量手动生成的「时间标签 + 二次优化」标题口径严重不一致。
--
-- 这两个开关与单篇/批量生成同语义、同默认值(均默认开):
--   title_add_time_label 1=标题前加「YYYY年M月」时间标签(默认开)
--   title_optimize       1=LLM 把拓词二次优化为更具传播力的标题(默认开)
-- 配合既有 include_brand_in_title(迁移 0121,默认关)构成与手动「标题方向」一致的三开关。
--
-- 默认 1:存量自动任务模板【立即】启用时间标签 + 二次优化,无需用户逐个重配即修复裸标题问题。
-- ============================================================================
ALTER TABLE `automation_templates`
  ADD COLUMN `title_add_time_label` TINYINT(1) NOT NULL DEFAULT 1
    COMMENT '自动任务标题加「YYYY年M月」时间标签:1=开(默认) 0=关;与单篇/批量同口径' AFTER `analyze_target_customer`,
  ADD COLUMN `title_optimize` TINYINT(1) NOT NULL DEFAULT 1
    COMMENT '自动任务标题二次优化(LLM 把拓词改写为更具传播力的标题):1=开(默认) 0=关' AFTER `title_add_time_label`;
