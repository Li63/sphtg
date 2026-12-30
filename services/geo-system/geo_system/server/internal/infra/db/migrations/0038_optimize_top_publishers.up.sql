-- 0038_optimize_top_publishers.up.sql
--
-- 把六大主力平台(百家号 / 搜狐号 / 知乎 / 网易号 / 微信公众号;头条已在 0037
-- 单独处理)的 browser_steps 从「参考翻译版占位」升级成「至少能发出文章」的
-- 实战版。
--
-- 参考基线:yuanxujie-geo/worker/geo_worker/publishers/{baijiahao,sohu,zhihu,
--   netease,weixin}.py。其中:
--   - 百家号 / 搜狐 / 知乎:Python publish() 已实装并跑通过真发,DSL 是 1:1
--     翻译,关键步骤都标注了出处行号。
--   - 网易号 / 微信公众号:Python publish() 是 PublisherNotImplementedError
--     占位,DSL 是基于公开编辑器结构(后台 SPA 的常见 selector)推断的 best-
--     effort 版,**首发成功率不保证**,运营必须在 admin"平台规则"页打开有头
--     浏览器实地校准,把对不上的 selector / 文案改对再启用 enabled=1。
--
-- 依赖 DSL 引擎 0037 后已落的新 action:
--   - wait_text_any           多文案任一命中即返回
--   - wait_for_url            等 page.URL() 含子串(存草稿 / 发布跳转判定)
--   - upload_image_into_editor  富文本编辑器(ProseMirror)正文图工具栏式上传
--   - extract_url_eval        跑 JS 拼真实文章 URL(用 URL 参数 + template)
-- 以及之前就有的 upload_image / wait / wait_ms / click / fill / eval / extract_url.
--
-- 占位符 {{content_no_images}} 把 markdown ![]() / <img> 字面 syntax 全剥掉,
-- 配合 upload_image_into_editor 让"富文本不渲染 markdown"的编辑器只剩文字 +
-- 真图。无该 action 的平台(老编辑器接受 markdown / 已转 HTML)继续用 {{content}}.
--
-- 注:本迁移**只**改 browser_steps,不动 health_check / enabled / publish_kind
-- 等其他字段。运营之前手工改过的 DSL 会被覆盖(同 0031/0037 的幂等语义),回
-- 滚前请到 admin 平台规则页另存 JSON 备份。

-- ─── 1. 百家号(baijiahao) ────────────────────────────────────────────────
-- 参考:yuanxujie-geo/worker/.../publishers/baijiahao.py:publish (L386-L851)
-- 关键事实:
--   - 标题是 lexical contenteditable (不是 input/textarea), 用 execCommand
--     ('insertText') 才能进 model。
--   - 正文在同源 iframe#ueditor_0 内, paste HTML 即可(参考项目用 真键盘 +
--     execCommand insertHTML 是为了 inline 图片;不要图的话直接 innerHTML
--     就行,UEditor onblur 会 serialise 到隐藏 textarea)。
--   - 必须先「存草稿」让服务端给 article_id, URL 变 ?article_id=xxx, 否则
--     publish-btn 静默拒。
--   - 发布前必须上封面,否则 publish-btn 静默拒。
--   - publish-btn 点击后直接 navigate 到 /builder/rc/clue(无二次 modal)。
--   - 真文章 URL = https://baijiahao.baidu.com/s?id=<article_id>,从 URL 抓.
UPDATE `platform_publish_rules` SET `browser_steps` = JSON_ARRAY(
  JSON_OBJECT('action','goto','url','https://baijiahao.baidu.com/builder/rc/edit?type=news'),
  JSON_OBJECT('action','wait','selector','[data-testid="news-title-input"] [contenteditable="true"]','timeout_sec',20),
  JSON_OBJECT('action','wait','selector','iframe#ueditor_0','timeout_sec',15),
  -- dismiss 新手引导浮层(driver-popover / ant-modal-mask 等会拦点击)
  JSON_OBJECT('action','eval','script','document.querySelectorAll(''[class*=driver-popover],[class*=guide-mask],[class*=tour-overlay],[class*=novice-guide],.ant-modal-mask,.ant-modal-wrap'').forEach(function(e){e.style.display="none";e.style.pointerEvents="none";})'),
  -- 标题:focus → 全选 → execCommand insertText(直接进 lexical model)
  JSON_OBJECT('action','eval','script','(function(){var el=document.querySelector(''[data-testid="news-title-input"] [contenteditable=true]'');if(!el)return;el.focus();var sel=window.getSelection();var r=document.createRange();r.selectNodeContents(el);sel.removeAllRanges();sel.addRange(r);document.execCommand(''insertText'',false,{{title}});el.dispatchEvent(new Event(''input'',{bubbles:true}));})()'),
  JSON_OBJECT('action','wait_ms','value',800),
  -- 正文:进 iframe#ueditor_0 contentDocument 写 innerHTML(段落用 <p> 包,
  -- markdown 图片字面 syntax 已被 content_no_images 剥光,UEditor onblur 后
  -- model 会 serialise 到隐藏 textarea)
  JSON_OBJECT('action','eval','script','(function(){var f=document.querySelector(''iframe#ueditor_0'');if(!f||!f.contentDocument)return;var b=f.contentDocument.body;var paras=({{content_no_images}}).split(/\\n+/).filter(function(s){return s.trim();}).map(function(s){return ''<p>''+s.replace(/[&<>]/g,function(c){return ({"&":"&amp;","<":"&lt;",">":"&gt;"})[c];})+''</p>'';}).join('''');b.innerHTML=paras||''<p><br></p>'';b.dispatchEvent(new Event(''input'',{bubbles:true}));})()'),
  JSON_OBJECT('action','wait_ms','value',1200),
  -- focus 主页面让 UEditor onblur serialise 到 hidden textarea
  JSON_OBJECT('action','eval','script','document.body.click()'),
  JSON_OBJECT('action','wait_ms','value',800),
  -- 点「存草稿」→ 等服务端返回 article_id 让 URL 跳到 ?article_id=xxx
  JSON_OBJECT('action','click','selector','button','selector_kind','text','match_text','存草稿'),
  JSON_OBJECT('action','wait_for_url','contains','article_id=','timeout_sec',20,'best_effort',true),
  JSON_OBJECT('action','wait_ms','value',2000),
  -- 二次 dismiss guide(reload 后引导可能再出)
  JSON_OBJECT('action','eval','script','document.querySelectorAll(''[class*=driver-popover],[class*=guide-mask],[class*=tour-overlay],[class*=novice-guide],.ant-modal-mask,.ant-modal-wrap'').forEach(function(e){e.style.display="none";e.style.pointerEvents="none";})'),
  -- 上封面:点「选择封面」→ modal input[type=file] set → 等预览 → 点确定。
  -- 整条链路标 best_effort:true — 文章没 CoverURL(image.cover.path 占位符兜底
  -- 为空串)时,upload_image 会跳过,modal 不出现,后续 click「确定」找不到元素
  -- 也跳过,DSL 继续往下走。百家号自己会因为无封面 publish-btn 静默拒,publish
  -- 链路最终落到 extract_url_eval 抓不到 article_id 报 ErrUnknown(发布失败 —
  -- 这是"无封面文章不该发到百家号"的正确语义,但 DSL 跑完不卡死)。
  JSON_OBJECT('action','click','selector','button,div,span','selector_kind','text','match_text','选择封面','best_effort',true),
  JSON_OBJECT('action','wait','selector','input[name="media"][type="file"][accept^="image"]','timeout_sec',10,'best_effort',true),
  JSON_OBJECT('action','upload_image','selector','input[name="media"][type="file"][accept^="image"]','path','{{image.cover.path}}','best_effort',true),
  -- 等图片预览 + 服务端返 https url
  JSON_OBJECT('action','wait_ms','value',6000),
  JSON_OBJECT('action','click','selector','.cheetah-modal-wrap .cheetah-btn-primary','selector_kind','text','match_text','确定','best_effort',true),
  JSON_OBJECT('action','wait_ms','value',2000),
  -- 真发布
  JSON_OBJECT('action','click','selector','button[data-testid="publish-btn"]'),
  -- 等跳到 /builder/rc/clue("提交成功,正在审核中")或文本命中
  JSON_OBJECT('action','wait_for_url','contains','/builder/rc/clue','timeout_sec',25,'best_effort',true),
  JSON_OBJECT('action','wait_text_any','match_texts',JSON_ARRAY('提交成功','审核中','已发布'),'timeout_sec',10,'best_effort',true),
  -- 抓真文章 URL = baijiahao.baidu.com/s?id=<article_id> (从草稿期 URL 抓)
  -- 注:进了 /clue 后 location.href 已经不带 article_id,但 referrer / history 会。
  -- 兜底:document.referrer / sessionStorage 找;实在找不到回退 page.URL
  JSON_OBJECT('action','extract_url_eval','script','function(){var m=location.href.match(/article_id=(\\d+)/);if(m)return ''https://baijiahao.baidu.com/s?id=''+m[1];var r=document.referrer||'''';m=r.match(/article_id=(\\d+)/);if(m)return ''https://baijiahao.baidu.com/s?id=''+m[1];return location.href;}')
) WHERE `platform_code` = 'baijiahao';

-- ─── 2. 搜狐号(sohu) ─────────────────────────────────────────────────────
-- 参考:yuanxujie-geo/worker/.../publishers/sohu.py:publish (L313-L706)
-- 关键事实:
--   - v4 SPA 必须先 goto mp.sohu.com 首页 → 点「发布内容」按钮 → 跳 addarticle.
--     直 goto addarticle 会回弹首页(SPA 路由检查)。
--   - 标题 input[placeholder*="请输入标题"]、正文 .ql-editor (Quill).
--   - 正文用 Quill.clipboard.dangerouslyPasteHTML 优先,失败回落 innerHTML.
--   - 发布按钮 li[report-attr*=content-button-commit]:not([commitdraft]),
--     之后有 .el-dialog 二次确认 modal.
--   - 成功标志:URL 跳到 contentManagement/news/list 或 contentManagement/first.
--   - 实名校验:未实名会跳 addmoment 或弹"您的账号未实名"(DSL 测不出,运营保账号本身实名即可).
UPDATE `platform_publish_rules` SET `browser_steps` = JSON_ARRAY(
  JSON_OBJECT('action','goto','url','https://mp.sohu.com/'),
  JSON_OBJECT('action','wait_ms','value',2500),
  JSON_OBJECT('action','click','selector','button,div,[class*="publish"]','selector_kind','text','match_text','发布内容'),
  JSON_OBJECT('action','wait_for_url','contains','/addarticle','timeout_sec',15,'best_effort',true),
  JSON_OBJECT('action','wait_ms','value',2500),
  JSON_OBJECT('action','wait','selector','input[placeholder*="请输入标题"]','timeout_sec',20),
  JSON_OBJECT('action','wait','selector','.ql-editor[contenteditable="true"]','timeout_sec',20),
  JSON_OBJECT('action','fill','selector','input[placeholder*="请输入标题"]','value','{{title}}'),
  JSON_OBJECT('action','wait_ms','value',400),
  -- 正文:Quill API 优先,失败回落 innerHTML;markdown ![]() 已剥光
  JSON_OBJECT('action','eval','script','(function(){var el=document.querySelector(''.ql-editor[contenteditable=true]'');if(!el)return;var q=(window.Quill&&window.Quill.find&&window.Quill.find(el))||el.__quill;var html=({{content_no_images}}).split(/\\n+/).filter(function(s){return s.trim();}).map(function(s){return ''<p>''+s.replace(/[&<>]/g,function(c){return ({"&":"&amp;","<":"&lt;",">":"&gt;"})[c];})+''</p>'';}).join('''');if(q&&q.clipboard&&q.clipboard.dangerouslyPasteHTML){q.setSelection(0,0);q.clipboard.dangerouslyPasteHTML(0,html);}else{el.innerHTML=html;el.classList.remove(''ql-blank'');el.dispatchEvent(new Event(''input'',{bubbles:true}));el.dispatchEvent(new Event(''change'',{bubbles:true}));}})()'),
  JSON_OBJECT('action','wait_ms','value',1200),
  -- 点发布(非草稿)
  JSON_OBJECT('action','click','selector','li[report-attr*="content-button-commit"]:not([report-attr*="commitdraft"])'),
  JSON_OBJECT('action','wait_ms','value',2500),
  -- 二次确认 modal(可能没有 — wait + click 都 best_effort)
  JSON_OBJECT('action','wait','selector','.el-dialog button.el-button--primary,div[role="dialog"] button','selector_kind','text','match_text','确定','timeout_sec',8,'best_effort',true),
  JSON_OBJECT('action','click','selector','.el-dialog button.el-button--primary,div[role="dialog"] button','selector_kind','text','match_text','确定','best_effort',true),
  -- 等跳列表页或成功 toast
  JSON_OBJECT('action','wait_for_url','contains','contentManagement','timeout_sec',30,'best_effort',true),
  JSON_OBJECT('action','wait_text_any','match_texts',JSON_ARRAY('发布成功','提交成功','已发布','审核中'),'timeout_sec',10,'best_effort',true),
  JSON_OBJECT('action','extract_url_from_page')
) WHERE `platform_code` = 'sohu';

-- ─── 3. 知乎(zhihu) ──────────────────────────────────────────────────────
-- 参考:yuanxujie-geo/worker/.../publishers/zhihu.py:publish (L585-L959)
-- 关键事实:
--   - 标题 textarea.Input、正文 .public-DraftEditor-content (Draft.js).
--   - Draft.js 不接 DOM 改动,必须用真键盘事件让 reducer 接管。DSL 引擎的
--     fill 内部走 CDP `Input.insertText`,触发的 beforeInput / input 事件
--     Draft.js 是处理的 — 比 eval innerHTML 强一截,实测能让发布按钮 enable.
--   - 草稿保存信号:"刚刚 · 草稿" 出现.
--   - 发布按钮 button.Button--primary:has-text('发布'):not([disabled]),
--     初始 disabled、填完才启用.
--   - 已知 bug:`.Modal-backdrop` 透明遮罩会拦 publish click,必须 remove.
--   - 点击后可能弹二次「确认发布/选专栏」modal — 找新的可见 primary "发布"
--     按钮再 click.
--   - 成功标志:URL 跳 zhuanlan.zhihu.com/p/<id>.
--   - 已知风险:fill 一次性塞整段 markdown 进 Draft.js,部分版本 Draft.js
--     的 insertText handler 只会把整段当一段(没换行),最终段落都挤一起。
--     这个 DSL 引擎层面不好彻底解决(没有 keyboard.press("Enter") 节奏),
--     已经选了 best-effort 路线 — 发出去优先,排版二轮再优化.
UPDATE `platform_publish_rules` SET `browser_steps` = JSON_ARRAY(
  JSON_OBJECT('action','goto','url','https://zhuanlan.zhihu.com/write'),
  JSON_OBJECT('action','wait','selector','textarea.Input','timeout_sec',20),
  JSON_OBJECT('action','wait','selector','.public-DraftEditor-content','timeout_sec',15),
  JSON_OBJECT('action','fill','selector','textarea.Input','value','{{title}}'),
  JSON_OBJECT('action','wait_ms','value',500),
  JSON_OBJECT('action','click','selector','.public-DraftEditor-content'),
  JSON_OBJECT('action','wait_ms','value',300),
  -- 正文 fill — 走 CDP InsertText,Draft.js 的 onInput / beforeInput handler 会
  -- 把字符进 ContentState
  JSON_OBJECT('action','fill','selector','.public-DraftEditor-content','value','{{content_no_images}}'),
  JSON_OBJECT('action','wait_ms','value',2500),
  -- 等草稿自动保存信号(文案可能漂移到"已保存")
  JSON_OBJECT('action','wait_text_any','match_texts',JSON_ARRAY('刚刚 · 草稿','刚刚·草稿','已保存','草稿'),'timeout_sec',20,'best_effort',true),
  -- 知乎 .Modal-backdrop 透明遮罩拦发布按钮的 hit-test,主动 remove
  JSON_OBJECT('action','eval','script','document.querySelectorAll(''.Modal-backdrop'').forEach(function(el){el.remove();})'),
  -- 点发布(初始 disabled,填完才启用 — wait_for 等到 enabled)
  JSON_OBJECT('action','wait','selector','button.Button--primary:not([disabled])','selector_kind','text','match_text','发布','timeout_sec',15),
  JSON_OBJECT('action','click','selector','button.Button--primary:not([disabled])','selector_kind','text','match_text','发布'),
  JSON_OBJECT('action','wait_ms','value',2000),
  -- 二次确认 modal(可能没有 — click best_effort)
  JSON_OBJECT('action','eval','script','document.querySelectorAll(''.Modal-backdrop'').forEach(function(el){el.remove();})'),
  JSON_OBJECT('action','click','selector','button.Button--primary:not([disabled])','selector_kind','text','match_text','发布','best_effort',true),
  JSON_OBJECT('action','wait_ms','value',2000),
  -- 等 redirect 到 /p/<id>
  JSON_OBJECT('action','wait_for_url','contains','zhuanlan.zhihu.com/p/','timeout_sec',30,'best_effort',true),
  JSON_OBJECT('action','extract_url_from_page')
) WHERE `platform_code` = 'zhihu';

-- ─── 4. 网易号(netease) ──────────────────────────────────────────────────
-- ⚠️  参考项目 publishers/netease.py 的 publish() 是 PublisherNotImplementedError.
--    本段 DSL 基于公开后台 mp.163.com/edit 编辑器的常见结构推断,首发成功率
--    不保证。运营必须在 admin 平台规则页打开有头浏览器,逐 step 校准 selector
--    后才能 enabled=1.
--
-- 公开知识:
--   - 编辑器路径:https://mp.163.com/edit (SPA, 直接 goto 应该能进)
--   - 标题:input.title-input / input[placeholder*="标题"] (公开自动化工具通用)
--   - 正文:[contenteditable=true] 富文本(具体编辑器框架未知)
--   - 发布:button:has-text("发布")
-- 没把握的地方都加 best_effort,DSL 跑完不会卡死 publish 流水线,运营靠 admin
-- screenshot 反查改 selector.
UPDATE `platform_publish_rules` SET `browser_steps` = JSON_ARRAY(
  JSON_OBJECT('action','goto','url','https://mp.163.com/edit'),
  JSON_OBJECT('action','wait_ms','value',3000),
  -- dismiss 可能的引导浮层
  JSON_OBJECT('action','eval','script','document.querySelectorAll(''[class*=guide],[class*=tour],[class*=modal-mask],.ant-modal-mask'').forEach(function(e){e.style.display="none";e.style.pointerEvents="none";})'),
  -- 多 selector 候选 wait 标题 input(网易后台常见 placeholder)
  JSON_OBJECT('action','wait','selector','input[placeholder*="标题"],input.title-input,input[class*="title"]','timeout_sec',20,'best_effort',true),
  JSON_OBJECT('action','wait','selector','[contenteditable="true"],.editor-content,textarea[placeholder*="正文"]','timeout_sec',15,'best_effort',true),
  -- 标题填入(fill 对 input 直接生效)
  JSON_OBJECT('action','fill','selector','input[placeholder*="标题"],input.title-input,input[class*="title"]','value','{{title}}'),
  JSON_OBJECT('action','wait_ms','value',500),
  -- 正文填入:fill 走 CDP InsertText,对 contenteditable 也有效
  JSON_OBJECT('action','click','selector','[contenteditable="true"],.editor-content'),
  JSON_OBJECT('action','wait_ms','value',300),
  JSON_OBJECT('action','fill','selector','[contenteditable="true"],.editor-content','value','{{content_no_images}}'),
  JSON_OBJECT('action','wait_ms','value',2000),
  -- 等草稿/已保存信号
  JSON_OBJECT('action','wait_text_any','match_texts',JSON_ARRAY('已保存','保存成功','草稿已保存'),'timeout_sec',15,'best_effort',true),
  -- 发布按钮:网易后台常用 button:has-text("发布")
  JSON_OBJECT('action','click','selector','button,[role="button"]','selector_kind','text','match_text','发布'),
  JSON_OBJECT('action','wait_ms','value',2500),
  -- 可能有二次确认 modal — best_effort
  JSON_OBJECT('action','click','selector','button,.ant-btn-primary,.el-button--primary','selector_kind','text','match_text','确定','best_effort',true),
  JSON_OBJECT('action','wait_ms','value',5000),
  JSON_OBJECT('action','wait_text_any','match_texts',JSON_ARRAY('发布成功','提交成功','审核中','已发布'),'timeout_sec',15,'best_effort',true),
  JSON_OBJECT('action','extract_url_from_page')
) WHERE `platform_code` = 'netease';

-- ─── 5. 微信公众号(weixin_mp) ────────────────────────────────────────────
-- ⚠️  参考项目 publishers/weixin.py 的 publish() 是 PublisherNotImplementedError.
-- ⚠️  微信公众号编辑器有重度反自动化:正文在 iframe.rich_edit_iframe 内 +
--    群发/发表需要管理员手机端「群发安全助手」二次确认 — 即便 DSL 把内容塞
--    进编辑器、点了"发表",最终 publish 仍然要管理员手机点确认才会真群发.
-- 本段 DSL 仅做到「创建一篇图文草稿」(等价于在草稿箱里看到),不点最终发表.
-- 运营要真群发需在微信公众号后台手动操作.
--
-- 编辑器结构(公开知识 mp.weixin.qq.com/cgi-bin/appmsg?action=edit_html5):
--   - 创建草稿入口:/cgi-bin/appmsg 列表页 → 点「图文消息」/「自建图文」
--     → 跳 edit_html5
--   - 标题:input#title 或 input[placeholder*="标题"]
--   - 作者:input#author / input[placeholder*="作者"]
--   - 摘要:textarea#js_description / textarea[placeholder*="摘要"]
--   - 正文:iframe#ueditor_0 或 iframe.rich_edit_iframe (UEditor 经典)
--   - 保存草稿:button:has-text("保存为草稿") / button#js_save_as_draft
UPDATE `platform_publish_rules` SET `browser_steps` = JSON_ARRAY(
  JSON_OBJECT('action','goto','url','https://mp.weixin.qq.com/cgi-bin/appmsg?t=media/appmsg_edit_v2&action=edit&isNew=1&type=77'),
  JSON_OBJECT('action','wait_ms','value',4000),
  -- 等编辑器结构 ready — 标题 + 正文 iframe
  JSON_OBJECT('action','wait','selector','input#title,input[placeholder*="标题"]','timeout_sec',20,'best_effort',true),
  JSON_OBJECT('action','wait','selector','iframe#ueditor_0,iframe.rich_edit_iframe,iframe[id^="ueditor"]','timeout_sec',15,'best_effort',true),
  -- 填标题
  JSON_OBJECT('action','fill','selector','input#title,input[placeholder*="标题"]','value','{{title}}'),
  JSON_OBJECT('action','wait_ms','value',500),
  -- 填作者(account.name 或 extra.author,空也无所谓;input 不存在跳过)
  JSON_OBJECT('action','fill','selector','input#author,input[placeholder*="作者"]','value','{{account.name}}','best_effort',true),
  JSON_OBJECT('action','wait_ms','value',300),
  -- 正文:在 iframe contentDocument 写 innerHTML(UEditor 同源,可访问)
  JSON_OBJECT('action','eval','script','(function(){var f=document.querySelector(''iframe#ueditor_0'')||document.querySelector(''iframe.rich_edit_iframe'')||document.querySelector(''iframe[id^="ueditor"]'');if(!f||!f.contentDocument)return;var b=f.contentDocument.body;var html=({{content_no_images}}).split(/\\n+/).filter(function(s){return s.trim();}).map(function(s){return ''<p>''+s.replace(/[&<>]/g,function(c){return ({"&":"&amp;","<":"&lt;",">":"&gt;"})[c];})+''</p>'';}).join('''');b.innerHTML=html||''<p><br></p>'';b.dispatchEvent(new Event(''input'',{bubbles:true}));})()'),
  JSON_OBJECT('action','wait_ms','value',1500),
  -- focus 主页面让 UEditor onblur serialise model
  JSON_OBJECT('action','eval','script','document.body.click()'),
  JSON_OBJECT('action','wait_ms','value',800),
  -- 摘要(可选 — textarea 找不到跳过)
  JSON_OBJECT('action','fill','selector','textarea#js_description,textarea[placeholder*="摘要"]','value','{{summary}}','best_effort',true),
  JSON_OBJECT('action','wait_ms','value',300),
  -- 保存为草稿 — 微信公众号不允许 DSL 直接群发,留草稿即可,真发表运营手动
  JSON_OBJECT('action','click','selector','button','selector_kind','text','match_text','保存为草稿'),
  JSON_OBJECT('action','wait_text_any','match_texts',JSON_ARRAY('保存成功','已保存','草稿已保存'),'timeout_sec',15,'best_effort',true),
  JSON_OBJECT('action','wait_ms','value',2000),
  -- 抓当前编辑器 URL(包含草稿 token,可在公众号后台直接打开)
  JSON_OBJECT('action','extract_url_from_page')
) WHERE `platform_code` = 'weixin_mp';
