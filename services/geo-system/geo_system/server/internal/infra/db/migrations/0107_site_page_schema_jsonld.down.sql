-- 回滚 0107:去掉页面结构化数据列(回到"无 JSON-LD 注入")。
ALTER TABLE `pages` DROP COLUMN `schema_jsonld`;
