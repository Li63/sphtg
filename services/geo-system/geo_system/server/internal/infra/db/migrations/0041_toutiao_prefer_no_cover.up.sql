-- 0041_toutiao_prefer_no_cover.up.sql
--
-- 0040 给头条加了「单图」上传封面路径,但封面 modal 的 selector(file input、
-- 确认按钮)是猜的 —— 参考项目 yuanxujie-geo/worker/publishers/toutiao.py 从来没
-- 真上传过封面,一直用「无封面」radio 绕过。结果实测 2026-05-28 跑下来 DSL 27 步
-- 跑完但最终「确认发布」按钮始终 disabled(封面没真 commit 进去),三个 best_effort
-- click 点的都是 disabled 假按钮,extract_url 抓不到「查看文章」链接超时报错。
--
-- 修复策略:
--   1. eval 决策改成「优先点『无封面』label」,无视文章有没有 CoverURL — 这是
--      Python toutiao.py:1063-1088 实测验证过最稳的路径。
--   2. 后续封面上传链路保留作为 fallback(只在「无封面」label 不存在时才尝试),
--      整组 best_effort,封面 modal 没出现就全部跳过。
--   3. 三个「确认发布/立即发布/发布」按钮 click selector 加 :not([disabled]),
--      disabled 时 best_effort 跳过,不点"假按钮"。
--
-- 副作用:发到头条的文章不带封面图(头条会自动从正文里抽第一张图当封面缩略图,
-- 体感影响不大)。运营如果坚持要发带封面的头条文章,等头条封面 modal selector
-- 通过有头浏览器探查清楚后,再做 0042 切到上传路径。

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
  -- 正文图片(工具栏式上传)— 跟封面是两套通道,不变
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
  -- ─── 封面选择:优先「无封面」(最稳的发文路径) ─────────────────────────
  -- 脚本逻辑:先找「无封面」label 点掉。找不到时退到「单图」(也叫「有封面」),
  -- 后续 best_effort 上传链路尝试。返回值用 wait_text_any 之外的方式不可见,
  -- 仅供日志,DSL 引擎不读。脚本是裸 function,引擎 evalScript 不会再包装。
  JSON_OBJECT('action','eval','script','function(){var roots=document.querySelectorAll(''.article-cover-radio-group, .byte-radio-group, [class*="cover-radio"], [class*="CoverRadio"]'');var pool=[];if(roots.length){for(var r=0;r<roots.length;r++){var ls=roots[r].querySelectorAll(''label'');for(var li=0;li<ls.length;li++)pool.push(ls[li]);}}if(pool.length===0)pool=Array.prototype.slice.call(document.querySelectorAll(''label''));for(var i=0;i<pool.length;i++){var txt=(pool[i].innerText||pool[i].textContent||'''').trim();if(txt===''无封面''||txt.indexOf(''无封面'')>=0){pool[i].click();return ''no_cover'';}}for(var i=0;i<pool.length;i++){var txt=(pool[i].innerText||pool[i].textContent||'''').trim();if(txt===''单图''||txt===''有封面''||txt.indexOf(''单图'')>=0){pool[i].click();return ''single_fallback'';}}return ''none'';}'),
  JSON_OBJECT('action','wait_ms','value',1500),
  -- B. 封面上传 fallback 链路(整组 best_effort)— 仅在上面 eval 选了「单图」
  -- 路径才真正生效;选了「无封面」时,封面占位不会出现,这组步骤全跳过。
  JSON_OBJECT('action','click','selector','button,div,span,a,[class*="cover"]','selector_kind','text','match_text','添加封面','best_effort',true),
  -- 限制 file input 范围到 modal 容器内,避免选到正文工具栏上传时遗留的 input
  JSON_OBJECT('action','wait','selector','.byte-modal input[type="file"],.byte-dialog input[type="file"],[class*="modal"] input[type="file"][accept]','timeout_sec',8,'best_effort',true),
  JSON_OBJECT('action','upload_image','selector','.byte-modal input[type="file"],.byte-dialog input[type="file"],[class*="modal"] input[type="file"][accept]','path','{{image.cover.path}}','best_effort',true),
  -- 等图床返 CDN URL + 预览渲染
  JSON_OBJECT('action','wait_ms','value',8000),
  -- 关封面 modal — 多文案兜底(完成/确定/使用)
  JSON_OBJECT('action','click','selector','.byte-modal-footer button.byte-btn-primary,.byte-dialog button.byte-btn-primary','selector_kind','text','match_text','完成','best_effort',true),
  JSON_OBJECT('action','click','selector','.byte-modal-footer button.byte-btn-primary,.byte-dialog button.byte-btn-primary','selector_kind','text','match_text','确定','best_effort',true),
  JSON_OBJECT('action','click','selector','.byte-modal-footer button.byte-btn-primary,.byte-dialog button.byte-btn-primary','selector_kind','text','match_text','使用','best_effort',true),
  JSON_OBJECT('action','wait_ms','value',1500),
  -- 第 2 次点击 → 真发布。:not([disabled]) 保证只点 enabled 按钮,
  -- 三个文案候选按出现概率排序:确认发布(最常见)/立即发布/发布(老版)
  JSON_OBJECT('action','click','selector','button.byte-btn-primary:not([disabled])','selector_kind','text','match_text','确认发布','best_effort',true),
  JSON_OBJECT('action','click','selector','button.byte-btn-primary:not([disabled])','selector_kind','text','match_text','立即发布','best_effort',true),
  JSON_OBJECT('action','click','selector','button.byte-btn-primary:not([disabled])','selector_kind','text','match_text','发布','best_effort',true),
  JSON_OBJECT('action','wait_ms','value',6000),
  -- 抓真实文章 URL:发完头条会跳出「查看文章」链接;wait_for_url 兜底
  -- 等 URL 跳到 publish-success(2026-05 头条成功后会跳的页)
  JSON_OBJECT('action','wait_for_url','contains','publish-success','timeout_sec',10,'best_effort',true),
  JSON_OBJECT('action','extract_url','selector','a','selector_kind','text','match_text','查看文章','attr','href','wait_sec',15)
) WHERE `platform_code` = 'toutiao';
