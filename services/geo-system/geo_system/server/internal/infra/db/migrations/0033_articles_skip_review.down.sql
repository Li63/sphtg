-- 0033_articles_skip_review.down.sql
--
-- 回滚说明:
-- 本次迁移是"全量升级 + 追加 review_note 标记",已无法精确还原到具体的
-- draft / reviewing / rejected 状态(原状态信息已丢失)。
--
-- 这里只做"语义回滚":把带迁移标记的 review_note 段移除,status 不变。
-- 真要恢复三段式状态机,需要业务侧重新审视并手动改回。

UPDATE `articles`
   SET `review_note` = TRIM(BOTH ' | ' FROM REPLACE(
                              `review_note`,
                              '迁移 0033:取消提审流程,历史状态统一升级',
                              '')),
       `updated_at`  = NOW()
 WHERE `review_note` LIKE '%迁移 0033%';
