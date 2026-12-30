-- 0031_fill_platform_browser_steps.down.sql
--
-- 回滚:把 0031 写入的「参考翻译版」browser_steps 全部清空,恢复到 0029 灌入
-- 基线后的空数组状态。
--
-- 注意:这条迁移**不会删除平台规则行**(0029 干那个),也不动 health_check /
--      allow_user_account / enabled 等其他字段。仅 browser_steps 清空。
--
-- ⚠️  若运营在 0031 跑过后,通过 admin "平台发布规则" 页又改过 browser_steps,
--    本回滚同样会把那些手工修改也清空。回滚前应到 admin 另存 JSON 备份。

UPDATE `platform_publish_rules` SET `browser_steps` = JSON_ARRAY()
WHERE `platform_code` IN (
  'baijiahao','sohu','cnblogs','csdn','jianshu',
  'zhihu','toutiao','weixin_mp','netease','weibo',
  'bilibili','om_qq','sxz','lieju','wuyou'
);
