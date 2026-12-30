-- 0041_toutiao_prefer_no_cover.down.sql
--
-- 回滚:还原到 0040 的"有 cover 上单图,无 cover 选无封面"决策。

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
  JSON_OBJECT('action','eval','script','function(){var coverPath={{image.cover.path}};var hasCover=coverPath&&coverPath.length>0;var target=hasCover?[''单图'',''有封面''] :[''无封面''];var roots=document.querySelectorAll(''.article-cover-radio-group, .byte-radio-group, [class*="cover-radio"], [class*="CoverRadio"]'');var pool=[];if(roots.length){for(var r=0;r<roots.length;r++){var ls=roots[r].querySelectorAll(''label'');for(var li=0;li<ls.length;li++)pool.push(ls[li]);}}if(pool.length===0)pool=Array.prototype.slice.call(document.querySelectorAll(''label''));for(var i=0;i<pool.length;i++){var txt=(pool[i].innerText||pool[i].textContent||'''').trim();for(var k=0;k<target.length;k++){if(txt===target[k]||txt.indexOf(target[k])>=0){pool[i].click();return target[k];}}}return ''none'';}'),
  JSON_OBJECT('action','wait_ms','value',1500),
  JSON_OBJECT('action','click','selector','button,div,span,a,[class*="cover"]','selector_kind','text','match_text','添加封面','best_effort',true),
  JSON_OBJECT('action','wait','selector','input[type="file"][accept*="image"]','timeout_sec',10,'best_effort',true),
  JSON_OBJECT('action','upload_image','selector','input[type="file"][accept*="image"]','path','{{image.cover.path}}','best_effort',true),
  JSON_OBJECT('action','wait_ms','value',8000),
  JSON_OBJECT('action','click','selector','.byte-modal-footer button.byte-btn-primary,button.byte-btn-primary','selector_kind','text','match_text','完成','best_effort',true),
  JSON_OBJECT('action','click','selector','.byte-modal-footer button.byte-btn-primary,button.byte-btn-primary','selector_kind','text','match_text','确定','best_effort',true),
  JSON_OBJECT('action','wait_ms','value',1500),
  JSON_OBJECT('action','click','selector','button.byte-btn-primary','selector_kind','text','match_text','确认发布','best_effort',true),
  JSON_OBJECT('action','click','selector','button.byte-btn-primary','selector_kind','text','match_text','立即发布','best_effort',true),
  JSON_OBJECT('action','click','selector','button.byte-btn-primary','selector_kind','text','match_text','发布','best_effort',true),
  JSON_OBJECT('action','wait_ms','value',6000),
  JSON_OBJECT('action','extract_url','selector','a','selector_kind','text','match_text','查看文章','attr','href','wait_sec',15)
) WHERE `platform_code` = 'toutiao';
