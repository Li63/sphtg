ALTER TABLE `organizations`
  MODIFY COLUMN `proxy_dedicated` TINYINT NOT NULL DEFAULT 0
    COMMENT '自媒体代理IP分配:0=共享池(默认) 1=独享出口IP;仅企业行有意义';
