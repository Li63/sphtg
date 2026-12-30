ALTER TABLE `articles`
  DROP KEY `idx_articles_generation_status`,
  DROP COLUMN `generation_status`;
