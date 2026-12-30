-- 0034_conversion_goal_contact_result.up.sql
--
-- 转化目标 conversion_goals 增加 contact_result 字段:
--   - 用于让 AI 生成文章末尾 CTA 时,落到具体可联系的结果(微信号 / 电话 / 链接 / 二维码图 等)。
--   - 旧记录默认空字符串;前端会在编辑时强制要求非空,避免 AI 在文章里瞎编联系方式。
--
-- 兼容性:
--   - 字段允许空字符串以承载历史数据(应用层 Create/Update 仍校验非空)。
--   - 现有 name + description 维持原语义不变。

ALTER TABLE `conversion_goals`
  ADD COLUMN `contact_result` VARCHAR(500) NOT NULL DEFAULT ''
      COMMENT '转化结果:微信号/电话/链接/二维码图等可被文章 CTA 引用的具体值'
      AFTER `description`;
