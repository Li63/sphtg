-- 节点模式「充值即扣代理」预付费改造:代理级预扣池 + 赦免幂等标记。
--
-- 背景:节点(独立部署)原来"给客户充值"凭空增发(AdminAdjust 无对手方)、真实成本在客户消费时
-- 才回中心扣代理批发额度。改造后:充值时即 1:1 扣代理中心额度并转入预扣池;消费时从预扣池核销
-- (不再二次扣代理),并把"零售−批发"差价利润结给代理中心钱包。
--
--   node_prepaid_pool   按【代理】聚合的预扣池(一个代理一行,跨其名下所有节点共享)。
--                       充值:pool += 充值额;消费核销:pool -= 客户零售价;退款:pool += 退回额。
--                       pool_credits 对应算力(文章/图片/测评),pool_cents 对应余额(媒体广场发文)。
--   node_amnesty_seed   赦免幂等标记(一节点一行):升级时把节点存量本地客户余额一次性写入预扣池
--                       (不补扣代理),据此防重复赦免。

CREATE TABLE `node_prepaid_pool` (
  `id`              BIGINT      NOT NULL AUTO_INCREMENT,
  `agent_tenant_id` BIGINT      NOT NULL COMMENT '归属代理租户 id(预扣池按代理聚合)',
  `pool_credits`    BIGINT      NOT NULL DEFAULT 0 COMMENT '算力预扣池余量(零售口径);充值入、消费核销出',
  `pool_cents`      BIGINT      NOT NULL DEFAULT 0 COMMENT '余额预扣池余量(分,零售口径);媒体发文核销',
  `version`         BIGINT      NOT NULL DEFAULT 0 COMMENT '乐观锁审计计数',
  `created_at`      TIMESTAMP   NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at`      TIMESTAMP   NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_node_prepaid_agent` (`agent_tenant_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE `node_amnesty_seed` (
  `id`              BIGINT      NOT NULL AUTO_INCREMENT,
  `license_id`      BIGINT      NOT NULL COMMENT '节点授权 id(赦免按节点一次性)',
  `agent_tenant_id` BIGINT      NOT NULL COMMENT '归属代理',
  `credits`         BIGINT      NOT NULL DEFAULT 0 COMMENT '赦免写入预扣池的算力(节点存量本地客户算力合计)',
  `cents`           BIGINT      NOT NULL DEFAULT 0 COMMENT '赦免写入预扣池的余额(分)',
  `created_at`      TIMESTAMP   NULL DEFAULT CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_node_amnesty_license` (`license_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

-- node_grant_record  节点本地「给客户充值」幂等流水(仅节点库使用)。
-- 用客户端幂等键(idem_key,每次打开充值弹窗生成一次、跨重试复用)去重,使「丢响应后用户重试」不会
-- 用新 refID 把代理重复扣费。ref_id 为本记录绑定的稳定中心幂等键;status 跟踪 saga:
--   pending     已建记录,中心扣费/本地入账可能未完成 → 重试复用同 ref_id 续做(中心按 ref_id 幂等)
--   completed   本地入账已提交(与扣费原子);重试直接幂等成功
--   rolled_back 本地入账失败已撤销中心预扣;同 idem_key 重试拒绝(提示重新发起)
CREATE TABLE `node_grant_record` (
  `id`                 BIGINT      NOT NULL AUTO_INCREMENT,
  `idem_key`           VARCHAR(64) NOT NULL COMMENT '客户端幂等键(每次充值意图唯一,跨重试稳定)',
  `customer_tenant_id` BIGINT      NOT NULL COMMENT '受充值的企业客户',
  `ref_id`             BIGINT      NOT NULL COMMENT '绑定的稳定中心幂等键(node{license}:grant 的 refID)',
  `balance_cents`      BIGINT      NOT NULL DEFAULT 0 COMMENT '本次充值余额(分)',
  `credits`            BIGINT      NOT NULL DEFAULT 0 COMMENT '本次充值算力',
  `status`             VARCHAR(20) NOT NULL DEFAULT 'pending' COMMENT 'pending/completed/rolled_back',
  `created_at`         TIMESTAMP   NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at`         TIMESTAMP   NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_node_grant_idem` (`idem_key`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
