-- 0059_default_pricing.down.sql
-- 回滚:仅删除本迁移注入的全局默认差价与 metric 默认档。
-- 注:无法区分「默认值」与「超管事后改成相同值」,按 scope/target/action 精确删除。
DELETE FROM `pricing_rules` WHERE `scope`='platform' AND `scope_id`=0 AND `target` IN ('agent','direct');
DELETE FROM `credit_pricing` WHERE `action`='metric' AND `scope_id`=0 AND `level` IN ('cost','agent','direct');
