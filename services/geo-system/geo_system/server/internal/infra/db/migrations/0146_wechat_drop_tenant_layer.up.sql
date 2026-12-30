-- ============================================================================
-- 0146 · 废弃「企业自有公众号(owner_type='tenant')」层。
--
-- 公众号能力重构为「中心/代理配置 → 下发给企业客户(运营学堂)」:企业客户关注其
-- 上级(代理/中心)号、绑定本企业接收通知/知识;企业自己的 AI 官网不再有自有号。
--
-- 清理 tenant 号的配置数据(账号 / 关注者 / 菜单 / 自动回复)。
-- ⚠ 保留 `leads`(含 source='wechat_follow' 历史客资):属业务/CRM 记录,绝不删除。
-- 同时删除已被 0144 wechat_push_rules 取代的弃用列。
-- ============================================================================

-- 先删子表(引用 tenant 号 id),再删账号本身。
DELETE FROM `wechat_menus`
  WHERE `mp_account_id` IN (SELECT `id` FROM `wechat_official_accounts` WHERE `owner_type`='tenant');
DELETE FROM `wechat_auto_replies`
  WHERE `mp_account_id` IN (SELECT `id` FROM `wechat_official_accounts` WHERE `owner_type`='tenant');
DELETE FROM `wechat_followers`
  WHERE `mp_account_id` IN (SELECT `id` FROM `wechat_official_accounts` WHERE `owner_type`='tenant');
DELETE FROM `wechat_official_accounts` WHERE `owner_type`='tenant';

-- 删弃用列(已由 wechat_push_rules 承载)。
ALTER TABLE `wechat_official_accounts`
  DROP COLUMN `push_report_enabled`,
  DROP COLUMN `push_batch_enabled`,
  DROP COLUMN `push_alarm_enabled`,
  DROP COLUMN `report_template_id`,
  DROP COLUMN `batch_template_id`,
  DROP COLUMN `alarm_template_id`,
  DROP COLUMN `alarm_score_threshold`;
