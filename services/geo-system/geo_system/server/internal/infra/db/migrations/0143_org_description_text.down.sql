-- 回退:TEXT → VARCHAR(500)(⚠ 超过 500 字的简介会被截断,这是降级的固有代价)。
ALTER TABLE `organizations` MODIFY COLUMN `description` VARCHAR(500) NOT NULL DEFAULT '';
