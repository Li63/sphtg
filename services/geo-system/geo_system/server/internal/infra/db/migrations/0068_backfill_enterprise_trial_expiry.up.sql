-- ============================================================================
-- 0068 · 存量企业到期时间回填(消除遗留"永久")
--
-- 背景:此前 tenant.Create() 未给"到期时间"兜底,经超管建企业 / 代理建客户两条路径
-- 创建的企业 service_expires_at 落库为 NULL(= 永久不过期),等于白送无限期服务,
-- 属严重计费缺陷。代码侧已在 tenant.Create() 收口(企业默认给 general.trial_days 天试用期),
-- 本迁移负责把历史遗留的"永久"企业一并纳入试用期管理。
--
-- 规则(仅 org_type='enterprise',未软删):
--   service_expires_at = GREATEST(创建日+90天, NOW()+30天)
--   - 新近创建的:仍按"创建日+90天"给到剩余试用期;
--   - 创建已久(创建日+90天已过期)的:给 NOW()+30 天宽限,避免迁移瞬间锁死存量客户。
-- 这里硬编码 90 天而非读 general.trial_days:迁移在 app 启动注册默认配置之前执行,
-- 此刻 system_settings 可能尚无该项;90 与代码默认一致。
--
-- 代理(org_type='agent')不回填——其服务期由超管按需设置,且 agent 入口同样受 TenantGate
-- 到期门禁,误回填会把代理自己锁死。
-- service_plan 维持原值(可能是 pro/enterprise 等付费档),不强刷为 trial。
-- ============================================================================

UPDATE `organizations`
SET `service_started_at` = COALESCE(`service_started_at`, `created_at`),
    `service_expires_at` = GREATEST(
      DATE_ADD(COALESCE(`service_started_at`, `created_at`), INTERVAL 90 DAY),
      DATE_ADD(NOW(), INTERVAL 30 DAY)
    )
WHERE `service_expires_at` IS NULL
  AND `org_type` = 'enterprise'
  AND `deleted_at` IS NULL;
