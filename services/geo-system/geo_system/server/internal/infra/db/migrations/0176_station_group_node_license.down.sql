ALTER TABLE `node_licenses`
  DROP COLUMN `station_group_fingerprint`,
  DROP COLUMN `station_group_instance_quota`,
  DROP COLUMN `station_group_domains`,
  DROP COLUMN `station_group_enabled`;
