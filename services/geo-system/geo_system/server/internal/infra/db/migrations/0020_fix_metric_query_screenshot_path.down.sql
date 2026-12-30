-- 数据修复型 migration 无法回滚(绝对路径已经被裁短,源信息丢失)。
-- down 留空即可,migration framework 跑 down 是 no-op。
SELECT 1;
