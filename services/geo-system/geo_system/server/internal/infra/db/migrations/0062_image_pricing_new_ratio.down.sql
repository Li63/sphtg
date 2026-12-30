-- 0062 down:把图片全局三档还原为 0059 的旧默认占位值(3/4/5)。
-- 仅还原「图片 / 全局档(scope_id=0)」,不影响文章/测评/代理自定义档。

UPDATE `credit_pricing` SET `amount` = 3 WHERE `action` = 'image' AND `level` = 'cost'   AND `scope_id` = 0;
UPDATE `credit_pricing` SET `amount` = 4 WHERE `action` = 'image' AND `level` = 'agent'  AND `scope_id` = 0;
UPDATE `credit_pricing` SET `amount` = 5 WHERE `action` = 'image' AND `level` = 'direct' AND `scope_id` = 0;
