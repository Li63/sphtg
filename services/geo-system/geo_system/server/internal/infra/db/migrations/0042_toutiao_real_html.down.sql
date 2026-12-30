-- 0042_toutiao_real_html.down.sql
--
-- 回滚到 0041 的"优先无封面 + 上传链路 best_effort"版(27 步)。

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
  JSON_OBJECT('action','eval','script','function(){var roots=document.querySelectorAll(''.article-cover-radio-group, .byte-radio-group, [class*="cover-radio"], [class*="CoverRadio"]'');var pool=[];if(roots.length){for(var r=0;r<roots.length;r++){var ls=roots[r].querySelectorAll(''label'');for(var li=0;li<ls.length;li++)pool.push(ls[li]);}}if(pool.length===0)pool=Array.prototype.slice.call(document.querySelectorAll(''label''));for(var i=0;i<pool.length;i++){var txt=(pool[i].innerText||pool[i].textContent||'''').trim();if(txt===''无封面''||txt.indexOf(''无封面'')>=0){pool[i].click();return ''no_cover'';}}for(var i=0;i<pool.length;i++){var txt=(pool[i].innerText||pool[i].textContent||'''').trim();if(txt===''单图''||txt===''有封面''||txt.indexOf(''单图'')>=0){pool[i].click();return ''single_fallback'';}}return ''none'';}'),
  JSON_OBJECT('action','wait_ms','value',1500),
  JSON_OBJECT('action','click','selector','button,div,span,a,[class*="cover"]','selector_kind','text','match_text','添加封面','best_effort',true),
  JSON_OBJECT('action','wait','selector','.byte-modal input[type="file"],.byte-dialog input[type="file"],[class*="modal"] input[type="file"][accept]','timeout_sec',8,'best_effort',true),
  JSON_OBJECT('action','upload_image','selector','.byte-modal input[type="file"],.byte-dialog input[type="file"],[class*="modal"] input[type="file"][accept]','path','{{image.cover.path}}','best_effort',true),
  JSON_OBJECT('action','wait_ms','value',8000),
  JSON_OBJECT('action','click','selector','.byte-modal-footer button.byte-btn-primary,.byte-dialog button.byte-btn-primary','selector_kind','text','match_text','完成','best_effort',true),
  JSON_OBJECT('action','click','selector','.byte-modal-footer button.byte-btn-primary,.byte-dialog button.byte-btn-primary','selector_kind','text','match_text','确定','best_effort',true),
  JSON_OBJECT('action','click','selector','.byte-modal-footer button.byte-btn-primary,.byte-dialog button.byte-btn-primary','selector_kind','text','match_text','使用','best_effort',true),
  JSON_OBJECT('action','wait_ms','value',1500),
  JSON_OBJECT('action','click','selector','button.byte-btn-primary:not([disabled])','selector_kind','text','match_text','确认发布','best_effort',true),
  JSON_OBJECT('action','click','selector','button.byte-btn-primary:not([disabled])','selector_kind','text','match_text','立即发布','best_effort',true),
  JSON_OBJECT('action','click','selector','button.byte-btn-primary:not([disabled])','selector_kind','text','match_text','发布','best_effort',true),
  JSON_OBJECT('action','wait_ms','value',6000),
  JSON_OBJECT('action','wait_for_url','contains','publish-success','timeout_sec',10,'best_effort',true),
  JSON_OBJECT('action','extract_url','selector','a','selector_kind','text','match_text','查看文章','attr','href','wait_sec',15)
) WHERE `platform_code` = 'toutiao';
