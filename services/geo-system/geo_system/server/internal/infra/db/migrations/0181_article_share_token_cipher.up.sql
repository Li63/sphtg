ALTER TABLE `article_shares`
  ADD COLUMN `token_cipher` VARCHAR(255) NOT NULL DEFAULT '' AFTER `token_hash`;
