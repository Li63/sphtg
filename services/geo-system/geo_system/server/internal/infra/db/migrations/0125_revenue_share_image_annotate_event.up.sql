-- ============================================================================
-- 0125 · 图片标注分账事件单列(历史回标,仅可识别行)。
--
-- 图片标注现为独立可计费动作(action='image_annotate'),分账用独立事件 credit_image_annotate、算力流水用
-- 独立 biz consume_image_annotate(便于「分账对账」「算力流水」按「图片生成 vs 图片标注」分列)。本迁移把
-- 【历史】可识别的标注行(改造前借 image 动作产生)回标到独立事件/biz,使新旧展示口径一致。
--
-- 可识别 = ref_type='image_annotate'(中心模式客户行 / 节点本地客户行)。节点回中心修复(命名空间隔离)
-- 之前,节点模式标注回中心因撞桶落在 node{license}:image、与生图无法区分,故【不】回标——那批本就是
-- 撞桶漏账,不在本迁移处理范围。纯 event_type 标签更新,不改任何金额字段,安全且可逆(见 down)。
-- ============================================================================
UPDATE `revenue_shares`
  SET `event_type` = 'credit_image_annotate'
  WHERE `event_type` = 'credit_image' AND `ref_type` = 'image_annotate';

UPDATE `revenue_shares`
  SET `event_type` = 'credit_image_annotate_refund'
  WHERE `event_type` = 'credit_image_refund' AND `ref_type` = 'image_annotate';

-- 算力流水(credit_transactions)同步回标:consume_image → consume_image_annotate(仅 ref_type='image_annotate'
-- 精确命中,走 idx_ref)。退款行 biz_type 是通用 'refund'(非按动作),不动。纯标签,资金不变。
UPDATE `credit_transactions`
  SET `biz_type` = 'consume_image_annotate'
  WHERE `biz_type` = 'consume_image' AND `ref_type` = 'image_annotate';
