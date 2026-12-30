-- 0053_payment_method_routes.down.sql
ALTER TABLE `recharge_orders` DROP COLUMN `method`;
DROP TABLE IF EXISTS `payment_method_routes`;
