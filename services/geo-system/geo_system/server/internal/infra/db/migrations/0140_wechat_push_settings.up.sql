-- ============================================================================
-- 0140 · 微信公众号主动推送(需求3)。
--
-- 形态:企业运营人员扫「运营关注」二维码(scene=ops_<tenantID>)关注公众号,被标记 is_operator=1
-- (与 C 端客资关注者区分,不落客资)。系统在「每日/任务报告生成完成」「批量发布完成」「数据看板
-- 评分告警」三类事件后,经【模板消息 + 跳转报告页链接】推送给运营关注者(微信不能直接推 PDF 文件)。
--
-- wechat_official_accounts 增推送开关 + 三类模板 id + 告警阈值;wechat_followers 增 is_operator。
-- 模板消息需公众号(认证服务号)后台已审核 template_id,运营在配置页填入。
-- ============================================================================

ALTER TABLE `wechat_official_accounts`
  ADD COLUMN `push_report_enabled` TINYINT(1) NOT NULL DEFAULT 0 COMMENT '报告生成完成推送开关',
  ADD COLUMN `push_batch_enabled`  TINYINT(1) NOT NULL DEFAULT 0 COMMENT '批量发布完成推送开关',
  ADD COLUMN `push_alarm_enabled`  TINYINT(1) NOT NULL DEFAULT 0 COMMENT '看板评分告警推送开关',
  ADD COLUMN `report_template_id`  VARCHAR(64) NOT NULL DEFAULT '' COMMENT '报告完成 模板消息 template_id',
  ADD COLUMN `batch_template_id`   VARCHAR(64) NOT NULL DEFAULT '' COMMENT '批量发布完成 模板消息 template_id',
  ADD COLUMN `alarm_template_id`   VARCHAR(64) NOT NULL DEFAULT '' COMMENT '评分告警 模板消息 template_id',
  ADD COLUMN `alarm_score_threshold` INT NOT NULL DEFAULT 60 COMMENT '综合评分低于该值触发告警(<=0 视为关闭阈值,仅可见度为0时告警)';

ALTER TABLE `wechat_followers`
  ADD COLUMN `is_operator` TINYINT(1) NOT NULL DEFAULT 0 COMMENT '1=企业运营人员(经运营关注二维码 ops_<tenantID> 关注),接收报告/批量/告警推送,不落客资';
