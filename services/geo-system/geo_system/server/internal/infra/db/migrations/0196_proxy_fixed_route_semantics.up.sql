ALTER TABLE `organizations`
  MODIFY COLUMN `proxy_dedicated` TINYINT NOT NULL DEFAULT 0
    COMMENT '企业固定出口代理:0=普通共享分配;1=企业固定使用一个出口IP,代理可由多家企业共享';
