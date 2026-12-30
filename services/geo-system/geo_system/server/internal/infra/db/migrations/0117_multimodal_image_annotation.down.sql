-- 回滚 0117。
ALTER TABLE `media_items`
  DROP COLUMN `annotation_status`,
  DROP COLUMN `description`;
ALTER TABLE `api_providers`
  DROP COLUMN `multimodal`;
