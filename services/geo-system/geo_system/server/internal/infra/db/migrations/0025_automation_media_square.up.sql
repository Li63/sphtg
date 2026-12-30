-- 0025 自动任务模板支持媒体广场渠道。
--
-- 业务背景:
--   企业可在模板里勾选若干外部媒体资源 id;每次模板触发生成文章后,
--   除了已有的"目标平台账号发布",还会按这份名单创建媒体广场投放(待超管审核)。
--
-- 字段类型:JSON,默认 NULL,代表"该模板不使用媒体广场渠道"。
ALTER TABLE `automation_templates`
  ADD COLUMN `media_square` JSON NULL
    COMMENT '媒体广场渠道配置;JSON 结构见 chaojimeijie.AutomationExtra'
    AFTER `auto_cover`;
