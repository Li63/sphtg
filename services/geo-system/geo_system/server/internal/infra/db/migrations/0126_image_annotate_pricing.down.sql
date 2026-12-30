-- 回滚 0126:删图片标注的【全局】算力档(仅 scope_id=0,即本迁移所建);
-- 代理自配的客户价/进货档(scope_id>0,由应用 SaveCreditPricing 创建)不属本迁移,不删。
DELETE FROM `credit_pricing` WHERE `action` = 'image_annotate' AND `scope_id` = 0;
