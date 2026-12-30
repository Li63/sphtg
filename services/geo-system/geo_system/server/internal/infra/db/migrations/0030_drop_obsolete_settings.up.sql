-- 0030_drop_obsolete_settings.up.sql
--
-- 清理 system_settings 表中已废弃的 3 个分类共 8 条配置行。
--
-- 背景:
--   原本超管的"系统设置"页面会暴露 worker / llm / ratelimit 三组参数,
--   其中除 worker.generate_concurrency / worker.generate_job_interval_ms
--   之外的 6 项从未被任何业务代码读取(纯摆设),而剩下的 2 项也在本次
--   重构后改为 generation 包内的硬编码常量(workerConcurrency = 16),
--   不再走 systemsettings。因此这 8 行历史数据已无任何代码引用,留在
--   表里只会让超管在 DB / 后台未来的导出里看到"幽灵"配置。
--
-- 影响:
--   - 业务零影响(已无 Get/Bool/Int/String 调用读这些 key)
--   - admin "系统设置" 页面在前端层 categoryLabels 中已删 llm/worker/
--     ratelimit 的标签,后端 AllSpecs 也已删对应 Spec,此后 RegisterDefaults
--     不会再补回这些行。
--
-- 回滚:
--   见 0030_drop_obsolete_settings.down.sql,会重新插回旧默认值;同时旧
--   版本 server 启动时 RegisterDefaults 也会按 spec 自动补,二者幂等。

DELETE FROM `system_settings`
WHERE `category` IN ('worker', 'llm', 'ratelimit');
