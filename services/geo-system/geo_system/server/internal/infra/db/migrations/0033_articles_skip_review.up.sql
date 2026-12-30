-- 0033_articles_skip_review.up.sql
--
-- 企业客户自管文章不再走"提审 → 通过"流程,新建即 approved。
-- 历史 draft / reviewing / rejected 记录统一升级到 approved,
-- 让所有老文章也能直接发布、被站点 SSR 与媒体广场投放。
--
-- 注意:
--   - reviewed_at 为空时用 NOW() 兜底,reviewed_by 为 0 时回填 created_by,
--     这样审计字段保持"有迹可查"。
--   - review_note 追加迁移标记,便于回溯。LEFT(... 500) 截断保护:
--     该字段 VARCHAR(500) NOT NULL,旧 note 接近上限时 CONCAT 会越界,
--     在 MySQL STRICT_TRANS_TABLES 下会整条 UPDATE 失败,事务回滚。
--   - status='published' 不动:它代表已分发到外部平台,不能被回退覆盖。

UPDATE `articles`
   SET `status`      = 'approved',
       `reviewed_by` = CASE WHEN `reviewed_by` = 0 THEN `created_by` ELSE `reviewed_by` END,
       `reviewed_at` = COALESCE(`reviewed_at`, NOW()),
       `review_note` = LEFT(
                         CONCAT_WS(' | ',
                                   NULLIF(`review_note`, ''),
                                   '迁移 0033:取消提审流程,历史状态统一升级'),
                         500),
       `updated_at`  = NOW()
 WHERE `status` IN ('draft', 'reviewing', 'rejected');
