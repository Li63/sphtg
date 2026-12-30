-- 0176 · web_group 节点授权约束。
-- 复用现有 node_licenses 的高熵密钥和吊销/到期语义，增加站群实例专用域名池、总配额与可选指纹。
ALTER TABLE `node_licenses`
  ADD COLUMN `station_group_enabled` TINYINT(1) NOT NULL DEFAULT 0
    COMMENT '是否允许此授权运行 web_group 节点' AFTER `expires_at`,
  ADD COLUMN `station_group_domains` TEXT NULL
    COMMENT '允许的主域名池(JSON 字符串数组)' AFTER `station_group_enabled`,
  ADD COLUMN `station_group_instance_quota` INT UNSIGNED NOT NULL DEFAULT 0
    COMMENT '此 web_group 实例允许的子站总数(0=不允许开站)' AFTER `station_group_domains`,
  ADD COLUMN `station_group_fingerprint` VARCHAR(128) NOT NULL DEFAULT ''
    COMMENT '可选实例指纹;非空时心跳必须一致' AFTER `station_group_instance_quota`;
