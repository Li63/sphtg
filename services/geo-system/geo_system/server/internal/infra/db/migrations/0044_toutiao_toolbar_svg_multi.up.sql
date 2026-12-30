-- 0044_toutiao_toolbar_svg_multi.up.sql
--
-- 头条 ProseMirror 工具栏图片按钮没有稳定 selector,0042 用 SVG path d 起首单值
-- 'M1 12.5l7.921-5.469' 做指纹识别。问题是头条改图标后这个字符串就过期,引擎
-- 找不到按钮 → upload_image_into_editor 在 best_effort:true 下静默跳过,用户感知
-- 「正文图怎么没传上去」却拿不到失败原因。
--
-- 修复:把 DSL 里 `toolbar_btn_svg_prefix:'M1...'`(单值) 升级为
-- `toolbar_btn_svg_prefixes:['M1...','M2 5l','M14 5h']`(多候选)。引擎(0044
-- 配套的 publisher.go 改动)会遍历候选,任一命中就用,后续运营在 admin 校准
-- 时只需补一项数组就行,无需改引擎也无需新迁移。
--
-- 兼容设计:引擎同时认单值 `toolbar_btn_svg_prefix` 与数组
-- `toolbar_btn_svg_prefixes`,数组优先。这条迁移把 0042 的单值字段移除,改放
-- 数组字段,默认值数组的第一个仍然是 2026-05-28 实测的 'M1 12.5l7.921-5.469'。
-- 第二三两个 'M2 5l'/'M14 5h' 是占位,真实候选要等运营 admin 实地校准后补对应
-- 值;这些占位值不命中也没坏作用,只是多走一次 JS 遍历而已。
--
-- 实现:用 JSON_SEARCH 在 toutiao.browser_steps 数组里找 action='upload_image_
-- into_editor' 的那一条,SUBSTRING_INDEX 抽出 '$[N]' 前缀,然后:
--   1) JSON_REMOVE 删 $[N].toolbar_btn_svg_prefix
--   2) JSON_SET 设 $[N].toolbar_btn_svg_prefixes = [...]
-- 不依赖数组下标硬编码,后续运营即便在 0042 之上手工插了步,这条迁移也能找对位置。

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
      '.toolbar_btn_svg_prefix'
    )
  ),
  CONCAT(
    SUBSTRING_INDEX(
      JSON_UNQUOTE(JSON_SEARCH(
        `browser_steps`, 'one', 'upload_image_into_editor', NULL, '$[*].action'
      )),
      '.', 1
    ),
    '.toolbar_btn_svg_prefixes'
  ),
  JSON_ARRAY(
    'M1 12.5l7.921-5.469',  -- 2026-05-28 实测命中,优先级最高
    'M2 5l',                -- 旧版图标(头条历史 SVG)备选
    'M14 5h'                -- 备选位,留给运营 admin 校准后填入实际值
  )
)
WHERE `platform_code` = 'toutiao'
  AND JSON_SEARCH(
    `browser_steps`, 'one', 'upload_image_into_editor', NULL, '$[*].action'
  ) IS NOT NULL;
