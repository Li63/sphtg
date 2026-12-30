-- 0049_wallet_credit.up.sql
-- P1 货币地基:余额钱包(wallet)+ 算力值(credit)双货币 + 各自只增流水账本。
--
-- 设计:
--   - 金额一律整数,杜绝浮点误差:余额用「分」(BIGINT),算力值用整数点数。
--   - 每租户一行余额(uk_tenant);企业/代理/超管直客统一以 tenant 维度记账。
--   - 并发防超扣:扣减走 UPDATE ... WHERE balance>=amount(InnoDB 行锁)+ RowsAffected 校验;
--     version 列仅作审计/乐观锁兜底。
--   - 流水冗余记 balance_after / credits_after,便于对账与回溯。

CREATE TABLE `wallet_balances` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `tenant_id` BIGINT UNSIGNED NOT NULL COMMENT '租户 ID',
  `balance_cents` BIGINT NOT NULL DEFAULT 0 COMMENT '余额(分),恒 >=0',
  `version` BIGINT NOT NULL DEFAULT 0 COMMENT '乐观锁/审计计数',
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_tenant` (`tenant_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='余额钱包(分)';

CREATE TABLE `credit_balances` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `tenant_id` BIGINT UNSIGNED NOT NULL COMMENT '租户 ID',
  `credits` BIGINT NOT NULL DEFAULT 0 COMMENT '算力值余量,恒 >=0',
  `version` BIGINT NOT NULL DEFAULT 0 COMMENT '乐观锁/审计计数',
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_tenant` (`tenant_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='算力值余量';

CREATE TABLE `wallet_transactions` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `tenant_id` BIGINT UNSIGNED NOT NULL,
  `delta_cents` BIGINT NOT NULL COMMENT '变动额(分),正=入账 负=扣减',
  `balance_after` BIGINT NOT NULL COMMENT '变动后余额(分),对账冗余',
  `biz_type` VARCHAR(30) NOT NULL COMMENT 'recharge/buy_credit/media_publish/refund/agent_earning/withdraw/admin_adjust',
  `ref_type` VARCHAR(30) NOT NULL DEFAULT '' COMMENT '关联单据类型',
  `ref_id` BIGINT UNSIGNED NOT NULL DEFAULT 0,
  `memo` VARCHAR(255) NOT NULL DEFAULT '',
  `operator_id` BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '触发人 user_id,0=系统',
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  KEY `idx_tenant_created` (`tenant_id`, `created_at`),
  KEY `idx_ref` (`ref_type`, `ref_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='余额流水(只增)';

CREATE TABLE `credit_transactions` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `tenant_id` BIGINT UNSIGNED NOT NULL,
  `delta` BIGINT NOT NULL COMMENT '变动算力值,正=入账 负=扣减',
  `credits_after` BIGINT NOT NULL COMMENT '变动后算力值余量,对账冗余',
  `biz_type` VARCHAR(30) NOT NULL COMMENT 'buy/consume_article/consume_image/refund/admin_adjust',
  `ref_type` VARCHAR(30) NOT NULL DEFAULT '' COMMENT '关联单据类型',
  `ref_id` BIGINT UNSIGNED NOT NULL DEFAULT 0,
  `memo` VARCHAR(255) NOT NULL DEFAULT '',
  `operator_id` BIGINT UNSIGNED NOT NULL DEFAULT 0,
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  KEY `idx_tenant_created` (`tenant_id`, `created_at`),
  KEY `idx_ref` (`ref_type`, `ref_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='算力值流水(只增)';
