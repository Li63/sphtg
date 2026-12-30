-- ============================================================================
-- 0121 · automation_templates 新增「标题是否带品牌词」开关 include_brand_in_title。
--
-- 单篇生成(GenerateTitle)与批量任务(BulkCreate)早已有「标题带品牌词」开关,
-- 唯独文章自动任务模板缺这一项。本列补齐,让定时自动产文的标题也可选是否自然带上企业品牌名。
--
-- 默认 0=不带品牌词:与单篇/批量同口径,且等于现有自动任务的现行为(标题=裸长尾词、不含品牌),
-- 存量模板零回归。开启(1)后,执行器在生成前对标题做一次品牌嵌入改写。
-- ============================================================================
ALTER TABLE `automation_templates`
  ADD COLUMN `include_brand_in_title` TINYINT NOT NULL DEFAULT 0
    COMMENT '标题是否带企业品牌词:0=不带(默认),1=带' AFTER `analyze_target_customer`;
