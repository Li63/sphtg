-- 0030_drop_obsolete_settings.down.sql
--
-- 回滚 0030:把 8 条废弃 settings 行重新插回,默认值与 spec 删除前一致。
--
-- 说明:
--   - 用 INSERT IGNORE 保证幂等:如果旧版本 server 在 down 之前先重启过,
--     RegisterDefaults 会按 spec 自动 Create 插入,这里就会 IGNORE 重复键。
--   - description 字段沿用旧 spec 的描述文案。

INSERT IGNORE INTO `system_settings` (`category`, `setting_key`, `setting_value`, `description`, `created_at`, `updated_at`) VALUES
  ('llm',       'default_model',           '',    '未指定模型时使用的默认值;空 = 用 provider 自身 model 字段', NOW(), NOW()),
  ('llm',       'stream_timeout_sec',      '180', 'SSE 流式生成单次最长时长(秒)',                              NOW(), NOW()),
  ('llm',       'heartbeat_interval_sec',  '15',  'SSE 心跳间隔(秒);防 nginx/浏览器 60s 断流',                 NOW(), NOW()),
  ('worker',    'generate_concurrency',    '2',   '文章生成 worker 并发线程数(改后 5s 内生效,无需重启)',      NOW(), NOW()),
  ('worker',    'generate_job_interval_ms','0',   '每个生成任务完成后线程的间隔(毫秒);0 = 立即拉下一条',      NOW(), NOW()),
  ('worker',    'generate_max_retries',    '0',   '单条生成失败时的最大重试次数;0 = 不重试,直接标 failed',    NOW(), NOW()),
  ('ratelimit', 'api_per_min',             '120', '每用户每分钟 API 调用上限(0 = 不限制)',                     NOW(), NOW()),
  ('ratelimit', 'generate_per_hour',       '60',  '每企业每小时 AI 生成上限(0 = 不限制)',                      NOW(), NOW());
