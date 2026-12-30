-- ============================================================================
-- 0169 · 铺矩阵「自定义站点」发布通道(设计稿 docs/custom-site-publish-design.md,已拍板)。
--
-- 客户把文章发布到自己拥有的网站(自建官网/独立博客/站群节点),P1 支持两种接入:
--   wordpress = WP REST API 直连(应用密码,客户零开发)
--   webhook   = 通用 HTTP 推送(我方定协议 HMAC-SHA256 签名,客户站点写接收端)
-- 发布走 HTTP 直发(独立对账循环认领 publish_records.platform_code='customsite'),
-- 不进浏览器队列;免审核免计费(对齐自媒体自有账号语义)。
--
-- 本迁移三块:
--   1. custom_site_configs:每行=企业配置的一个站点;凭据 AES-256-GCM(AAD=custom-site)加密,绝不下发前端;
--   2. organizations 三列:custom_site_enabled(企业级开关)/ custom_site_agent_enabled(代理能力位,
--      仿 0098 selfmedia 两级写入时坍缩)/ custom_site_limit(每企业可配站点数,默认 10,0=不限,上线可调);
--   3. automation_templates.custom_sites JSON:自动任务第三发布渠道 {enabled, site_ids[]}(仿 0103 selfmedia)。
-- ============================================================================
CREATE TABLE `custom_site_configs` (
  `id`             BIGINT NOT NULL AUTO_INCREMENT,
  `seq_no`         BIGINT NOT NULL DEFAULT 0 COMMENT '每租户展示序号(装饰用,业务仍用 id)',
  `tenant_id`      BIGINT NOT NULL,
  `name`           VARCHAR(120) NOT NULL COMMENT '站点名称(备注),如「公司官网」',
  `home_url`       VARCHAR(255) NOT NULL DEFAULT '' COMMENT '站点首页,展示+回链归属参考',
  `site_type`      VARCHAR(20)  NOT NULL COMMENT '接入类型 wordpress|webhook',
  `publish_status` VARCHAR(10)  NOT NULL DEFAULT 'publish' COMMENT 'publish=直接发布 draft=存草稿(客户想在自己后台再审一道)',
  `image_mode`     VARCHAR(10)  NOT NULL DEFAULT 'upload' COMMENT 'upload=图片传对方站(WP=媒体库/webhook=base64 内联) link=保留我方外链',
  `daily_limit`    INT          NOT NULL DEFAULT 0 COMMENT '该站点每日发布上限;0=不限',
  `enabled`        TINYINT(1)   NOT NULL DEFAULT 1 COMMENT '0=暂停接入(不删配置) 1=启用',
  -- wordpress 专属
  `wp_base_url`         VARCHAR(255) NOT NULL DEFAULT '' COMMENT '如 https://blog.example.com,系统自动拼 /wp-json/wp/v2',
  `wp_username`         VARCHAR(120) NOT NULL DEFAULT '',
  `wp_app_password_cipher` TEXT     NULL COMMENT 'WP 应用密码密文 AES-256-GCM(AAD=custom-site);绝不下发前端',
  `wp_category_id`      BIGINT       NOT NULL DEFAULT 0 COMMENT '默认分类(测试连接成功后从远端拉列表选);0=对方默认',
  `wp_tags`             VARCHAR(255) NOT NULL DEFAULT '' COMMENT '默认标签,逗号分隔;发布时确保存在再引用',
  -- webhook 专属
  `wh_url`         VARCHAR(500) NOT NULL DEFAULT '' COMMENT '客户站点接收端点(建议 https)',
  `wh_secret_cipher` TEXT       NULL COMMENT '签名密钥密文 AES-256-GCM(AAD=custom-site);绝不下发前端',
  `wh_format`      VARCHAR(10)  NOT NULL DEFAULT 'html' COMMENT '推送正文格式 html|markdown',
  `wh_headers`     JSON         NULL COMMENT '自定义请求头 {k:v},应对客户网关额外要求',
  `wh_timeout_sec` INT          NOT NULL DEFAULT 15 COMMENT '请求超时秒数,上限 60',
  -- 测试连接留痕(前端「测试连接」按钮回显)
  `last_test_at`    TIMESTAMP    NULL DEFAULT NULL,
  `last_test_ok`    TINYINT(1)   NOT NULL DEFAULT 0,
  `last_test_error` VARCHAR(500) NOT NULL DEFAULT '',
  `created_by`  BIGINT    NOT NULL DEFAULT 0,
  `created_at`  TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at`  TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  `deleted_at`  TIMESTAMP NULL DEFAULT NULL,
  PRIMARY KEY (`id`),
  KEY `idx_csc_tenant` (`tenant_id`, `deleted_at`),
  KEY `idx_csc_deleted` (`deleted_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='自定义站点接入配置(每行=一个客户自有网站)';

ALTER TABLE `organizations`
  ADD COLUMN `custom_site_enabled` TINYINT NOT NULL DEFAULT 0
    COMMENT '自定义站点发布开关;默认0=关闭;超管对直属客户、代理(须有 custom_site_agent_enabled)对旗下客户控制' AFTER `selfmedia_enabled`,
  ADD COLUMN `custom_site_limit` INT NOT NULL DEFAULT 10
    COMMENT '每企业可配自定义站点数上限;默认10,0=不限;超管/代理在企业管理处可调(上线可调,不硬编码)' AFTER `custom_site_enabled`,
  ADD COLUMN `custom_site_agent_enabled` TINYINT NOT NULL DEFAULT 0
    COMMENT '自定义站点代理能力位;默认0=未授权;仅 org_type=agent 有意义。超管授权后该代理才能为旗下客户开启' AFTER `selfmedia_agent_enabled`;

ALTER TABLE `automation_templates`
  ADD COLUMN `custom_sites` JSON NULL
    COMMENT '自定义站点渠道配置 {enabled, site_ids[]};空=不启用。仿 0103 selfmedia 第三渠道' AFTER `selfmedia`;
