-- 0062 图片算力定价适配新兑换比例(1 元 = 1000 算力值)。
--
-- 背景:0059 的默认档(image cost/agent/direct = 3/4/5)是旧比例(1 算力值=1 元)下的占位值;
-- 改用 credits_per_yuan=1000 后,1 算力值=0.001 元,3/4/5 算力值≈不到 1 分,几乎等于按成本白送。
-- 图片实际成本约 0.04 元 = 40 算力值,据此把图片全局三档重设为:
--   成本 40(¥0.04) < 代理进货 80(¥0.08) < 直客 120(¥0.12)
-- 直客单价仍很低(一毛二),平台每张净赚约 ¥0.08,代理有 ¥0.04 二次加价空间。
--
-- 用 ON DUPLICATE KEY UPDATE 强制覆盖旧占位值(唯一键 action+level+scope_id);
-- 仅动「图片 / 全局档(scope_id=0)」——文章、测评、各代理自定义档(scope_id>0)一律不碰。
-- updated_at 由表的 ON UPDATE CURRENT_TIMESTAMP 自动刷新。

INSERT INTO `credit_pricing` (`action`, `level`, `scope_id`, `amount`) VALUES
  ('image', 'cost',   0, 40),
  ('image', 'agent',  0, 80),
  ('image', 'direct', 0, 120)
ON DUPLICATE KEY UPDATE `amount` = VALUES(`amount`);
