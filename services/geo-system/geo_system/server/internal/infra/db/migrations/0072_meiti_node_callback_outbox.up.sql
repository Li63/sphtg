-- ============================================================================
-- 0072 · 媒体广场:节点订单回调转发 outbox。
--
-- 独立节点订单的 customer_order_id 被中心命名空间化为 licenseID*1e9+本地id;供应商回调只打
-- 中心、而真实订单记录在节点本地,中心查不到 → 回调无法落到节点。
-- 解决:中心把解密后的回调事件(状态码+明细)入队此表,节点经 /api/v1/node/media/callbacks
-- 周期拉取并应用到本地 publish_records,回执后标记 delivered。节点懒轮询仍作最终兜底。
-- ============================================================================
CREATE TABLE `meiti_node_callback_outbox` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `license_id` BIGINT NOT NULL COMMENT '目标节点 license(由命名空间 customer_order_id 拆出)',
  `local_order_id` BIGINT NOT NULL COMMENT '节点本地 publish_records.id(命名空间取模还原)',
  `event` VARCHAR(40) NOT NULL DEFAULT '' COMMENT '回调类型:order_progress/receipt/refund/rewrite/rewrite_result',
  `status_code` INT NOT NULL DEFAULT 0 COMMENT '外部状态码1001已安排/1002已发布/1004已退稿/1011待安排;rewrite_result 时=改稿type(1同意/2拒绝),rewrite 时=0',
  `detail` TEXT COMMENT '回链/退稿原因等明细',
  `delivered_at` TIMESTAMP NULL DEFAULT NULL COMMENT '节点已应用并回执时间(NULL=未投递)',
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  KEY `idx_license_undelivered` (`license_id`, `delivered_at`, `id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='媒体广场:节点订单回调转发 outbox(中心攒,节点拉)';
