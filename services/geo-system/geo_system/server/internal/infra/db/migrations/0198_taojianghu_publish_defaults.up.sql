-- 0198 · 淘江湖企业账号统一切换到已验收的默认发布参数：
-- 兴趣经验 > 实用经验(topic_id=122601) > 综合(category_code=synthesis)。
-- 仅覆盖这两个键，保留 extra_config 中的其他账号级配置。
UPDATE `platform_accounts`
SET `extra_config` = JSON_SET(
  CASE
    WHEN JSON_TYPE(`extra_config`) = 'OBJECT' THEN `extra_config`
    ELSE JSON_OBJECT()
  END,
  '$.topic_id', '122601',
  '$.category_code', 'synthesis'
)
WHERE `platform_code` = 'taojianghu';
