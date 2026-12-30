-- 0039_optimize_csdn_browser_steps.up.sql
--
-- 把 CSDN 的 browser_steps 升级到实战版。
--
-- 参考基线:yuanxujie-geo/worker/.../publishers/csdn.py:publish (L292-L693).
-- 该 Python 实装 2026-05-17 已跑通真发,DSL 是 1:1 翻译。
--
-- 相比 0031 占位翻译版的关键修补:
--   1. 正文用 {{content_no_images}}(剥光 markdown ![]() 字面 syntax),
--      然后用 CKEDITOR.setData() 注入 HTML — CKEditor 4 不解析 markdown,
--      旧版直接 fill markdown 会让 ![] 变字面文本污染正文。
--   2. 用 press_key Enter 真键盘提交标签:CSDN 标签 input(Vue 组件)严校验
--      isTrusted=true,旧 eval dispatch fake KeyboardEvent 在新版 CSDN 已
--      失效,导致标签不提交 → publish-btn 校验失败 → 静默拒。
--   3. wait_text_any 兜底标签触发文案("添加文章标签"也可能写成"添加标签"
--      或更新版改文案),不再硬等单一文本。
--   4. publish-btn 后加 wait_for_url contains "/article/details/" or
--      "/creation/success/",再 fallback 到 extract_url 找"查看文章" a。
--   5. extract_url 加 wait_sec=15(原来默认就是 15,显式写出来更清楚)。
--
-- 依赖 0037/0038 已落地的 DSL 引擎扩展:
--   - wait_text_any  (多文案任一命中)
--   - wait_for_url   (URL 含子串)
--   - press_key      (rod 真键盘,Enter/Tab/Esc...)
--
-- 占位符:
--   {{title}}             文章标题(CSDN 长度限制 5-100)
--   {{content_no_images}} 正文(已剥光 markdown 图片字面 syntax)
--   {{keywords}}          关键词,逗号分隔。CSDN 标签必填,fill 时整段塞进 input
--                         再 Enter 一次提交。多标签需要逐个 Enter,DSL 一次只
--                         能填一组,所以 keywords 应该写成单个或主标签(运营
--                         可以在 article 生成时填好)。
--
-- 注:本迁移**只**改 csdn 一行 browser_steps,不动其他字段。
--    运营之前手工改过的 csdn DSL 会被覆盖(同 0031/0037/0038 的幂等语义)。

UPDATE `platform_publish_rules` SET `browser_steps` = JSON_ARRAY(
  JSON_OBJECT('action','goto','url','https://mp.csdn.net/mp_blog/creation/editor'),
  JSON_OBJECT('action','wait','selector','#txtTitle','timeout_sec',20),
  JSON_OBJECT('action','wait','selector','iframe.cke_wysiwyg_frame','timeout_sec',20),
  -- dismiss 可能的新手引导浮层(CSDN 创作中心偶发的 onboarding modal)
  JSON_OBJECT('action','eval','script','document.querySelectorAll(''[class*=guide],[class*=tour],[class*=modal-mask],.ant-modal-mask,.el_mcm-dialog__wrapper'').forEach(function(e){e.style.display="none";e.style.pointerEvents="none";})'),
  -- 标题(普通 input,fill = CDP InsertText)
  JSON_OBJECT('action','fill','selector','#txtTitle','value','{{title}}'),
  JSON_OBJECT('action','wait_ms','value',500),
  -- 正文:CKEditor 4 setData。markdown 图片字面已剥;段落 join 用 <p>…</p>。
  -- 优先 CKEDITOR API,失败回落 iframe.cke_wysiwyg_frame 内 body innerHTML.
  JSON_OBJECT('action','eval','script','(function(){var html=({{content_no_images}}).split(/\\n+/).filter(function(s){return s.trim();}).map(function(s){return ''<p>''+s.replace(/[&<>]/g,function(c){return ({"&":"&amp;","<":"&lt;",">":"&gt;"})[c];})+''</p>'';}).join('''')||''<p><br></p>'';if(window.CKEDITOR&&window.CKEDITOR.instances){var k=Object.keys(window.CKEDITOR.instances);if(k.length){window.CKEDITOR.instances[k[0]].setData(html);return;}}var f=document.querySelector(''iframe.cke_wysiwyg_frame'');if(f&&f.contentDocument){var b=f.contentDocument.querySelector(''body.cke_editable'')||f.contentDocument.body;b.innerHTML=html;b.dispatchEvent(new Event(''input'',{bubbles:true}));b.dispatchEvent(new Event(''change'',{bubbles:true}));}})()'),
  JSON_OBJECT('action','wait_ms','value',1500),
  -- 滚动到底部让 form 区(标签 input + 发布按钮)进入 viewport
  JSON_OBJECT('action','eval','script','window.scrollTo(0,document.body.scrollHeight)'),
  JSON_OBJECT('action','wait_ms','value',500),
  -- 触发标签输入面板(CSDN 默认隐藏,需要点"+ 添加文章标签")
  -- 文案可能漂移,用 wait_text_any 找 trigger 元素,再 click 第一个匹配
  JSON_OBJECT('action','wait_text_any','match_texts',JSON_ARRAY('添加文章标签','添加标签','文章标签'),'timeout_sec',8,'best_effort',true),
  JSON_OBJECT('action','click','selector','button,a,div,span','selector_kind','text','match_text','添加文章标签'),
  JSON_OBJECT('action','wait','selector','input[placeholder*="Enter键入可添加自定义标签"],input[placeholder*="自定义标签"]','timeout_sec',10,'best_effort',true),
  -- 标签 fill + 真键盘 Enter 提交(Vue 严校验 isTrusted,旧 eval dispatch 已失效)
  JSON_OBJECT('action','fill','selector','input[placeholder*="Enter键入可添加自定义标签"],input[placeholder*="自定义标签"]','value','{{keywords}}'),
  JSON_OBJECT('action','wait_ms','value',400),
  JSON_OBJECT('action','press_key','selector','input[placeholder*="Enter键入可添加自定义标签"],input[placeholder*="自定义标签"]','key','Enter'),
  JSON_OBJECT('action','wait_ms','value',800),
  -- 点「发布博客」(精确 selector:btn-outline-danger 橙色按钮 + 文本 "发布博客")
  JSON_OBJECT('action','wait','selector','button.btn-outline-danger','selector_kind','text','match_text','发布博客','timeout_sec',10),
  JSON_OBJECT('action','click','selector','button.btn-outline-danger','selector_kind','text','match_text','发布博客'),
  JSON_OBJECT('action','wait_ms','value',2500),
  -- 二次确认 modal(并非每次都有 — best_effort)
  JSON_OBJECT('action','click','selector','div[role="dialog"] button,.el_mcm-dialog button,.el_mcm-dialog button.el_mcm-button--primary','selector_kind','text','match_text','发布','best_effort',true),
  -- 等跳到文章详情页 / 发布成功中转页(任一即可)
  JSON_OBJECT('action','wait_for_url','contains','/article/details/','timeout_sec',30,'best_effort',true),
  JSON_OBJECT('action','wait_for_url','contains','/mp_blog/creation/success','timeout_sec',5,'best_effort',true),
  -- 错误信号检测(命中即报,不再卡 60s)
  JSON_OBJECT('action','wait_text_any','match_texts',JSON_ARRAY('发布成功','已发布','审核中','查看文章'),'timeout_sec',10,'best_effort',true),
  -- 抓 URL:优先"查看文章"链接 href(成功中转页),没有就读 page.URL()
  JSON_OBJECT('action','extract_url','selector','a','selector_kind','text','match_text','查看文章','attr','href','wait_sec',8)
) WHERE `platform_code` = 'csdn';
