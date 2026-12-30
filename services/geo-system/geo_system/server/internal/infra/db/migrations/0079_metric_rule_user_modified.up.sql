-- metric_rules.user_modified:显式标记该平台规则是否被 admin 在后台改过(改规则内容 / 改启停)。
--
-- 替代原来用 (updated_at - created_at > 5min) 推断"是否被改过"的脆弱启发式 —— 该启发式会被 seed
-- 自身的覆盖 Save 自污染:GORM autoUpdateTime + 本列 ON UPDATE CURRENT_TIMESTAMP 双重把 updated_at
-- 刷成 now,而覆盖分支保留原始 created_at,实例跑过 5min 后该差永久 >5min → 之后普通重启对所有内置
-- 规则一律误判"已改过"而跳过覆盖,发版的新规则刷不进 DB。中心可点"重置默认规则"兜底,但【节点没有
-- 这个按钮】(平台规则中心专属,node 只读内置),规则会永远停留旧版。
--
-- 改为显式标记:仅 admin 改规则/改启停时置 1;seedOne 只在 user_modified=0 时覆盖。这样中心与所有
-- 节点重发包重启即自动把内置规则刷到当前 seed 版本,无需任何 reset/SQL,且 admin 的手改照样保留。
--
-- 存量行默认 0(视为未改过)→ 迁移后首次重启即被刷到当前 seed 版本(本项目已确认线上 metric_rules
-- 未经 admin 手改)。若某实例确有需保留的 admin 手改,请在【迁移后、重启前】先手动把对应行置 1。
ALTER TABLE `metric_rules`
  ADD COLUMN `user_modified` TINYINT NOT NULL DEFAULT 0
    COMMENT 'admin 是否改过此规则;1=改过(seed 不覆盖) 0=seed 托管(发版自动刷新)' AFTER `is_system`;
