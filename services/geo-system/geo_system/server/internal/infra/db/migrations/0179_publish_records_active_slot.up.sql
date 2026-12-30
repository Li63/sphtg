-- 0179 · publish_records 活跃槽唯一键:根治三渠道(媒体广场/自媒体/自定义站点)派发的
-- 「先查后插」TOCTOU —— 并发派发/下单同一目标会双建记录、媒体广场双扣费。
--
-- 槽键 = 租户:文章:平台:账号:资源。资源维度取自 extra JSON 的 resource_id(媒体广场所有记录
-- account_id 恒 0、一文多资源是合法多活跃单,必须按资源区分;自媒体/自定义站点无该字段取空串)。
-- 生成列只在【活跃状态】(pending/running/success)取值,failed/canceled 行为 NULL 不占槽:
-- 失败后重试/换投仍可新建记录(与现有"失败记录不挡重投"语义一致);同槽并发第二条被唯一键拒绝。

-- ① 先建生成列(STORED 才能建索引;Go 模型不含该列,INSERT 不写它,由 DB 自动计算)。
ALTER TABLE `publish_records`
  ADD COLUMN `active_slot` VARCHAR(180)
    GENERATED ALWAYS AS (
      CASE WHEN `status` IN ('pending','running','success')
           THEN CONCAT(`tenant_id`, ':', `article_id`, ':', `platform_code`, ':', `account_id`, ':',
                       COALESCE(CASE WHEN JSON_VALID(`extra`)
                                     THEN JSON_UNQUOTE(JSON_EXTRACT(`extra`, '$.resource_id')) END, ''))
           ELSE NULL END) STORED;

-- ② 存量同槽多活跃行收敛(否则加唯一键失败):成功行优先保留,其次最早一条;其余翻 failed 留痕。
--    UPDATE 改 status 后生成列自动重算为 NULL,槽位随之释放。
UPDATE `publish_records` pr
JOIN (
  SELECT `active_slot`,
         COALESCE(MIN(CASE WHEN `status` = 'success' THEN id END), MIN(id)) AS keep_id
  FROM `publish_records`
  WHERE `active_slot` IS NOT NULL
  GROUP BY `active_slot`
  HAVING COUNT(*) > 1
) d ON pr.`active_slot` = d.`active_slot`
SET pr.`status` = 'failed',
    pr.`error_code` = 'duplicate_migrated',
    pr.`error_message` = '迁移0179:同槽重复活跃记录收敛(保留成功/最早一条)',
    pr.`updated_at` = NOW()
WHERE pr.id <> d.keep_id;

-- ③ 唯一键(NULL 不参与唯一性,终态行天然不占槽)。
ALTER TABLE `publish_records`
  ADD UNIQUE KEY `uk_pub_active_slot` (`active_slot`);
