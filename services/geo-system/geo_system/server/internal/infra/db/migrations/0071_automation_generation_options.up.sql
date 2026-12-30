-- ============================================================================
-- 0071 · automation_templates 新增「生成选项」字段(与单篇/批量生成对齐)。
--
-- 自动任务是定时跑的,无法在每次运行时交互配置,故把以下生成选项持久化到模板上:
--   knowledge_item_ids:   手动选择的知识库 item id 数组(JSON);NULL/空数组=自动检索全部知识库。
--   include_contact_info: 是否带联系方式;0=不带(抑制企业资料/转化目标/知识库泄露的联系方式),1=带。默认 0。
--   word_count_range:     生成字数范围(如 "1500-2000");空=用系统默认 1500-2000。
-- 字数从「提示词模板」迁移到「生成时」配置后,自动任务也在此处统一配置。
-- knowledge_item_ids 是 tenant 内 knowledge_items 的 id 数组,迁移到 node 时需复核重映射
-- (已在 migration.knownJSONIDRefs 标注,与 keyword_group_ids 等同等处理)。
-- ============================================================================
ALTER TABLE `automation_templates`
  ADD COLUMN `knowledge_item_ids` JSON NULL
    COMMENT '手动选择的知识库item id数组;NULL/空=自动检索全部',
  ADD COLUMN `include_contact_info` TINYINT NOT NULL DEFAULT 0
    COMMENT '是否带联系方式;0=不带(抑制泄露),1=带',
  ADD COLUMN `word_count_range` VARCHAR(40) NOT NULL DEFAULT ''
    COMMENT '生成字数范围(如1500-2000);空=用默认1500-2000';
