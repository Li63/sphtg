-- 回滚 0093:移除「正文加密」标记列。
-- 注意:回滚前若库内已有 content_encrypted=1 的密文行,需先重新「从中心拉取」覆盖成明文,
-- 否则这些行的 content 仍是密文、生成会拿到乱码(本 down 仅删列,不解密)。
ALTER TABLE `prompt_templates`
  DROP COLUMN `content_encrypted`;
