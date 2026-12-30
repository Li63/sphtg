-- node_reclaim_record  节点本地「删除客户→返还代理」幂等流水(仅节点库使用)。
-- 与 node_grant_record / node_convert_record 同构,为「删除客户退还代理」这条跨中心 saga 提供持久三态记录:
-- 节点删除客户时,把该客户【本地剩余余额/算力】(节点客户的余额/算力 100% 由代理预扣池出资,无平台赠予/客户自充)
-- 全额返还给归属代理 —— 本地把客户余额/算力扣到 0,中心 ReleaseNodePrepaid 扣回预扣池 + 退回代理中心钱包/算力。
-- 因 fed 跨网络不可与本地 DB 事务原子,用本表记录 saga,使「fed 失败 / 进程崩溃」可在启动期对账续做,绝不丢代理的钱:
--   pending     本地已软删客户 + 已清零客户本地余额/算力 + 已建记录(原子);中心退回可能未完成 → 启动对账复用同 ref_id 续做
--   completed   中心 ReleaseNodePrepaid 已按 ref_id 完成(扣池+退代理);重试直接幂等成功
-- ref_id 为稳定的中心幂等键(node{license}:delete_reclaim 的 refID),fed 重试不会重复退代理。
-- customer_tenant_id 唯一:一个客户至多删除一次(软删 RowsAffected==1 闸门保证),据此防重复返还。
CREATE TABLE `node_reclaim_record` (
  `id`                 BIGINT      NOT NULL AUTO_INCREMENT,
  `customer_tenant_id` BIGINT      NOT NULL COMMENT '被删除的企业客户(节点本地租户)',
  `ref_id`             BIGINT      NOT NULL COMMENT '绑定的稳定中心幂等键(node{license}:delete_reclaim 的 refID)',
  `balance_cents`      BIGINT      NOT NULL DEFAULT 0 COMMENT '返还的余额(分,客户删除瞬间本地剩余)',
  `credits`            BIGINT      NOT NULL DEFAULT 0 COMMENT '返还的算力值(客户删除瞬间本地剩余)',
  `status`             VARCHAR(20) NOT NULL DEFAULT 'pending' COMMENT 'pending/completed',
  `created_at`         TIMESTAMP   NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at`         TIMESTAMP   NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_node_reclaim_customer` (`customer_tenant_id`),
  KEY `idx_node_reclaim_status` (`status`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
