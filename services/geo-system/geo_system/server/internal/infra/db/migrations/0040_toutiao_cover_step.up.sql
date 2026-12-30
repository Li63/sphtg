-- 0040_toutiao_cover_step.up.sql
--
-- 修今日头条「点了"预览并发布"展开封面/原创/广告/首发面板后,必须先把封面 radio
-- 选了 ("无封面" 或 "单图" + 上传封面)才能让「确认发布」按钮可点」的硬约束。
--
-- 背景:0037 的 DSL 在「预览并发布」之后直接去找「确认发布」按钮,但是头条
-- 2026-05 改版后,展开的面板默认选「单图」却没图,「确认发布」会处于 disabled,
-- 或按钮文案根本还是「预览并发布」(没切到下一步状态)。结果就是用户报告的
-- 现象 —— 文章正文已经填好,但发布点不动,封面也加不上。
--
-- 修复:在「预览并发布」点击后、「确认发布」点击前,插入两组步骤:
--   A. eval 决策 radio:有 cover_path 选「单图」,无 cover 选「无封面」
--   B. 单图路径上传封面(整组 best_effort,无 cover 时全部跳过):
--      点封面占位 → wait file_input → upload_image → 等图床 → 点「完成」
--
-- DSL 引擎依赖(0037-0039 已落):
--   - eval (自动剥 IIFE)
--   - upload_image  (path 空时 best_effort 跳过)
--   - wait / click  (都支持 best_effort)
--
-- 占位符 {{image.cover.path}} 在 substituteJS 下会被包成合法 JS 字面量
-- ("/tmp/xxx.jpg" 或 "" 空串),eval 脚本据此分流。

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
  -- 正文图片(工具栏式上传) — 与封面是两套上传通道,这里不变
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
  -- 第 1 次点「预览并发布」展开封面/原创城市/广告/首发 面板
  JSON_OBJECT('action','click','selector','button.byte-btn-primary','selector_kind','text','match_text','预览并发布'),
  JSON_OBJECT('action','wait_ms','value',3000),
  -- ─── 封面选择(本次 0040 新加)─────────────────────────────────────────
  -- A. eval 决策 radio:
  --    - {{image.cover.path}} 非空 → 选「单图」(后续 best_effort 链路会上传图)
  --    - 空 → 选「无封面」(后续封面上传链路全部 best_effort 跳过)
  --    radio label 容器选择器优先 .article-cover-radio-group,fallback .byte-radio-group
  --    + 任意 label 文本匹配。脚本是裸 function,引擎 evalScript 不会再包装。
  JSON_OBJECT('action','eval','script','function(){var coverPath={{image.cover.path}};var hasCover=coverPath&&coverPath.length>0;var target=hasCover?[''单图'',''有封面''] :[''无封面''];var roots=document.querySelectorAll(''.article-cover-radio-group, .byte-radio-group, [class*="cover-radio"], [class*="CoverRadio"]'');var pool=[];if(roots.length){for(var r=0;r<roots.length;r++){var ls=roots[r].querySelectorAll(''label'');for(var li=0;li<ls.length;li++)pool.push(ls[li]);}}if(pool.length===0)pool=Array.prototype.slice.call(document.querySelectorAll(''label''));for(var i=0;i<pool.length;i++){var txt=(pool[i].innerText||pool[i].textContent||'''').trim();for(var k=0;k<target.length;k++){if(txt===target[k]||txt.indexOf(target[k])>=0){pool[i].click();return target[k];}}}return ''none'';}'),
  JSON_OBJECT('action','wait_ms','value',1500),
  -- B. 单图路径上传封面(整组 best_effort,无 cover 时安全跳过):
  --    选完「单图」radio,头条会展示「+ 添加封面」占位卡。点它弹本地文件 modal。
  --    实测占位元素通常带「添加封面」文本,精确 selector 因版本漂移,用宽 CSS + text 匹配。
  JSON_OBJECT('action','click','selector','button,div,span,a,[class*="cover"]','selector_kind','text','match_text','添加封面','best_effort',true),
  -- 等 modal 内 file input attached;头条封面 modal 用隐藏 input[type=file]
  JSON_OBJECT('action','wait','selector','input[type="file"][accept*="image"]','timeout_sec',10,'best_effort',true),
  -- set_files 上传封面(path 为空时 best_effort 跳过)
  JSON_OBJECT('action','upload_image','selector','input[type="file"][accept*="image"]','path','{{image.cover.path}}','best_effort',true),
  -- 等图床返 CDN URL + 预览渲染(headed 实测 5~15s)
  JSON_OBJECT('action','wait_ms','value',8000),
  -- 关封面 modal:点「完成」/「确定」(文案漂移,两种都试 best_effort)
  JSON_OBJECT('action','click','selector','.byte-modal-footer button.byte-btn-primary,button.byte-btn-primary','selector_kind','text','match_text','完成','best_effort',true),
  JSON_OBJECT('action','click','selector','.byte-modal-footer button.byte-btn-primary,button.byte-btn-primary','selector_kind','text','match_text','确定','best_effort',true),
  JSON_OBJECT('action','wait_ms','value',1500),
  -- 第 2 次点击 → 真发布。选完封面/无封面后底栏按钮变成「确认发布」/「立即发布」
  -- (老版本仍是「预览并发布」),按优先级匹配多种文案。
  JSON_OBJECT('action','click','selector','button.byte-btn-primary','selector_kind','text','match_text','确认发布','best_effort',true),
  JSON_OBJECT('action','click','selector','button.byte-btn-primary','selector_kind','text','match_text','立即发布','best_effort',true),
  JSON_OBJECT('action','click','selector','button.byte-btn-primary','selector_kind','text','match_text','发布','best_effort',true),
  JSON_OBJECT('action','wait_ms','value',6000),
  -- 抓真实文章 URL:发完头条会跳「查看文章」链接出现
  JSON_OBJECT('action','extract_url','selector','a','selector_kind','text','match_text','查看文章','attr','href','wait_sec',15)
) WHERE `platform_code` = 'toutiao';
