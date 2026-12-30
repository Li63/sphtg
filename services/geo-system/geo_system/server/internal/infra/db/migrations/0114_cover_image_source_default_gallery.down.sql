-- 回滚 0114:恢复 cover_image_source 默认值为 'ai'。
ALTER TABLE `automation_templates`
  MODIFY COLUMN `cover_image_source` VARCHAR(20) NOT NULL DEFAULT 'ai'
    COMMENT '封面来源:ai=AI生图;gallery=图库分类随机选';
