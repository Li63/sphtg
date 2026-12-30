-- 回滚 0089:TEXT → VARCHAR(500)。先把超长 / NULL 数据规整,避免 MODIFY 失败。
UPDATE `keyword_groups` SET `description` = LEFT(`description`, 500)
  WHERE `description` IS NOT NULL AND CHAR_LENGTH(`description`) > 500;
UPDATE `keyword_groups` SET `description` = '' WHERE `description` IS NULL;
ALTER TABLE `keyword_groups`
  MODIFY COLUMN `description` VARCHAR(500) NOT NULL DEFAULT '';
