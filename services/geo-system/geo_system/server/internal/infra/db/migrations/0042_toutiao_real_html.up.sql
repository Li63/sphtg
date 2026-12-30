-- 0042_toutiao_real_html.up.sql
--
-- 用户 2026-05-28 提供的头条发布页真实 HTML(E:\yxj_geo\今日头条.txt 810KB)显示:
--   1. 编辑器右侧表单(.form-wrap)里所有发布设置项一直可见(不再需要先点
--      「预览并发布」展开):封面 radio / 投放广告 / 声明首发 / 合集 / 作品声明 等
--   2. 封面 radio 默认选中的是「单图」(value=2, byte-radio-inner.checked),
--      下面有「+ 添加封面」占位 div.article-cover-add — 这个 div **没有任何文本**
--      (仅 SVG icon),0040/0041 的 match_text="添加封面" 100% 找不到元素
--   3. 发布按钮 footer 里只有 3 个 button:「预览」「定时发布」「预览并发布」
--      其中「预览并发布」是 `button.byte-btn-primary.publish-btn.publish-btn-last`
--      含 `<span>预览并发布</span>` — **没有「确认发布」/「立即发布」**这两个文案,
--      0040/0041 的多文案兜底 click 全部跳过
--   4. 点「预览并发布」直接进发布流程,不再有"展开面板 → 选项 → 确认发布"二段式
--
-- 修复策略:把 DSL 大幅精简,删除所有冗余步骤:
--   - 删 click「添加封面」占位(文本不存在)
--   - 删 wait file_input + upload_image + click「完成/确定/使用」(modal 不存在)
--   - 删 click「确认发布/立即发布/发布」(只有「预览并发布」一个)
--   - 删 eval 决策「单图/无封面」二选(改成无脑选「无封面」)
--   - 删 wait_for_url "publish-success"(等观察实际跳转再加)
--
-- 真实流程(精简版):
--   1) goto publish 页
--   2) 等标题 + ProseMirror ready
--   3) fill 标题 + fill 正文(content_no_images)
--   4) upload_image_into_editor(正文图,best_effort)
--   5) wait 草稿已保存
--   6) eval 选「无封面」radio (article-cover-radio-group label 含「无封面」文本)
--   7) click「预览并发布」(publish-btn-last)
--   8) wait 跳转 + extract_url
--
-- 不带封面图(头条用正文第一张图自动当推荐缩略图),与 Python toutiao.py:1063 选
-- 「无封面」绕过的策略一致。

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
  -- 正文工具栏图片上传(已在 0037 验证可用,保留)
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
  -- 等草稿自动保存 idle 信号(文案可能漂移)
  JSON_OBJECT('action','wait_text_any',
    'match_texts',JSON_ARRAY('草稿已保存','已保存','保存成功','草稿将自动保存'),
    'timeout_sec',30,
    'best_effort',true
  ),
  -- 选「无封面」radio:HTML 结构是
  --   <div class="article-cover-radio-group">
  --     <label class="byte-radio">
  --       <input type="radio" value="1">
  --       <span><span class="byte-radio-inner-text">无封面</span></span>
  --     </label>
  --   </div>
  -- 直接 click input[value="1"] 在 Vue 受控组件下不一定触发 onChange,
  -- 通过遍历 label.byte-radio 找文本含「无封面」的 label 点击最稳。
  -- 脚本是裸 function,引擎 evalScript 不会再二次包装。
  JSON_OBJECT('action','eval','script','function(){var labels=document.querySelectorAll(''.article-cover-radio-group label.byte-radio'');for(var i=0;i<labels.length;i++){var txt=(labels[i].innerText||labels[i].textContent||'''').trim();if(txt.indexOf(''无封面'')>=0){labels[i].click();return ''no_cover_clicked'';}}return ''no_label_found'';}'),
  JSON_OBJECT('action','wait_ms','value',1500),
  -- 点「预览并发布」直接发布。selector 用 publish-btn-last 唯一标识,
  -- text 兜底确保不点错(footer 里另外 2 个 byte-btn-default 不带 last class).
  JSON_OBJECT('action','wait','selector','button.publish-btn-last','selector_kind','text','match_text','预览并发布','timeout_sec',10,'best_effort',true),
  JSON_OBJECT('action','click','selector','button.publish-btn-last','selector_kind','text','match_text','预览并发布'),
  JSON_OBJECT('action','wait_ms','value',5000),
  -- 点完「预览并发布」头条可能弹「确认发布」modal(老版本)或直接跳详情页(新版本),
  -- 两种都 best_effort 兼容
  JSON_OBJECT('action','click','selector','button.byte-btn-primary:not([disabled])','selector_kind','text','match_text','确认发布','best_effort',true),
  JSON_OBJECT('action','wait_ms','value',5000),
  -- 抓真实文章 URL — 多路径兜底:
  --   1) URL 含 /publish-success(2026-05 跳转目标)
  --   2) URL 含 /profile_v4/graphic/articles(列表页,审核中)
  --   3) DOM 出现「查看文章」a 链接(中转成功页)
  JSON_OBJECT('action','wait_for_url','contains','publish-success','timeout_sec',15,'best_effort',true),
  JSON_OBJECT('action','wait_for_url','contains','profile_v4/graphic/articles','timeout_sec',5,'best_effort',true),
  JSON_OBJECT('action','wait_text_any','match_texts',JSON_ARRAY('查看文章','发布成功','提交成功','审核中','已发布'),'timeout_sec',10,'best_effort',true),
  JSON_OBJECT('action','extract_url','selector','a','selector_kind','text','match_text','查看文章','attr','href','wait_sec',10)
) WHERE `platform_code` = 'toutiao';
