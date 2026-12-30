-- 0031_fill_platform_browser_steps.up.sql
--
-- 把 0029 灌进去的 15 个内置平台的 `browser_steps` 从空数组 JSON_ARRAY() 补成
-- 「参考翻译版」。数据来源:参考项目 yuanxujie-geo/worker/geo_worker/publishers/*.py
-- 已经实测验证过的 Playwright 流程,逐平台改写成本项目 browserpub 的 DSL。
--
-- ┌─ 翻译说明 ───────────────────────────────────────────────────────────────┐
-- │                                                                          │
-- │ 1) Playwright → go-rod DSL 的等价对照(本迁移采用):                     │
-- │      page.goto(URL)                  → {"action":"goto","url":"..."}     │
-- │      locator.wait_for(state=visible) → {"action":"wait","selector":"..."}│
-- │      locator.fill(v)                 → {"action":"fill",...,"value":"v"} │
-- │      locator.click()                 → {"action":"click","selector":"..."}│
-- │      page.locator("X:has-text('Y')") → {selector:"X",selector_kind:"text",│
-- │                                          match_text:"Y"}                 │
-- │      page.evaluate(JS)               → {"action":"eval","script":"..."}  │
-- │      locator.set_input_files(p)      → {"action":"upload_image",path:p}  │
-- │                                                                          │
-- │ 2) 不可直翻的能力,在 DSL 里改用 eval 兜底:                              │
-- │    - iframe 内 contenteditable(百家号 UEditor / CSDN CKEditor)         │
-- │    - 业务对象注入(sxz 的 Vue vm.handleSave / cnblogs 的 monaco)         │
-- │    - 真键盘节奏(zhihu Draft.js 必须真键盘,改用 set_value 退而求其次)   │
-- │                                                                          │
-- │ 3) 所有平台仍保持 enabled=0。本迁移只翻译参考流程,把"selector / URL /  │
-- │    步骤顺序"先固化到数据库,**不代表 DSL 立刻可发布真文章**。运营仍需  │
-- │    到 admin"平台发布规则"页打开有头浏览器,逐步校验每个 step、调整     │
-- │    selector 是否还鲜活,再改 enabled=1。详见                             │
-- │    docs/platform-publisher-rules.md 第 4.A 节。                          │
-- │                                                                          │
-- │ 4) 幂等:UPDATE ... WHERE platform_code = ?。运营手工修改过的 DSL 会被  │
-- │    本迁移覆盖回参考翻译版。重跑前请到 admin"平台发布规则"页另存 JSON。│
-- │    回滚 0031.down.sql 会把 browser_steps 恢复为空数组,等价 0029 状态。 │
-- │                                                                          │
-- │ 5) 占位符约定(浏览引擎 buildVars):                                     │
-- │      {{title}} {{content}} {{summary}} {{cover}} {{keywords}}            │
-- │      {{account.name}} {{account.login}}                                  │
-- │      {{extra.xxx}}   ← account.extra_config[xxx]                         │
-- │      {{image.0.path}} {{image.0.url}} {{image.cover.path}} ...           │
-- └──────────────────────────────────────────────────────────────────────────┘

-- ─── 1. 百家号 ─────────────────────────────────────────────────────────────
-- 编辑器:https://baijiahao.baidu.com/builder/rc/edit?type=news
-- 标题:[data-testid="news-title-input"] [contenteditable=true](lexical)
-- 正文:iframe#ueditor_0 内 body(UEditor)
-- 封面:必填 → "选择封面" → modal 内 input[type=file] → "确定"
-- 发布:button[data-testid="publish-btn"](2026-05 实测无二次 modal,直接跳 /clue)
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

-- ─── 2. 搜狐号 ─────────────────────────────────────────────────────────────
-- 入口:mp.sohu.com 首页点"发布内容" → 跳 v4/news/addarticle
-- 标题:input[placeholder*="请输入标题"]
-- 正文:.ql-editor[contenteditable=true](Quill)
-- 发布:li[report-attr*="content-button-commit"]:not([report-attr*="commitdraft"])
-- 二次确认:.el-dialog button.el-button--primary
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

-- ─── 3. 博客园 ─────────────────────────────────────────────────────────────
-- 编辑器:https://i.cnblogs.com/articles/edit(文章 tab,非随笔)
-- 标题:input#post-title(普通 input,fill 直接生效)
-- 正文:textarea#md-editor(Markdown 原生,fill 灌入即可)
-- 发布:button[data-el-locator="publishBtn"](监听 POST /api/posts 拿 url)
-- 注:publish 成功后编辑器 URL 不变,从 POST 响应 body 取真实 URL — DSL 用
--    extract_url 兜底走 /api/articles 列表第一条
-- ⚠️ 已知风险:如果本次 publish 实际失败(例如博客园企业博客付费额度耗尽,
--    API 返回 400),编辑器停在原页,DSL 仍 goto 文章列表 + 抓第一条 a[href*="/p/"]
--    会拿到**上一次成功发布**的旧文章 URL,误标 success!参考项目通过监听
--    POST /api/posts 响应码识别失败 — DSL 引擎缺这能力。运营本地校准时,**必须**
--    在 publishBtn 点击后插入 wait step 等"发布成功" / "发布失败" 文本,
--    用 toast 文本区分;或者让运营改 DSL 引擎加 "intercept_xhr" action。
UPDATE `platform_publish_rules` SET `browser_steps` = JSON_ARRAY(
  JSON_OBJECT('action','goto','url','https://i.cnblogs.com/articles/edit'),
  JSON_OBJECT('action','wait','selector','input#post-title','timeout_sec',15),
  JSON_OBJECT('action','wait','selector','textarea#md-editor','timeout_sec',15),
  JSON_OBJECT('action','fill','selector','input#post-title','value','{{title}}'),
  JSON_OBJECT('action','set_value','selector','textarea#md-editor','value','{{content}}'),
  JSON_OBJECT('action','wait_ms','value',1200),
  JSON_OBJECT('action','click','selector','button[data-el-locator="publishBtn"]'),
  JSON_OBJECT('action','wait_ms','value',8000),
  JSON_OBJECT('action','goto','url','https://i.cnblogs.com/articles'),
  JSON_OBJECT('action','wait_ms','value',2000),
  JSON_OBJECT('action','extract_url','selector','a[href*="cnblogs.com/"][href*="/p/"]','attr','href')
) WHERE `platform_code` = 'cnblogs';

-- ─── 4. CSDN ──────────────────────────────────────────────────────────────
-- 编辑器:https://mp.csdn.net/mp_blog/creation/editor
-- 标题:#txtTitle(普通 input)
-- 正文:iframe.cke_wysiwyg_frame 内 body.cke_editable(CKEditor 4 — 用 CKEDITOR.instances 注入)
-- 标签:点"添加文章标签" → input[placeholder*='Enter键入可添加自定义标签'] → 逐个 type+Enter
-- 发布:button.btn-outline-danger 内 span 文本"发布博客"
-- 跳转:跳到 /mp_blog/creation/success/{id},抓"查看文章"a 的 href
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

-- ─── 5. 简书 ───────────────────────────────────────────────────────────────
-- 编辑器:https://www.jianshu.com/writer(不带 #/notebooks,会 404)
-- 入口:侧栏点"新建文章"
-- 标题:input[type="text"]:not([placeholder]):not([name])
-- 正文:div.kalamu-area[contenteditable=true](Kalamu 编辑器,支持 markdown 即时渲染)
-- 发布:a[data-action="publicize"] → modal 内点"直接发布"
-- 已发文章:https://www.jianshu.com/p/{shortid}
-- 注:账号未绑手机会弹"绑定手机"占位,无法自动 publish — 由 health_check banned 拦截
-- ⚠️ 正文区是 contenteditable div,**set_value 对它完全无效**(el.value=v 给 div
--    加属性,不改 innerText/innerHTML;Kalamu 不会看到内容)。这里用 eval 注入
--    innerText + 派发 input 事件。Kalamu 编辑器监听的是 keydown,所以即便 input
--    事件派出去 Kalamu 内部 model 也可能不响应 — 这一段标为"参考翻译版占位",
--    必由运营本地校准时改成多步 keyboard 操作(参考项目用 page.keyboard.type)。
UPDATE `platform_publish_rules` SET `browser_steps` = JSON_ARRAY(
  JSON_OBJECT('action','goto','url','https://www.jianshu.com/writer'),
  JSON_OBJECT('action','wait_ms','value',2500),
  JSON_OBJECT('action','click','selector','a,button,div','selector_kind','text','match_text','新建文章'),
  JSON_OBJECT('action','wait_ms','value',2500),
  JSON_OBJECT('action','wait','selector','div.kalamu-area[contenteditable="true"]','timeout_sec',15),
  JSON_OBJECT('action','wait','selector','input[type="text"]:not([placeholder]):not([name])','timeout_sec',8),
  JSON_OBJECT('action','fill','selector','input[type="text"]:not([placeholder]):not([name])','value','{{title}}'),
  JSON_OBJECT('action','wait_ms','value',400),
  JSON_OBJECT('action','eval','script','(function(){const el=document.querySelector(''div.kalamu-area[contenteditable=true]'');if(!el)return;el.focus();el.innerText={{content}};el.dispatchEvent(new Event(''input'',{bubbles:true}));})()'),
  JSON_OBJECT('action','wait_ms','value',2500),
  JSON_OBJECT('action','wait','selector','div,span,p','selector_kind','text','match_text','已保存','timeout_sec',12),
  JSON_OBJECT('action','click','selector','a[data-action="publicize"]'),
  JSON_OBJECT('action','wait_ms','value',2000),
  JSON_OBJECT('action','click','selector','button,a,div,span','selector_kind','text','match_text','直接发布'),
  JSON_OBJECT('action','wait_ms','value',6000),
  JSON_OBJECT('action','extract_url','selector','a[href*="/p/"]','attr','href','wait_sec',15)
) WHERE `platform_code` = 'jianshu';

-- ─── 6. 知乎 ───────────────────────────────────────────────────────────────
-- 编辑器:https://zhuanlan.zhihu.com/write
-- 标题:textarea.Input(placeholder="请输入标题(最多 100 个字)")
-- 正文:.public-DraftEditor-content(Draft.js — 必须真键盘;Draft.js 不接受 DOM
--      改动,DSL 用 eval 注入 innerText 仅占位)
-- 发布按钮:button.Button--primary 文本"发布"(初始 disabled,填完启用)
-- 已发文章:https://zhuanlan.zhihu.com/p/<id>(发布后自动 redirect)
-- ⚠️ Draft.js reducer 只响应真键盘 keydown 事件序列。本 DSL 用 eval 写 innerText
--    无效(Draft.js 会忽略 DOM 改动),"发布"按钮会保持 disabled 直到运营本地校准
--    时改为多步 keyboard 节奏 step。参考项目走 page.keyboard.type 逐段输入。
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

-- ─── 7. 今日头条 ───────────────────────────────────────────────────────────
-- 发布 URL:https://mp.toutiao.com/profile_v4/graphic/publish
-- 标题:textarea[placeholder*="文章标题"]
-- 正文:.ProseMirror
-- 发布两步:button.byte-btn-primary 文本"预览并发布" → 同按钮文本"确认发布"
--   (实测有时进入预览页前会先展开"封面/原创城市/广告/首发"设置面板)
-- 抓 URL:跳到 /profile_v4/graphic/publish-success?pgc_id={id} 或抓"查看文章"
UPDATE `platform_publish_rules` SET `browser_steps` = JSON_ARRAY(
  JSON_OBJECT('action','goto','url','https://mp.toutiao.com/profile_v4/graphic/publish'),
  JSON_OBJECT('action','wait','selector','textarea[placeholder*="文章标题"]','timeout_sec',20),
  JSON_OBJECT('action','wait','selector','.ProseMirror','timeout_sec',15),
  JSON_OBJECT('action','fill','selector','textarea[placeholder*="文章标题"]','value','{{title}}'),
  JSON_OBJECT('action','wait_ms','value',500),
  JSON_OBJECT('action','click','selector','.ProseMirror'),
  JSON_OBJECT('action','wait_ms','value',300),
  JSON_OBJECT('action','fill','selector','.ProseMirror','value','{{content}}'),
  JSON_OBJECT('action','wait_ms','value',2500),
  JSON_OBJECT('action','wait','selector','div,span,p','selector_kind','text','match_text','草稿已保存','timeout_sec',15),
  JSON_OBJECT('action','click','selector','button.byte-btn-primary','selector_kind','text','match_text','预览并发布'),
  JSON_OBJECT('action','wait_ms','value',3000),
  JSON_OBJECT('action','click','selector','button.byte-btn-primary','selector_kind','text','match_text','确认发布'),
  JSON_OBJECT('action','wait_ms','value',6000),
  JSON_OBJECT('action','extract_url','selector','a','selector_kind','text','match_text','查看文章','attr','href','wait_sec',15)
) WHERE `platform_code` = 'toutiao';

-- ─── 8. 微信公众号 ─────────────────────────────────────────────────────────
-- ⚠️  参考项目 publish 未实装(WeixinPublisher.publish 直接抛 PublisherNotImplementedError)
-- 仅做"打开草稿箱 → 等"图文消息"按钮可见"的占位 DSL,让运营可以在 admin 平台规则
-- 页打开有头浏览器对照编辑器实测后补全 step。
UPDATE `platform_publish_rules` SET `browser_steps` = JSON_ARRAY(
  JSON_OBJECT('action','goto','url','https://mp.weixin.qq.com/cgi-bin/appmsg'),
  JSON_OBJECT('action','wait_ms','value',2500),
  JSON_OBJECT('action','wait','selector','a,button,div,span','selector_kind','text','match_text','图文消息','timeout_sec',15),
  JSON_OBJECT('action','screenshot','path','/tmp/geo-weixin-placeholder.png')
) WHERE `platform_code` = 'weixin_mp';

-- ─── 9. 网易号 ─────────────────────────────────────────────────────────────
-- ⚠️  参考项目 publish 未实装。占位 DSL:打开后台首页 → 截图。
UPDATE `platform_publish_rules` SET `browser_steps` = JSON_ARRAY(
  JSON_OBJECT('action','goto','url','https://mp.163.com/'),
  JSON_OBJECT('action','wait_ms','value',2500),
  JSON_OBJECT('action','screenshot','path','/tmp/geo-netease-placeholder.png')
) WHERE `platform_code` = 'netease';

-- ─── 10. 微博 ──────────────────────────────────────────────────────────────
-- ⚠️  参考项目 publish 未实装(新号 3-7 天实名/养号期,直接 skipped)。
-- 占位 DSL:打开长文编辑器 → 截图。运营在号养通过后补。
UPDATE `platform_publish_rules` SET `browser_steps` = JSON_ARRAY(
  JSON_OBJECT('action','goto','url','https://card.weibo.com/article/v3/editor'),
  JSON_OBJECT('action','wait_ms','value',2500),
  JSON_OBJECT('action','screenshot','path','/tmp/geo-weibo-placeholder.png')
) WHERE `platform_code` = 'weibo';

-- ─── 11. B 站专栏 ─────────────────────────────────────────────────────────
-- ⚠️  参考项目 publish 未实装。占位 DSL:打开专栏编辑器 → 截图。
UPDATE `platform_publish_rules` SET `browser_steps` = JSON_ARRAY(
  JSON_OBJECT('action','goto','url','https://member.bilibili.com/platform/upload/text/new-article'),
  JSON_OBJECT('action','wait_ms','value',2500),
  JSON_OBJECT('action','screenshot','path','/tmp/geo-bilibili-placeholder.png')
) WHERE `platform_code` = 'bilibili';

-- ─── 12. 企鹅号 ───────────────────────────────────────────────────────────
-- ⚠️  参考项目 publish 未实装。占位 DSL:打开文章编辑器 → 截图。
UPDATE `platform_publish_rules` SET `browser_steps` = JSON_ARRAY(
  JSON_OBJECT('action','goto','url','https://om.qq.com/main/creation/article'),
  JSON_OBJECT('action','wait_ms','value',2500),
  JSON_OBJECT('action','screenshot','path','/tmp/geo-om-qq-placeholder.png')
) WHERE `platform_code` = 'om_qq';

-- ─── 13. 商业新知 ─────────────────────────────────────────────────────────
-- 编辑器:https://{user}.shangyexinzhi.com/admin/#/addTuwen
-- {user} 由 account.extra_config.user_subdomain 提供(必填)
-- 发布逻辑 - 参考项目直接调 Vue 实例 vm.handleSave(1) 走平台原生 publish API
-- (DOM 表单交互 cropper 卡死过,内部 API 反而稳)。
-- DSL 同样走 eval + Vue $children 递归找出 Tuwen 实例。
UPDATE `platform_publish_rules` SET `browser_steps` = JSON_ARRAY(
  JSON_OBJECT('action','goto','url','https://{{extra.user_subdomain}}.shangyexinzhi.com/admin/#/addTuwen'),
  JSON_OBJECT('action','wait_ms','value',5000),
  JSON_OBJECT('action','eval','script','(function(){function find(r,d){if(d>6||!r)return null;if(r.$options&&Object.keys(r.$data||{}).includes(''cropper''))return r;for(var i=0;i<(r.$children||[]).length;i++){var x=find(r.$children[i],d+1);if(x)return x;}return null;}const app=document.querySelector(''#app'');const vm=app&&app.__vue__?find(app.__vue__,0):null;if(!vm)return;vm.title={{title}};vm.brief=({{summary}}||({{content}}).slice(0,80));vm.content=({{content}});vm.handleSave&&vm.handleSave(1);})()'),
  JSON_OBJECT('action','wait_ms','value',8000),
  JSON_OBJECT('action','extract_url_from_page')
) WHERE `platform_code` = 'sxz';

-- ─── 14. 列举网 ──────────────────────────────────────────────────────────
-- 入口模板:https://post.lieju.com/<city>/<cat>/
-- ExtraConfig 必填:city_code / category_code / linkman / mobphone / dizhi
-- 字段:#atc_title #atc_dizhi #atc_content #atc_linkman #atc_mobphone
-- 发布:#sub(form submit,服务端 redirect 到详情页)
-- 注意:免费套餐图片上限 2 张 / 单图 1MB,本 DSL 不涉及图片
UPDATE `platform_publish_rules` SET `browser_steps` = JSON_ARRAY(
  JSON_OBJECT('action','goto','url','https://post.lieju.com/{{extra.city_code}}/{{extra.category_code}}/'),
  JSON_OBJECT('action','wait','selector','#atc_title','timeout_sec',15),
  JSON_OBJECT('action','wait','selector','#atc_content','timeout_sec',10),
  JSON_OBJECT('action','fill','selector','#atc_title','value','{{title}}'),
  JSON_OBJECT('action','fill','selector','#atc_dizhi','value','{{extra.dizhi}}'),
  JSON_OBJECT('action','fill','selector','#atc_content','value','{{content}}'),
  JSON_OBJECT('action','fill','selector','#atc_linkman','value','{{extra.linkman}}'),
  JSON_OBJECT('action','fill','selector','#atc_mobphone','value','{{extra.mobphone}}'),
  JSON_OBJECT('action','wait_ms','value',500),
  JSON_OBJECT('action','click','selector','#sub'),
  JSON_OBJECT('action','wait_ms','value',5000),
  JSON_OBJECT('action','extract_url_from_page')
) WHERE `platform_code` = 'lieju';

-- ─── 15. 无忧商务网 ──────────────────────────────────────────────────────
-- 发资讯:http://ua.cn5135.com/_App/Users/Enterprise/tech/tech_Add.aspx?Action=Add
-- 字段:#txtTitle / #txtContent / #ddlClassID/#ddlNClassID/#ddlAClassID 三级分类
-- 发布:#btnOK(form submit → 同 URL POST → 跳 tech_Manage.aspx)
-- 协议 HTTP,无封面字段
UPDATE `platform_publish_rules` SET `browser_steps` = JSON_ARRAY(
  JSON_OBJECT('action','goto','url','http://ua.cn5135.com/_App/Users/Enterprise/tech/tech_Add.aspx?Action=Add'),
  JSON_OBJECT('action','wait','selector','input#txtTitle','timeout_sec',15),
  JSON_OBJECT('action','wait','selector','textarea#txtContent','timeout_sec',10),
  JSON_OBJECT('action','select','selector','select#ddlClassID','value','{{extra.class1_name}}'),
  JSON_OBJECT('action','wait_ms','value',300),
  JSON_OBJECT('action','select','selector','select#ddlNClassID','value','{{extra.class2_name}}'),
  JSON_OBJECT('action','wait_ms','value',300),
  JSON_OBJECT('action','select','selector','select#ddlAClassID','value','{{extra.class3_name}}'),
  JSON_OBJECT('action','fill','selector','input#txtTitle','value','{{title}}'),
  JSON_OBJECT('action','fill','selector','textarea#txtContent','value','{{content}}'),
  JSON_OBJECT('action','wait_ms','value',500),
  JSON_OBJECT('action','click','selector','input#btnOK'),
  JSON_OBJECT('action','wait_ms','value',6000),
  JSON_OBJECT('action','goto','url','http://ua.cn5135.com/_App/Users/Enterprise/tech/tech_Manage.aspx'),
  JSON_OBJECT('action','wait_ms','value',2000),
  JSON_OBJECT('action','extract_url','selector','a[href*="OfferDetail-"]','attr','href','wait_sec',10)
) WHERE `platform_code` = 'wuyou';
