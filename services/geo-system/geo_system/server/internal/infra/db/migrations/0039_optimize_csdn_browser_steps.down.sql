-- 0039_optimize_csdn_browser_steps.down.sql
--
-- 回滚:把 CSDN 的 browser_steps 还原到 0031 的「参考翻译版」.
--
-- ⚠️ 同前置 migration 的告警:回滚会覆盖运营在 admin 平台规则页手工改过的
--    csdn DSL。如需保留,先到 admin 另存 JSON 备份。

UPDATE `platform_publish_rules` SET `browser_steps` = JSON_ARRAY(
  JSON_OBJECT('action','goto','url','https://mp.csdn.net/mp_blog/creation/editor'),
  JSON_OBJECT('action','wait','selector','#txtTitle','timeout_sec',20),
  JSON_OBJECT('action','wait','selector','iframe.cke_wysiwyg_frame','timeout_sec',20),
  JSON_OBJECT('action','fill','selector','#txtTitle','value','{{title}}'),
  JSON_OBJECT('action','eval','script','(function(){if(!window.CKEDITOR||!window.CKEDITOR.instances)return;const k=Object.keys(window.CKEDITOR.instances);if(!k.length)return;const html="<p>"+({{content}}).split(/\\n+/).map(s=>s.replace(/[&<>]/g,c=>({"&":"&amp;","<":"&lt;",">":"&gt;"}[c]))).join("</p><p>")+"</p>";window.CKEDITOR.instances[k[0]].setData(html);})()'),
  JSON_OBJECT('action','wait_ms','value',1200),
  JSON_OBJECT('action','eval','script','window.scrollTo(0,document.body.scrollHeight)'),
  JSON_OBJECT('action','wait_ms','value',500),
  JSON_OBJECT('action','click','selector','button,a,div,span','selector_kind','text','match_text','添加文章标签'),
  JSON_OBJECT('action','wait','selector','input[placeholder*="Enter键入可添加自定义标签"]','timeout_sec',8),
  JSON_OBJECT('action','fill','selector','input[placeholder*="Enter键入可添加自定义标签"]','value','{{extra.tags}}'),
  JSON_OBJECT('action','eval','script','(function(){const el=document.querySelector(''input[placeholder*="Enter键入可添加自定义标签"]'');if(!el)return;el.focus();el.dispatchEvent(new KeyboardEvent(''keydown'',{key:''Enter'',code:''Enter'',keyCode:13,which:13,bubbles:true}));})()'),
  JSON_OBJECT('action','wait_ms','value',700),
  JSON_OBJECT('action','click','selector','button.btn-outline-danger','selector_kind','text','match_text','发布博客'),
  JSON_OBJECT('action','wait_ms','value',8000),
  JSON_OBJECT('action','extract_url','selector','a','selector_kind','text','match_text','查看文章','attr','href','wait_sec',15)
) WHERE `platform_code` = 'csdn';
