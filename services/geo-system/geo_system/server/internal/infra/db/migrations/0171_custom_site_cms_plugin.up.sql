-- ============================================================================
-- 0171 · 自定义站点新增两种接入类型:pbootcms / eyoucms(我方官方 PHP 接入插件)。
--
-- 背景:PbootCMS / EyouCMS 官方 API 均为只读,无「写入文章」的开放接口;业界通行做法
-- 是免登录发布接口文件。本系统提供官方接入插件(客户在「自定义站点」下载后上传到
-- 网站根目录),传输层复用 webhook 的 HMAC-SHA256 签名协议:
--   wh_url           = 插件地址(如 https://www.example.com/geo-connector.php)
--   wh_secret_cipher = 通信密钥(我方生成,下载插件时注入同一密钥)
-- 故本迁移只补「默认栏目」两列:CMS 文章必须挂栏目,测试连接(ping)从插件拉回
-- 栏目列表后由客户在前端选定。
--   cms_category_id:PbootCMS = 栏目 scode(字符串编码);EyouCMS = 栏目 typeid(数字)。
--     统一存字符串;空 = 未选,Dispatch/发测试稿会拦截并给指引。
--   cms_category_name:栏目展示名冗余(列表/表单回显用,不参与发布)。
-- ============================================================================
ALTER TABLE `custom_site_configs`
  ADD COLUMN `cms_category_id` VARCHAR(64) NOT NULL DEFAULT ''
    COMMENT 'pbootcms/eyoucms 默认栏目标识(Pboot=scode,Eyou=typeid);空=未选择' AFTER `wh_timeout_sec`,
  ADD COLUMN `cms_category_name` VARCHAR(120) NOT NULL DEFAULT ''
    COMMENT 'pbootcms/eyoucms 默认栏目展示名(冗余,回显用)' AFTER `cms_category_id`;
