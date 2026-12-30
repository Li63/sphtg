-- 0044_toutiao_toolbar_svg_multi.down.sql
--
-- 反向操作:把 toutiao.browser_steps 的 toolbar_btn_svg_prefixes 数组移除,
-- 把 toolbar_btn_svg_prefix 单值还原到 2026-05-28 实测值 'M1 12.5l7.921-5.469'。
-- 用同款 JSON_SEARCH + SUBSTRING_INDEX 定位,不依赖固定下标。

UPDATE `platform_publish_rules`
SET `browser_steps` = JSON_SET(
  JSON_REMOVE(
    `browser_steps`,
    CONCAT(
      SUBSTRING_INDEX(
        JSON_UNQUOTE(JSON_SEARCH(
          `browser_steps`, 'one', 'upload_image_into_editor', NULL, '$[*].action'
        )),
        '.', 1
      ),
      '.toolbar_btn_svg_prefixes'
    )
  ),
  CONCAT(
    SUBSTRING_INDEX(
      JSON_UNQUOTE(JSON_SEARCH(
        `browser_steps`, 'one', 'upload_image_into_editor', NULL, '$[*].action'
      )),
      '.', 1
    ),
    '.toolbar_btn_svg_prefix'
  ),
  'M1 12.5l7.921-5.469'
)
WHERE `platform_code` = 'toutiao'
  AND JSON_SEARCH(
    `browser_steps`, 'one', 'upload_image_into_editor', NULL, '$[*].action'
  ) IS NOT NULL;
