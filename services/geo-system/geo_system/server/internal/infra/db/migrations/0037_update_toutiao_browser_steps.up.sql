-- 0037_update_toutiao_browser_steps.up.sql
--
-- 修今日头条发布在 2026-05 真实环境暴露的两个 bug:
--   1. step #9 wait '草稿已保存' 频繁 15s 超时(头条文案/loading 抖动) →
--      改用新加的 wait_text_any 多文案匹配,timeout 拉到 30s + best_effort,
--      让"看不到 idle 文本"不再阻断后续发布点击。
--   2. fill .ProseMirror {{content}} 把 markdown ![alt](url) 当字面文本敲进
--      ProseMirror,正文里只剩 markdown 字面字符,真图全丢 →
--      a) 改用 {{content_no_images}}(buildVars 新加的剥离图片字面 syntax 的版本),
--      b) fill 完后加 upload_image_into_editor 步骤,按 SVG path 指纹找
--         头条工具栏图片按钮,逐张上传到头条图床并 commit <img> 节点。
--
-- 依赖 DSL 引擎新 action(browserpub/publisher.go 同 PR 落):
--   - wait_text_any           (match_texts 数组任一命中即返回)
--   - upload_image_into_editor(点工具栏图片按钮 → modal 上传 → 等 CDN URL → 确定)
--
-- 头条工具栏图片按钮 SVG path d 起首("M1 12.5l7.921-5.469")来源:参考项目
--   yuanxujie-geo/worker/geo_worker/publishers/toutiao.py 第 100 行
-- 图床 CDN host 列表同上参考项目第 104 行,挑能在审稿/审中都生效的几个。
--
-- 注:本 migration 仅覆盖 toutiao 一行 browser_steps,不动其他平台、不动 enabled。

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
