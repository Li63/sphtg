-- 0059_default_pricing.up.sql
-- 差价分账默认配置(媒体差价 11 档 + AI 测评算力默认档)。
--
-- 设计:小额(0–50 元)用固定加价保底每篇利润,大额用百分比并随底价递减,
-- 兼顾「客户不觉得贵」与「我们不白干」。代理进货档约为直客档一半,
-- 保证代理永远比直客便宜、有二次加价空间,且超管每单不亏。
-- 全部 INSERT IGNORE:已存在的配置(超管手工设过)一律保留,只补缺省。

-- 媒体「超管→代理(进货价)」差价:platform / scope_id=0 / target=agent
INSERT IGNORE INTO `pricing_rules` (`scope`,`scope_id`,`target`,`tiers_json`) VALUES
('platform',0,'agent', JSON_ARRAY(
  JSON_OBJECT('min_cents',0,      'max_cents',200,    'type','fixed',  'value',100),
  JSON_OBJECT('min_cents',200,    'max_cents',500,    'type','fixed',  'value',150),
  JSON_OBJECT('min_cents',500,    'max_cents',1000,   'type','fixed',  'value',250),
  JSON_OBJECT('min_cents',1000,   'max_cents',2000,   'type','fixed',  'value',400),
  JSON_OBJECT('min_cents',2000,   'max_cents',5000,   'type','fixed',  'value',900),
  JSON_OBJECT('min_cents',5000,   'max_cents',10000,  'type','percent','value',25),
  JSON_OBJECT('min_cents',10000,  'max_cents',30000,  'type','percent','value',24),
  JSON_OBJECT('min_cents',30000,  'max_cents',60000,  'type','percent','value',22),
  JSON_OBJECT('min_cents',60000,  'max_cents',150000, 'type','percent','value',20),
  JSON_OBJECT('min_cents',150000, 'max_cents',300000, 'type','percent','value',18),
  JSON_OBJECT('min_cents',300000, 'max_cents',0,      'type','percent','value',16)
));

-- 媒体「超管→直属企业(直客价)」差价:platform / scope_id=0 / target=direct
INSERT IGNORE INTO `pricing_rules` (`scope`,`scope_id`,`target`,`tiers_json`) VALUES
('platform',0,'direct', JSON_ARRAY(
  JSON_OBJECT('min_cents',0,      'max_cents',200,    'type','fixed',  'value',200),
  JSON_OBJECT('min_cents',200,    'max_cents',500,    'type','fixed',  'value',300),
  JSON_OBJECT('min_cents',500,    'max_cents',1000,   'type','fixed',  'value',500),
  JSON_OBJECT('min_cents',1000,   'max_cents',2000,   'type','fixed',  'value',800),
  JSON_OBJECT('min_cents',2000,   'max_cents',5000,   'type','fixed',  'value',1800),
  JSON_OBJECT('min_cents',5000,   'max_cents',10000,  'type','percent','value',50),
  JSON_OBJECT('min_cents',10000,  'max_cents',30000,  'type','percent','value',48),
  JSON_OBJECT('min_cents',30000,  'max_cents',60000,  'type','percent','value',45),
  JSON_OBJECT('min_cents',60000,  'max_cents',150000, 'type','percent','value',42),
  JSON_OBJECT('min_cents',150000, 'max_cents',300000, 'type','percent','value',38),
  JSON_OBJECT('min_cents',300000, 'max_cents',0,      'type','percent','value',34)
));

-- 算力默认档:成本 < 代理进货 < 直客(1 算力值=1 元)。
-- article/image 已在 0052 注入,这里 INSERT IGNORE 仅作兜底(正常为 no-op,保留既有值);
-- metric 为本次新增。
INSERT IGNORE INTO `credit_pricing` (`action`,`level`,`scope_id`,`amount`) VALUES
  ('article','cost',0,8), ('article','agent',0,10), ('article','direct',0,12),
  ('image','cost',0,3),   ('image','agent',0,4),    ('image','direct',0,5),
  ('metric','cost',0,12), ('metric','agent',0,15),  ('metric','direct',0,18);
