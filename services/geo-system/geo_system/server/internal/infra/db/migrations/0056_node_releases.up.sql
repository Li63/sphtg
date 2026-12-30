-- 0056_node_releases.up.sql
-- 发布包构建记录(P6.2「中心现编现打」)。
--
-- 中心服务器现场 go build geo-server + 组包(二进制 + 节点 config + 启动脚本 + VERSION),
-- 产物落 storage/releases。节点凭 license 拉取最新版做更新。
CREATE TABLE `node_releases` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `version` VARCHAR(60) NOT NULL COMMENT '版本号(唯一)',
  `filename` VARCHAR(200) NOT NULL DEFAULT '' COMMENT '产物文件名(相对 releases 目录)',
  `size_bytes` BIGINT NOT NULL DEFAULT 0,
  `sha256` VARCHAR(64) NOT NULL DEFAULT '' COMMENT '产物 sha256(节点校验完整性)',
  `target` VARCHAR(40) NOT NULL DEFAULT '' COMMENT '目标平台 如 linux/amd64',
  `status` VARCHAR(20) NOT NULL DEFAULT 'building' COMMENT 'building/ready/failed',
  `error_msg` VARCHAR(500) NOT NULL DEFAULT '',
  `notes` VARCHAR(500) NOT NULL DEFAULT '' COMMENT '版本备注',
  `built_by` BIGINT NOT NULL DEFAULT 0 COMMENT '触发构建的超管 user id',
  `built_at` TIMESTAMP NULL DEFAULT NULL COMMENT '构建完成时间',
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_version` (`version`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='发布包构建记录';
