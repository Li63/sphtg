-- 0167 · 企业站群分配 + 已开通子站镜像
-- tenant_station_group:某企业被分配了哪个站群账号 + 子站配额(超管/代理分配)。
-- tenant_station_subsites:该企业已开通子站的本地镜像(权威在 web_group,这里供 GEO 展示/发布选择/对账)。
CREATE TABLE `tenant_station_group` (
  `id`            BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `tenant_id`     BIGINT NOT NULL COMMENT '企业组织 id',
  `account_id`    BIGINT NOT NULL COMMENT 'station_group_accounts.id',
  `subsite_quota` INT    NOT NULL DEFAULT 0 COMMENT '分给该企业的子站配额',
  `assigned_by`   BIGINT NOT NULL DEFAULT 0 COMMENT '分配操作者 user id',
  `status`        TINYINT(1) NOT NULL DEFAULT 1,
  `created_at`    TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at`    TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_tenant_account` (`tenant_id`, `account_id`),
  KEY `idx_tenant` (`tenant_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='企业站群分配';

CREATE TABLE `tenant_station_subsites` (
  `id`                BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `tenant_id`         BIGINT NOT NULL,
  `account_id`        BIGINT NOT NULL,
  `remote_subsite_id` BIGINT UNSIGNED NOT NULL COMMENT 'web_group sg_site.id',
  `subsite_url`       VARCHAR(255) NOT NULL DEFAULT '',
  `region_name`       VARCHAR(40)  NOT NULL DEFAULT '',
  `master_domain`     VARCHAR(190) NOT NULL DEFAULT '',
  `status`            TINYINT(1)   NOT NULL DEFAULT 1,
  `created_at`        TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at`        TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_account_remote` (`account_id`, `remote_subsite_id`),
  KEY `idx_tenant` (`tenant_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='企业已开通子站镜像';
