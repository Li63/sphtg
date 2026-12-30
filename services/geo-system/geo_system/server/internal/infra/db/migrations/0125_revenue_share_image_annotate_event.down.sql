-- 回滚 0125:把图片标注分账事件标签还原为 credit_image / credit_image_refund(纯标签,安全可逆)。
UPDATE `revenue_shares`
  SET `event_type` = 'credit_image'
  WHERE `event_type` = 'credit_image_annotate' AND `ref_type` = 'image_annotate';

UPDATE `revenue_shares`
  SET `event_type` = 'credit_image_refund'
  WHERE `event_type` = 'credit_image_annotate_refund' AND `ref_type` = 'image_annotate';

UPDATE `credit_transactions`
  SET `biz_type` = 'consume_image'
  WHERE `biz_type` = 'consume_image_annotate' AND `ref_type` = 'image_annotate';
