-- ============================================================================
-- 0096 · 关键词矩阵「拓词模式」开关 + AI 拓词缓存 + 机械组合模式
--
-- 背景:旧实现把 5 维矩阵【全维笛卡尔】硬拼成长尾词(region×prefix×core×industry×suffix),
--   产出"上海专业的GEO优化上海B2B制造业哪家好"这类地区重复、生硬、不像真实搜索的串,
--   再被整组喂进文章 → 正文开头加粗堆词。本迁移把拓词改成可按矩阵选择的两种方式:
--
--   expand_mode = 'ai'         默认。建矩阵/刷新时调 LLM 生成【自然长尾词】,落 ai_keywords 缓存,
--                              下游(批量/自动任务/AI 测评词池)读缓存零 LLM 成本复用。
--   expand_mode = 'mechanical' 复刻旧项目的确定性组合:combine_modes 是【多组】模式,每组选哪几维、
--                              定拼接顺序(如 [region,core,industry]),各组各自笛卡尔积并集去重。
--
-- combine_modes 形如 [["region","core","industry"],["core","suffix"]];为空时回落一组
--   "以核心词为锚"的自然默认组合(core / core+industry / region+core / core+suffix / …)。
-- ai_keywords  形如 ["上海B2B制造业GEO优化怎么选", ...];为空时 ai 模式临时回落机械组合,保证拓词永不空。
--
-- 既有矩阵:expand_mode 默认 'ai' 但 ai_keywords 为空 → Expand 自动回落机械默认组合(已比旧全维自然),
--   用户在矩阵编辑页点「重新生成拓词」即填充 AI 词。无需数据回填。
-- ============================================================================

ALTER TABLE `keyword_groups`
  ADD COLUMN `expand_mode` VARCHAR(16) NOT NULL DEFAULT 'ai'
    COMMENT '拓词模式:ai(LLM 自然长尾词,读 ai_keywords 缓存)/mechanical(combine_modes 确定性组合)' AFTER `target_customer`,
  ADD COLUMN `combine_modes` JSON NULL
    COMMENT '机械模式的多组组合:[[维度key,...],...],维度key∈{region,prefix,core,industry,suffix};空=锚定核心词的默认组合' AFTER `expand_mode`,
  ADD COLUMN `ai_keywords` JSON NULL
    COMMENT 'AI 拓词缓存(建矩阵/刷新时落库):[长尾词,...];空=ai 模式临时回落机械组合' AFTER `combine_modes`;
