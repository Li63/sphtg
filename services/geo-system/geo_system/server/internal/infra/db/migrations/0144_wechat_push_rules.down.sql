-- 回滚 0144:删除推送规则表(回填数据无法逆向还原回列,但 0144 未删源列,数据仍在源列)。
DROP TABLE IF EXISTS `wechat_push_rules`;
