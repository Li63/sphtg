-- 0101_node_release_distributable.up.sql
-- 发布包「是否分发」开关(需求3)。
--
-- 背景:中心现编现打的发布包,原先只要 status='ready' 就会被节点 Latest() 拉到并提示更新。
-- 这导致超管无法「先攒一个版本、内部验证通过后再统一放给节点」——构建即分发,缺一道闸门。
--
-- 本迁移加一列 distributable:
--   - 默认 0(不分发):构建完成的包默认不下发给节点,需超管在发布包列表显式开启分发。
--   - 节点联邦端 Latest() 只返回 status='ready' AND distributable=1 的最新包(见 release.go)。
-- 历史已存在的 ready 包默认变为「不分发」,需超管手动放开;这是更安全的默认(避免迁移瞬间把旧包推给节点)。
ALTER TABLE `node_releases`
  ADD COLUMN `distributable` TINYINT(1) NOT NULL DEFAULT 0
  COMMENT '是否分发给节点(1=可被节点 Latest 拉取并提示更新;0=仅中心可见)' AFTER `status`;

-- 节点 Latest() 的查询条件:WHERE status='ready' AND distributable=1 ORDER BY id DESC。
-- 复合索引覆盖该过滤 + 排序,避免发布包多了之后全表扫。
CREATE INDEX `idx_ready_distributable` ON `node_releases` (`status`, `distributable`, `id`);
