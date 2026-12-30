-- 0029_seed_platform_publish_rules.down.sql
--
-- 回滚:把 0029 灌进去的 15 个内置平台规则删掉。
-- 设计说明:
--   - 只按 platform_code 精确删除,不动其它平台规则(留给运营自加的安全空间)。
--   - 同时清理关联的 platform_accounts / publish_records,避免外键悬空和 admin 界面
--     展示已下线平台的"幽灵账号"。这跟 0011_drop_mock_platform 的策略一致。
--   - 若运营/超管已经修改过这些平台的 browser_steps,**回滚会一并丢失修改**;
--     回滚前应在 admin "平台发布规则" 页另存一份 JSON 备份。

-- 1. 先把关联数据清掉
DELETE FROM `publish_records` WHERE `platform_code` IN (
  'baijiahao','sohu','cnblogs','csdn','jianshu',
  'zhihu','toutiao','weixin_mp','netease','weibo',
  'bilibili','om_qq','sxz','lieju','wuyou'
);

DELETE FROM `platform_accounts` WHERE `platform_code` IN (
  'baijiahao','sohu','cnblogs','csdn','jianshu',
  'zhihu','toutiao','weixin_mp','netease','weibo',
  'bilibili','om_qq','sxz','lieju','wuyou'
);

-- 2. 删平台规则
DELETE FROM `platform_publish_rules` WHERE `platform_code` IN (
  'baijiahao','sohu','cnblogs','csdn','jianshu',
  'zhihu','toutiao','weixin_mp','netease','weibo',
  'bilibili','om_qq','sxz','lieju','wuyou'
);
