-- 0057_node_content_reports.up.sql
-- 独立节点内容上报:节点内容(知识库/文章/图片)存本地,定期把统计元数据上报中心,
-- 供超管查阅各节点内容概况(资金/算力计量另走 /node/* 计量端点)。
-- 每个 license 一行,节点周期 upsert。
CREATE TABLE `node_content_reports` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `license_id` BIGINT NOT NULL COMMENT '上报来源 license',
  `agent_tenant_id` BIGINT NOT NULL COMMENT '归属代理',
  `tenants` INT NOT NULL DEFAULT 0 COMMENT '节点本地企业客户数',
  `articles` INT NOT NULL DEFAULT 0 COMMENT '节点本地文章数',
  `knowledge_items` INT NOT NULL DEFAULT 0 COMMENT '节点本地知识库条目数',
  `images` INT NOT NULL DEFAULT 0 COMMENT '节点本地图片数',
  `node_version` VARCHAR(40) NOT NULL DEFAULT '',
  `reported_at` TIMESTAMP NULL DEFAULT NULL COMMENT '最近上报时间',
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_license` (`license_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='节点内容统计上报';
