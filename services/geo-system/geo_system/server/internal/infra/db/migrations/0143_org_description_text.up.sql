-- 企业简介(organizations.description,企业认证页「企业简介」+ AI 上下文用)放宽长度。
-- 原 VARCHAR(500):医院/集团等长简介(数百~上千字)会撞 MySQL Error 1406 "Data too long for column 'description'"。
-- 改 TEXT(~64KB),彻底消除上限;TEXT 不能有字面 DEFAULT,故去掉原 DEFAULT ''(应用层 Organization.Description 默认 "",插入永不为 NULL,保留 NOT NULL)。
ALTER TABLE `organizations` MODIFY COLUMN `description` TEXT NOT NULL;
