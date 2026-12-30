-- 0172: GEO 体检报告全面对齐 sale 版 GEO 分析(双轨体检 + LLM 综合报告)。
--
-- 对齐点(参照 sale/client 客户 GEO 分析报告):
--   1. 体检从「单轨负面探针」升级为「双轨」:
--      - 曝光轨(新):LLM 按品牌+行业生成【不含品牌名】的求推荐型搜索词,建 unbranded
--        metric 任务,测 AI 是否会主动推荐该品牌 → visibility_task_id;
--      - 口碑轨(原):5 道带品牌名的严格负面探针(task_id,不变)。
--   2. 跑完后由 LLM 出体检综合报告(6 维度锚点评分/竞品识别/优化建议/结构化汇总),
--      结果 JSON 落 report_json;report_status: ''(未生成)|generating|done|failed。
--   3. 出题阶段的行业分析/搜索意图维度快照落 industry_analysis / search_patterns。
--
-- 存量记录 visibility_task_id=0 → 旧版单轨体检,详情/报告降级为仅口碑轨展示。
ALTER TABLE geo_checkups
    ADD COLUMN visibility_task_id BIGINT NOT NULL DEFAULT 0 COMMENT '曝光轨(unbranded求推荐词)metric任务id;0=旧版单轨记录',
    ADD COLUMN keyword_count INT NOT NULL DEFAULT 0 COMMENT '曝光轨搜索词数快照',
    ADD COLUMN industry_analysis TEXT NULL COMMENT 'LLM 行业分析(一句话赛道判断)',
    ADD COLUMN search_patterns TEXT NULL COMMENT 'LLM 搜索意图维度(JSON 字符串数组)',
    ADD COLUMN report_json LONGTEXT NULL COMMENT '体检综合报告(geocheckup.Report JSON)',
    ADD COLUMN report_status VARCHAR(16) NOT NULL DEFAULT '' COMMENT '综合报告状态:空=未生成|generating|done|failed',
    ADD COLUMN report_error VARCHAR(500) NOT NULL DEFAULT '' COMMENT '综合报告最近一次失败原因',
    ADD COLUMN report_at DATETIME NULL COMMENT '综合报告最近一次状态变更时间(generating抢锁/完成/失败均刷新)';

CREATE INDEX idx_geo_checkups_vis_task ON geo_checkups (visibility_task_id);
