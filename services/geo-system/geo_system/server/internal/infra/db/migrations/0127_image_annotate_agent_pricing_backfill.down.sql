-- 回滚 0127:只删【回填后仍未被改动】的代理 image_annotate 档(其 amount 仍等于同代理同档 image 值),
-- 避免误删升级后超管/代理已基于这些档手动调整过的配置(amount 已不同的保留)。
DELETE `ia` FROM `credit_pricing` `ia`
  JOIN `credit_pricing` `im`
    ON `im`.`action` = 'image' AND `im`.`level` = `ia`.`level`
   AND `im`.`scope_id` = `ia`.`scope_id` AND `im`.`amount` = `ia`.`amount`
 WHERE `ia`.`action` = 'image_annotate' AND `ia`.`scope_id` > 0
   AND `ia`.`level` IN ('agent', 'agent_customer');
