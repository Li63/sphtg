-- 回滚 0073:移除备案号列。
ALTER TABLE `agent_brandings`
  DROP COLUMN `gongan_beian`,
  DROP COLUMN `icp_number`;

ALTER TABLE `sites`
  DROP COLUMN `gongan_beian`;
