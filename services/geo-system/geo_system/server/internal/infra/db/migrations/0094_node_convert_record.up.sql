-- node_convert_record  节点本地「客户余额兑算力」幂等流水(仅节点库使用)。
-- 与 node_grant_record 同构,为「余额兑算力」这条 saga 提供持久三态记录,消除「中心已折算 pool_cents→pool_credits
-- 但本地扣余额/加算力提交前进程崩溃」造成的「池≠Σ客户本地」永久漂移:
-- 用客户端幂等键(idem_key,每次打开兑换弹窗生成一次、跨重试复用)去重,使「丢响应/崩溃后重试」复用同一稳定 ref_id
-- (中心 ConvertCredits 按 ref_id 幂等,池不二次动)。status 跟踪 saga:
--   pending     已建记录,中心折算/本地入账可能未完成 → 重试复用同 ref_id 续做;启动期对账可据此续做或回滚
--   completed   本地「扣余额+加算力」已与 status 原子提交;重试直接幂等成功
--   rolled_back 本地入账失败已撤销中心池折算;同 idem_key 重试拒绝(提示重新发起)
CREATE TABLE `node_convert_record` (
  `id`                 BIGINT      NOT NULL AUTO_INCREMENT,
  `idem_key`           VARCHAR(64) NOT NULL COMMENT '客户端幂等键(每次兑换意图唯一,跨重试稳定)',
  `customer_tenant_id` BIGINT      NOT NULL COMMENT '发起兑换的企业客户',
  `ref_id`             BIGINT      NOT NULL COMMENT '绑定的稳定中心幂等键(node{license}:convert 的 refID)',
  `spend_cents`        BIGINT      NOT NULL DEFAULT 0 COMMENT '本次消耗余额(分)',
  `credits`            BIGINT      NOT NULL DEFAULT 0 COMMENT '本次折得算力(中心权威比例)',
  `status`             VARCHAR(20) NOT NULL DEFAULT 'pending' COMMENT 'pending/completed/rolled_back',
  `created_at`         TIMESTAMP   NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at`         TIMESTAMP   NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_node_convert_idem` (`idem_key`),
  KEY `idx_node_convert_status` (`status`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
