-- 回滚 0092
ALTER TABLE `metric_questions` DROP COLUMN `source_words`;
DROP TABLE IF EXISTS `metric_keyword_coverage`;
