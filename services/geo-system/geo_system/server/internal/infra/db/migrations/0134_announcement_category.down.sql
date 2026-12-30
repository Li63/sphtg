-- 回滚 0134:移除公告分类维度。
ALTER TABLE announcements
  DROP COLUMN category;
