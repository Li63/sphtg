-- 0045_baijiahao_inline_images.up.sql
--
-- 让百家号正文里出现 markdown 图片 ![]() 不再被剥成空白,而是直接以 <img> 标签
-- 注入 UEditor。
--
-- 背景:0038 给 baijiahao 写的正文 eval(向 iframe#ueditor_0 注入 innerHTML)用了
-- {{content_no_images}} + JS 端 .replace(/[&<>]/g, escape) — 把 markdown 图片字面
-- syntax 完全剥掉、文本里所有 < > & 也转义,这是为"ProseMirror 不识 markdown 图片
-- 又得自己 modal 上传"那种平台准备的策略,但 UEditor 直接接 HTML 反而被坑:用户的
-- 文章配图全部丢失。
--
-- 修复:替换该 eval 的 script,改用 {{content_html}}(buildVars 已新增:markdown
-- ![alt](url) → <img src="url" alt="alt" /> 后的版本,文字原样)。JS 端按 \n+ 分段
-- 包 <p>,但**不再 escape** —— <img> 标签直接进 innerHTML,UEditor onblur 会把外链图
-- 自动转存到百度图床。文本里如出现裸 < > 字符(代码片段)会破 HTML,但 article.Content
-- 来自我们后端 + markdown 渲染器,实际生产很难出现这种内容;真要支持代码块,后续在
-- markdownImagesToHTML 上做更细致的转义。
--
-- 定位策略:用 JSON_SEARCH 找 baijiahao.browser_steps 里 script 字段含
-- "content_no_images" 的那一步,SUBSTRING_INDEX 抽 $[N] 前缀,JSON_SET 替换 .script
-- 字段为新版。不依赖固定下标。
--
-- 注意 SQL 字符串里 ' 要变 '',JS 里 \n 经过 \\n 写出来(SQL 不识 backslash escape,
-- 但 JSON 引擎会把 \\n 解为字面 \n,JS 端 substituteJS 后字符串里就是 \\n 给正则
-- /\n+/ 识别)。

UPDATE `platform_publish_rules`
SET `browser_steps` = JSON_SET(
  `browser_steps`,
  CONCAT(
    SUBSTRING_INDEX(
      JSON_UNQUOTE(JSON_SEARCH(
        `browser_steps`, 'one', '%content_no_images%', NULL, '$[*].script'
      )),
      '.', 1
    ),
    '.script'
  ),
  '(function(){var f=document.querySelector(''iframe#ueditor_0'');if(!f||!f.contentDocument)return;var b=f.contentDocument.body;var paras=({{content_html}}).split(/\\n+/).filter(function(s){return s.trim();}).map(function(s){return ''<p>''+s+''</p>'';}).join('''');b.innerHTML=paras||''<p><br></p>'';b.dispatchEvent(new Event(''input'',{bubbles:true}));})()'
)
WHERE `platform_code` = 'baijiahao'
  AND JSON_SEARCH(
    `browser_steps`, 'one', '%content_no_images%', NULL, '$[*].script'
  ) IS NOT NULL;
