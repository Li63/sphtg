-- 回滚 0086。
ALTER TABLE `automation_templates`
  DROP COLUMN `inline_gallery_category_id`,
  DROP COLUMN `inline_image_source`,
  DROP COLUMN `cover_gallery_category_id`,
  DROP COLUMN `cover_image_source`;
