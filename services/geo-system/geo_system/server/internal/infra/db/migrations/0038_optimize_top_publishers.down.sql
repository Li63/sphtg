-- 0038_optimize_top_publishers.down.sql
--
-- 回滚:把 5 家(baijiahao / sohu / zhihu / netease / weixin_mp)的 browser_steps
-- 还原到 0031 写入的「参考翻译版」/「占位版」。
--
-- ⚠️ 同 0031/0037 的告警:如果运营在 0038 之后又通过 admin 平台规则页改过这
--    几家的 DSL,本回滚也会一并覆盖。回滚前应到 admin 另存 JSON 备份。
--
-- 注:今日头条(toutiao)的 browser_steps 不在本回滚范围 — 它由 0037 单独管。

-- ─── 百家号 还原(对应 0031.up:215-231 toutiao 之前的 47-67)─────────────
UPDATE `platform_publish_rules` SET `browser_steps` = JSON_ARRAY(
  JSON_OBJECT('action','goto','url','https://baijiahao.baidu.com/builder/rc/edit?type=news'),
  JSON_OBJECT('action','wait','selector','[data-testid="news-title-input"] [contenteditable="true"]','timeout_sec',20),
  JSON_OBJECT('action','wait','selector','iframe#ueditor_0','timeout_sec',15),
  JSON_OBJECT('action','eval','script','document.querySelectorAll(''[class*=driver-popover],[class*=guide-mask],[class*=tour-overlay],[class*=novice-guide],.ant-modal-mask,.ant-modal-wrap'').forEach(e=>{e.style.display="none";e.style.pointerEvents="none";})'),
  JSON_OBJECT('action','eval','script','(function(){const el=document.querySelector(''[data-testid="news-title-input"] [contenteditable=true]'');if(!el)return;el.focus();const sel=window.getSelection();const r=document.createRange();r.selectNodeContents(el);sel.removeAllRanges();sel.addRange(r);document.execCommand(''insertText'',false,{{title}});el.dispatchEvent(new Event(''input'',{bubbles:true}));})()'),
  JSON_OBJECT('action','wait_ms','value',800),
  JSON_OBJECT('action','eval','script','(function(){const f=document.querySelector(''iframe#ueditor_0'');if(!f||!f.contentDocument)return;const b=f.contentDocument.body;b.innerHTML="<p>"+({{content}}).split(/\\n+/).map(s=>s.replace(/[&<>]/g,c=>({"&":"&amp;","<":"&lt;",">":"&gt;"}[c]))).join("</p><p>")+"</p>";b.dispatchEvent(new Event(''input'',{bubbles:true}));})()'),
  JSON_OBJECT('action','wait_ms','value',1200),
  JSON_OBJECT('action','click','selector','button','selector_kind','text','match_text','存草稿'),
  JSON_OBJECT('action','wait_ms','value',3500),
  JSON_OBJECT('action','click','selector','button,div,span','selector_kind','text','match_text','选择封面'),
  JSON_OBJECT('action','wait','selector','input[name="media"][type="file"][accept^="image"]','timeout_sec',10),
  JSON_OBJECT('action','upload_image','selector','input[name="media"][type="file"][accept^="image"]','path','{{image.cover.path}}'),
  JSON_OBJECT('action','wait_ms','value',6000),
  JSON_OBJECT('action','click','selector','.cheetah-modal-wrap .cheetah-btn-primary','selector_kind','text','match_text','确定'),
  JSON_OBJECT('action','wait_ms','value',1500),
  JSON_OBJECT('action','click','selector','button[data-testid="publish-btn"]'),
  JSON_OBJECT('action','wait_ms','value',12000),
  JSON_OBJECT('action','extract_url_from_page')
) WHERE `platform_code` = 'baijiahao';

-- ─── 搜狐号 还原(0031.up:75-91)──────────────────────────────────────────
UPDATE `platform_publish_rules` SET `browser_steps` = JSON_ARRAY(
  JSON_OBJECT('action','goto','url','https://mp.sohu.com/'),
  JSON_OBJECT('action','wait_ms','value',2500),
  JSON_OBJECT('action','click','selector','[class*="publish"]','selector_kind','text','match_text','发布内容'),
  JSON_OBJECT('action','wait_ms','value',3000),
  JSON_OBJECT('action','wait','selector','input[placeholder*="请输入标题"]','timeout_sec',20),
  JSON_OBJECT('action','wait','selector','.ql-editor[contenteditable="true"]','timeout_sec',20),
  JSON_OBJECT('action','fill','selector','input[placeholder*="请输入标题"]','value','{{title}}'),
  JSON_OBJECT('action','wait_ms','value',400),
  JSON_OBJECT('action','eval','script','(function(){const el=document.querySelector(''.ql-editor[contenteditable=true]'');if(!el)return;const q=(window.Quill&&window.Quill.find&&window.Quill.find(el))||el.__quill;const html="<p>"+({{content}}).split(/\\n+/).map(s=>s.replace(/[&<>]/g,c=>({"&":"&amp;","<":"&lt;",">":"&gt;"}[c]))).join("</p><p>")+"</p>";if(q&&q.clipboard&&q.clipboard.dangerouslyPasteHTML){q.setSelection(0,0);q.clipboard.dangerouslyPasteHTML(0,html);}else{el.innerHTML=html;el.classList.remove(''ql-blank'');el.dispatchEvent(new Event(''input'',{bubbles:true}));}})()'),
  JSON_OBJECT('action','wait_ms','value',1200),
  JSON_OBJECT('action','click','selector','li[report-attr*="content-button-commit"]:not([report-attr*="commitdraft"])'),
  JSON_OBJECT('action','wait_ms','value',3000),
  JSON_OBJECT('action','click','selector','.el-dialog button.el-button--primary','selector_kind','text','match_text','确定'),
  JSON_OBJECT('action','wait_ms','value',6000),
  JSON_OBJECT('action','extract_url_from_page')
) WHERE `platform_code` = 'sohu';

-- ─── 知乎 还原(0031.up:188-206)──────────────────────────────────────────
UPDATE `platform_publish_rules` SET `browser_steps` = JSON_ARRAY(
  JSON_OBJECT('action','goto','url','https://zhuanlan.zhihu.com/write'),
  JSON_OBJECT('action','wait','selector','textarea.Input','timeout_sec',20),
  JSON_OBJECT('action','wait','selector','.public-DraftEditor-content','timeout_sec',15),
  JSON_OBJECT('action','fill','selector','textarea.Input','value','{{title}}'),
  JSON_OBJECT('action','wait_ms','value',400),
  JSON_OBJECT('action','click','selector','.public-DraftEditor-content'),
  JSON_OBJECT('action','wait_ms','value',300),
  JSON_OBJECT('action','eval','script','(function(){const el=document.querySelector(''.public-DraftEditor-content'');if(!el)return;el.focus();el.innerText={{content}};el.dispatchEvent(new Event(''input'',{bubbles:true}));})()'),
  JSON_OBJECT('action','wait_ms','value',2500),
  JSON_OBJECT('action','wait','selector','div,span,p','selector_kind','text','match_text','刚刚 · 草稿','timeout_sec',20),
  JSON_OBJECT('action','eval','script','document.querySelectorAll(''.Modal-backdrop'').forEach(el=>el.remove())'),
  JSON_OBJECT('action','click','selector','button.Button--primary:not([disabled])','selector_kind','text','match_text','发布'),
  JSON_OBJECT('action','wait_ms','value',2000),
  JSON_OBJECT('action','eval','script','document.querySelectorAll(''.Modal-backdrop'').forEach(el=>el.remove())'),
  JSON_OBJECT('action','click','selector','button.Button--primary:not([disabled])','selector_kind','text','match_text','发布'),
  JSON_OBJECT('action','wait_ms','value',6000),
  JSON_OBJECT('action','extract_url_from_page')
) WHERE `platform_code` = 'zhihu';

-- ─── 网易号 还原占位(0031.up:246-250)─────────────────────────────────────
UPDATE `platform_publish_rules` SET `browser_steps` = JSON_ARRAY(
  JSON_OBJECT('action','goto','url','https://mp.163.com/'),
  JSON_OBJECT('action','wait_ms','value',2500),
  JSON_OBJECT('action','screenshot','path','/tmp/geo-netease-placeholder.png')
) WHERE `platform_code` = 'netease';

-- ─── 微信公众号 还原占位(0031.up:237-242)────────────────────────────────
UPDATE `platform_publish_rules` SET `browser_steps` = JSON_ARRAY(
  JSON_OBJECT('action','goto','url','https://mp.weixin.qq.com/cgi-bin/appmsg'),
  JSON_OBJECT('action','wait_ms','value',2500),
  JSON_OBJECT('action','wait','selector','a,button,div,span','selector_kind','text','match_text','图文消息','timeout_sec',15),
  JSON_OBJECT('action','screenshot','path','/tmp/geo-weixin-placeholder.png')
) WHERE `platform_code` = 'weixin_mp';
