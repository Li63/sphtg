-- ============================================================================
-- 0067 · 代理二级域名 / 自有域名 DB 级唯一约束(兜底并发竞态)。
--
-- 0054 因"多行空串会互撞"未加 UNIQUE,唯一性仅靠 service 层 count 预检(存在 TOCTOU 窗口:
-- 两个代理同时设同名,预检可能都通过)。这里用 STORED 生成列把空串转 NULL,再对生成列加 UNIQUE:
--   - 空串 → NULL,唯一索引允许多个 NULL(多个未设域名的代理互不冲突);
--   - 非空 → 全局唯一,DB 层兜底,杜绝并发重复占用。
-- 兼容 MySQL 5.7.6+(STORED 生成列 + 其上建索引)。
--
-- 注:若存量数据已存在重复的非空 subdomain/custom_domain,本迁移会失败 —— 那本身就是需先清理的脏数据。
-- ============================================================================
ALTER TABLE `agent_brandings`
  ADD COLUMN `subdomain_uniq` VARCHAR(63)
    GENERATED ALWAYS AS (NULLIF(`subdomain`, '')) STORED
    COMMENT '二级域名唯一约束用(空串转 NULL,允许多空)',
  ADD UNIQUE KEY `uk_subdomain_uniq` (`subdomain_uniq`);

ALTER TABLE `agent_brandings`
  ADD COLUMN `custom_domain_uniq` VARCHAR(255)
    GENERATED ALWAYS AS (NULLIF(`custom_domain`, '')) STORED
    COMMENT '自有域名唯一约束用(空串转 NULL,允许多空)',
  ADD UNIQUE KEY `uk_custom_domain_uniq` (`custom_domain_uniq`);
