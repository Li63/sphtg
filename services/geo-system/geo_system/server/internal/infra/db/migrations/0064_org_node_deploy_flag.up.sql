-- ============================================================================
-- 0064 · organizations 新增「独立部署入口」开关。
--
-- 仅对 org_type='agent' 行有意义:超管开启后该代理端才显示「独立部署」并放行发布包接口。
-- 默认 0(关闭),存量代理升级后不会被动开启;签发 node license 时由后端自动置 1,
-- 吊销且无其它有效 license 时自动置 0。
-- ============================================================================
ALTER TABLE `organizations`
  ADD COLUMN `node_deploy_enabled` TINYINT(1) NOT NULL DEFAULT 0
    COMMENT '独立部署入口;0=关闭 1=开放(仅 org_type=agent 有意义)' AFTER `automation_review_required`;
