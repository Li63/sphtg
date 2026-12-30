-- 0040_toutiao_cover_step.down.sql
--
-- 回滚:把 toutiao 的 browser_steps 还原到 0037 的版本(还没有"选封面 radio
-- + 上传封面"链路,直接「预览并发布」→「确认发布」)。
--
-- ⚠️ 同前置 migration 的告警:回滚会覆盖运营在 admin 平台规则页手工改过的
--    toutiao DSL。如需保留,先到 admin 另存 JSON 备份。

UPDATE `platform_publish_rules` SET `browser_steps` = JSON_ARRAY(
  JSON_OBJECT('action','goto','url','https://mp.toutiao.com/profile_v4/graphic/publish'),
  JSON_OBJECT('action','wait','selector','textarea[placeholder*="文章标题"]','timeout_sec',20),
  JSON_OBJECT('action','wait','selector','.ProseMirror','timeout_sec',15),
  JSON_OBJECT('action','fill','selector','textarea[placeholder*="文章标题"]','value','{{title}}'),
  JSON_OBJECT('action','wait_ms','value',500),
  JSON_OBJECT('action','click','selector','.ProseMirror'),
  JSON_OBJECT('action','wait_ms','value',300),
  JSON_OBJECT('action','fill','selector','.ProseMirror','value','{{content_no_images}}'),
  JSON_OBJECT('action','wait_ms','value',2500),
  JSON_OBJECT('action','upload_image_into_editor',
    'editor_selector','.ProseMirror',
    'toolbar_btn_container','.syl-toolbar-button',
    'toolbar_btn_svg_prefix','M1 12.5l7.921-5.469',
    'file_input_selector','input[type="file"][accept^="image"]',
    'modal_img_selector','.byte-modal img, [class*="Modal"] img, [class*="modal"] img',
    'cdn_hosts',JSON_ARRAY(
      'image-tt-private.toutiao.com',
      'p3-sign.toutiaoimg.com',
      'p6-sign.toutiaoimg.com',
      'p9-sign.toutiaoimg.com',
      'sf3-cdn-tos.bdxiguastatic.com'
    ),
    'confirm_btn_selector','.byte-modal-footer button.byte-btn-primary',
    'skip_cover',true,
    'per_image_timeout_sec',30,
    'best_effort',true
  ),
  JSON_OBJECT('action','wait_text_any',
    'match_texts',JSON_ARRAY('草稿已保存','已保存','保存成功'),
    'timeout_sec',30,
    'best_effort',true
  ),
  JSON_OBJECT('action','click','selector','button.byte-btn-primary','selector_kind','text','match_text','预览并发布'),
  JSON_OBJECT('action','wait_ms','value',3000),
  JSON_OBJECT('action','click','selector','button.byte-btn-primary','selector_kind','text','match_text','确认发布'),
  JSON_OBJECT('action','wait_ms','value',6000),
  JSON_OBJECT('action','extract_url','selector','a','selector_kind','text','match_text','查看文章','attr','href','wait_sec',15)
) WHERE `platform_code` = 'toutiao';
