-- ============================================================================
-- 0127 · 存量代理「图片标注」差价继承(独立计费的存量数据补齐)。
--
-- 图片标注此前借用 image 动作:已配置过 image 进货档(agent)/对客户档(agent_customer)的代理,其标注
-- 价随 image 配置走。改造为独立动作 image_annotate 后,迁移 0126 只种全局档(scope_id=0),存量代理的
-- image_annotate 自配档为空 → 其标注客户价静默回落到批发价、代理标注差价分润归零(平台不亏,反多赚批发
-- 利润,但代理实际收入回退且无任何提示)。本迁移把每个代理【已配置】的 image 进货档/对客户档按同额复制
-- 到 image_annotate,使存量代理的标注差价延续其 image 配置(即真正「类同图片生成」)。
--
-- INSERT IGNORE:若该代理在升级后已单独配过 image_annotate(手动设过)则保留不覆盖。仅 scope_id>0
-- (代理自配档);全局默认档由 0126 负责。纯价目继承,不动任何账目/余额,幂等可重跑。
-- ============================================================================
INSERT IGNORE INTO `credit_pricing` (`action`, `level`, `scope_id`, `amount`)
SELECT 'image_annotate', `level`, `scope_id`, `amount`
  FROM `credit_pricing`
  WHERE `action` = 'image' AND `scope_id` > 0 AND `level` IN ('agent', 'agent_customer');
