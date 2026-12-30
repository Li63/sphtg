-- ============================================================================
-- 0156 · 自动任务模板挂「敏感话术模板」多选(配合 0154)。
--
-- 单篇/批量生成的敏感话术选择随请求传参即可;自动任务定时跑无交互,故把所选模板 id 列表
-- 持久化到 automation_templates 上(与 knowledge_item_ids 等同构的 JSON 数组列)。
-- executor 每次运行现解析现展开词表:模板词条后续编辑对既有自动任务即时生效。
-- ============================================================================
ALTER TABLE automation_templates
  ADD COLUMN sensitive_template_ids JSON NULL
    COMMENT '所选敏感话术模板 id JSON 数组;NULL/空=不启用(迁移0156)'
    AFTER generate_summary;
