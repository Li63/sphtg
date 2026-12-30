-- 0026 下线"通用 API 平台发布器"。
--
-- 背景:
--   早期 platform_publish_rules.publish_kind='api' 允许超管在 UI 上配 endpoint/method/auth
--   就能发布到任意第三方 API。实际上每家代理商签名规则差异极大,通用配置无法覆盖,
--   现已改为"每对接一家专用 driver"的方式(首例:chaojimeijie/媒体广场)。
--
-- 数据迁移策略:
--   1) 把存量 publish_kind='api' 的规则统一改回 'browser' + 停用(enabled=0),
--      避免删行让外键 / 引用悬空;
--   2) 清空 api_* 字段,防止误用残留配置;
--   3) 表结构(schema)不动 — 旧 api_* 列保留,这样如果未来需要回滚此次清理,
--      用代码侧重新启用即可,不必再做表结构演进。
UPDATE `platform_publish_rules`
SET
  `publish_kind` = 'browser',
  `enabled` = 0,
  `api_endpoint` = '',
  `api_method` = 'POST',
  `api_auth` = NULL,
  `api_async` = 0,
  `api_fetch_url` = ''
WHERE `publish_kind` = 'api';

-- platform_accounts 同步:存量 publish_kind='api' 的账号也归一到 browser,
-- 避免 portal 端 GET 时前端解析失败。
UPDATE `platform_accounts`
SET `publish_kind` = 'browser'
WHERE `publish_kind` = 'api';
