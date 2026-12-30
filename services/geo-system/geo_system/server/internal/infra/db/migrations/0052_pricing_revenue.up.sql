-- 0052_pricing_revenue.up.sql
-- P4 差价计费 + 三方分账。
--
-- 模型回顾(已定):
--   算力值:兑换率固定,差价做在"每个动作消耗多少算力值"(消耗量按层级)。
--           档位:cost(成本)< agent(超管对代理)≤ agent_customer(代理对其客户);
--                 direct(超管对直客)。逐级累加分账。
--   媒体广场:按媒体底价区间阶梯加价(绝对值/百分比),逐级累加。
--   分账:成本→平台、超管加价→超管收益、代理加价→代理收益(进代理 wallet,可提现)。

-- 算力值各档消耗量
CREATE TABLE `credit_pricing` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `action` VARCHAR(20) NOT NULL COMMENT 'article|image',
  `level` VARCHAR(20) NOT NULL COMMENT 'cost|agent|direct|agent_customer',
  `scope_id` BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '0=超管设(cost/agent/direct);代理租户ID=该代理设(agent_customer)',
  `amount` BIGINT NOT NULL DEFAULT 0 COMMENT '该档每次消耗的算力值',
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_action_level_scope` (`action`, `level`, `scope_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='算力值各档消耗量';

-- 媒体广场价格区间阶梯加价规则
CREATE TABLE `pricing_rules` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `scope` VARCHAR(20) NOT NULL COMMENT 'platform|agent',
  `scope_id` BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '0=超管;代理租户ID=该代理',
  `target` VARCHAR(20) NOT NULL COMMENT 'agent|direct|agent_customer',
  `tiers_json` JSON NULL COMMENT '[{min_cents,max_cents,type:fixed|percent,value}] 按底价区间命中,value 为加价(分或百分比×100)',
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_scope_target` (`scope`, `scope_id`, `target`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='媒体广场差价规则';

-- 分账明细(对账核心,只增)
CREATE TABLE `revenue_shares` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `event_type` VARCHAR(30) NOT NULL COMMENT 'credit_article|credit_image|media_publish',
  `ref_type` VARCHAR(30) NOT NULL DEFAULT '',
  `ref_id` BIGINT UNSIGNED NOT NULL DEFAULT 0,
  `payer_tenant_id` BIGINT UNSIGNED NOT NULL COMMENT '消费方租户',
  `agent_tenant_id` BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '消费方所属代理;0=直客',
  `gross_cents` BIGINT NOT NULL COMMENT '消费总额(分);算力值事件按兑换率折算',
  `gross_credits` BIGINT NOT NULL DEFAULT 0 COMMENT '算力值事件消耗的算力值(媒体事件为0,退款按此返还)',
  `platform_cost_cents` BIGINT NOT NULL DEFAULT 0 COMMENT '平台成本(媒体=付超级媒介;算力=成本档折算)',
  `super_profit_cents` BIGINT NOT NULL DEFAULT 0 COMMENT '超管利润',
  `agent_profit_cents` BIGINT NOT NULL DEFAULT 0 COMMENT '代理利润(已入代理 wallet)',
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  KEY `idx_agent` (`agent_tenant_id`, `created_at`),
  KEY `idx_payer` (`payer_tenant_id`, `created_at`),
  KEY `idx_ref` (`ref_type`, `ref_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='三方分账明细';

-- 代理提现申请
CREATE TABLE `withdrawals` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `agent_tenant_id` BIGINT UNSIGNED NOT NULL,
  `amount_cents` BIGINT NOT NULL,
  `status` VARCHAR(20) NOT NULL DEFAULT 'pending' COMMENT 'pending|approved|paid|rejected',
  `reviewer_id` BIGINT UNSIGNED NOT NULL DEFAULT 0,
  `note` VARCHAR(500) NOT NULL DEFAULT '',
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  `paid_at` TIMESTAMP NULL DEFAULT NULL,
  PRIMARY KEY (`id`),
  KEY `idx_agent` (`agent_tenant_id`, `created_at`),
  KEY `idx_status` (`status`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='代理提现申请';

-- 算力值默认档位(超管可在配置页调整;成本<代理<直客,保证不亏)
INSERT INTO `credit_pricing` (`action`,`level`,`scope_id`,`amount`) VALUES
  ('article','cost',0,8),  ('article','agent',0,10), ('article','direct',0,12),
  ('image','cost',0,3),    ('image','agent',0,4),    ('image','direct',0,5);
