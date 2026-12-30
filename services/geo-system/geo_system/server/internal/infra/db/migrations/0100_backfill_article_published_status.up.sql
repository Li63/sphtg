-- ============================================================================
-- 0100 · 回填:已成功投放/发文的文章状态 approved → published
--        修复「已发布的文章仍显示未发布」。
--
-- 背景:文章列表/详情的「已发布/未发布」徽标唯一依据 articles.status
-- (status='published' 即「已发布」,其余一律「未发布」)。此前两条发布链路
-- (媒体广场 meiti 投放 + 自媒体浏览器发文 selfmedia)成功后都只把
-- publish_records.status 写成 'success',从未调用 article.MarkPublished 去翻
-- articles.status,导致已对外发布的文章在站内仍显示「未发布」。
--
-- 代码侧已在 selfmedia.runPublish 与 meiti.applyExternalStatus 两处收口
-- (发布成功即把文章 approved→published),本迁移负责把历史遗留(已有成功
-- 投放/发文记录、但 status 仍停在 approved)的文章一并升级。
--
-- 范围与不变量:
--   - 仅 status='approved' → 'published',与 article.MarkPublished 的 WHERE
--     完全一致;不动 draft/reviewing/rejected/已 published,不会越级或回退。
--   - 关联 publish_records.status='success':meiti 与自媒体「成功」均落此值,
--     一条 EXISTS 子查询通吃两条链路。退款 limbo 单(error_code=
--     'published_after_refund' 等)status 非 'success',被天然排除,与计费不变量一致。
--   - articles.deleted_at IS NULL:裸 SQL 绕过 GORM 软删过滤,显式排除软删文章;
--     publish_records 表无 deleted_at 列,故子查询侧不加该条件。
--   - 一次性部署期回填,范围明确(approved + 未软删 + 有成功发布记录),不分批。
-- ============================================================================
UPDATE `articles`
   SET `status`     = 'published',
       `updated_at` = NOW()
 WHERE `status` = 'approved'
   AND `deleted_at` IS NULL
   AND EXISTS (
         SELECT 1
           FROM `publish_records` `p`
          WHERE `p`.`article_id` = `articles`.`id`
            AND `p`.`status` = 'success'
       );
