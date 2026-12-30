-- ============================================================================
-- 0074 · 关键词矩阵「面向客户」+ AI 测评提问生成多维度改造。
--
-- 1) keyword_groups.target_customer: 面向客户(大类 + 细分行业列表),JSON。
--    形如 {"category":"制造企业","industries":["玻璃钢","纺织","燃气"]}。
--    不参与笛卡尔展开,仅作生成/提问的人设语境。
--
-- 2) metric_tasks / metric_automation_templates: 测评提问改为依赖
--    知识库 + 随机文章标题 + 关键词矩阵(多选/全选/随机N/轮流N),新增承载字段:
--      keyword_group_ids:    候选矩阵池(JSON 数组);NULL/空=全选本企业全部矩阵。
--      keyword_strategy:     选词策略 all / random / rotate(rotate 仅自动模板有意义)。
--      keyword_pick_count:   随机N/轮流N 的 N(运行时强制 ≤3)。
--    (文章标题"有就自动":企业有已发文章则自动取≤50条标题注入提问,无需开关字段。)
--    metric_automation_templates 额外:
--      keyword_rotate_cursor: 轮流(rotate)游标,每次派发后前移。
--
-- keyword_group_ids 是 tenant 内 keyword_groups 的 id 数组,迁移到 node 时需复核重映射
-- (已在 migration.knownJSONIDRefs 标注,与 automation_templates.keyword_group_ids 同等处理)。
-- ============================================================================

ALTER TABLE `keyword_groups`
  ADD COLUMN `target_customer` JSON NULL
    COMMENT '面向客户:{category:大类, industries:[细分行业]};不参与笛卡尔,仅作人设语境';

ALTER TABLE `metric_tasks`
  ADD COLUMN `keyword_group_ids` JSON NULL
    COMMENT '候选关键词矩阵ID(JSON数组);NULL/空=全选本企业全部矩阵',
  ADD COLUMN `keyword_strategy` VARCHAR(20) NOT NULL DEFAULT 'all'
    COMMENT '选词策略:all(用全部)/random(随机N)',
  ADD COLUMN `keyword_pick_count` TINYINT NOT NULL DEFAULT 0
    COMMENT '随机/轮流时用几个矩阵(运行时强制≤3);0=未设';

ALTER TABLE `metric_automation_templates`
  ADD COLUMN `keyword_group_ids` JSON NULL
    COMMENT '候选关键词矩阵ID(JSON数组);NULL/空=全选本企业全部矩阵',
  ADD COLUMN `keyword_strategy` VARCHAR(20) NOT NULL DEFAULT 'all'
    COMMENT '选词策略:all(用全部)/random(随机N)/rotate(轮流N)',
  ADD COLUMN `keyword_pick_count` TINYINT NOT NULL DEFAULT 0
    COMMENT '随机/轮流时用几个矩阵(运行时强制≤3);0=未设',
  ADD COLUMN `keyword_rotate_cursor` INT NOT NULL DEFAULT 0
    COMMENT '轮流(rotate)游标,每次派发后前移';

-- 3) automation_templates(自动发文模板):面向客户二次分析开关 + 外发媒体轮流游标。
ALTER TABLE `automation_templates`
  ADD COLUMN `analyze_target_customer` TINYINT NOT NULL DEFAULT 0
    COMMENT '生成前对所选矩阵的面向客户做二次分析(0=关,1=开)',
  ADD COLUMN `media_rotate_cursor` INT NOT NULL DEFAULT 0
    COMMENT '外发媒体轮流(rotate)游标,每次派发后前移';

-- 4) articles.keyword_group_id 已移至独立迁移 0075(幂等补列)。
--    原因:本迁移(0074)早期版本不含该列,部分库已把 schema_migrations 记为 74=已应用;
--    golang-migrate 不会重跑已应用版本,故事后在 0074 内追加加列对这些库无效 —— 缺列会让
--    saveArticle 落库报 Error 1054 (Unknown column 'keyword_group_id')。改由 0075 幂等补齐,
--    同时兼容「已应用旧版 0074 的库」与「全新安装的库」两种状态。
