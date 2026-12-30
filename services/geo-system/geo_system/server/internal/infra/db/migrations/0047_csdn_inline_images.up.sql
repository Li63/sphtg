-- 0047_csdn_inline_images.up.sql
--
-- 让 CSDN 正文里出现 markdown 图片 ![]() 不再被剥成空白,而是直接以 <img> 标签
-- 通过 CKEDITOR.setData 注入 CKEditor 4。
--
-- 背景:0039 给 csdn 写的正文 eval 用了 CKEDITOR.setData(html) + iframe innerHTML
-- 兜底,但 source 都是 {{content_no_images}}(markdown 图片字面被完全剥光),
-- 用户的文章配图全部丢失。CSDN 不强制把外链图转存,文章渲染时拉外链,有反盗链
-- 风险(图床方校验 Referer 含 csdn.net) — 但**外链图直接显示** > **图片完全
-- 丢失**,这一轮先把图带上,反盗链问题后续在 article 生成时把图 normalize 到
-- 友好图床(P3 范围,本轮不做)。
--
-- 修复:JSON_SEARCH 找含 'content_no_images' 的 script 字段,JSON_SET 替换为
-- 接受 {{content_html}} 的简化版。CKEditor.setData 接受 HTML 片段。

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
  '(function(){var html=({{content_html}}).split(/\\n+/).filter(function(s){return s.trim();}).map(function(s){return ''<p>''+s+''</p>'';}).join('''')||''<p><br></p>'';if(window.CKEDITOR&&window.CKEDITOR.instances){var k=Object.keys(window.CKEDITOR.instances);if(k.length){window.CKEDITOR.instances[k[0]].setData(html);return;}}var f=document.querySelector(''iframe.cke_wysiwyg_frame'');if(f&&f.contentDocument){var b=f.contentDocument.querySelector(''body.cke_editable'')||f.contentDocument.body;b.innerHTML=html;b.dispatchEvent(new Event(''input'',{bubbles:true}));b.dispatchEvent(new Event(''change'',{bubbles:true}));}})()'
)
WHERE `platform_code` = 'csdn'
  AND JSON_SEARCH(
    `browser_steps`, 'one', '%content_no_images%', NULL, '$[*].script'
  ) IS NOT NULL;
