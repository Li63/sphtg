-- 0043_baijiahao_cover_required.down.sql
--
-- 反向操作:删除 baijiahao browser_steps 第 0 步的 cover 校验 eval。
-- 用 LIKE 'baijiahao_cover_required' 保护,确保不误删运营后续插入的其它步骤。

UPDATE `platform_publish_rules`
SET `browser_steps` = JSON_REMOVE(`browser_steps`, '$[0]')
WHERE `platform_code` = 'baijiahao'
  AND JSON_UNQUOTE(JSON_EXTRACT(`browser_steps`, '$[0].action')) = 'eval'
  AND JSON_UNQUOTE(JSON_EXTRACT(`browser_steps`, '$[0].script')) LIKE '%baijiahao_cover_required%';
