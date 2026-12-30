ALTER TABLE `articles`
  DROP KEY `uk_station_group_item`,
  DROP COLUMN `generation_attempted_segments`,
  DROP COLUMN `generation_billed_segments`,
  DROP COLUMN `generation_attempt`,
  DROP COLUMN `generation_bill_ref_id`,
  DROP COLUMN `station_group_item_id`;
DROP TABLE IF EXISTS `station_group_dispatch_cursors`;
DROP TABLE IF EXISTS `station_group_publish_items`;
DROP TABLE IF EXISTS `station_group_publish_tasks`;
