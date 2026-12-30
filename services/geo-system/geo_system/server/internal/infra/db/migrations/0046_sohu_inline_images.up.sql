-- 0046_sohu_inline_images.up.sql
--
-- 让搜狐号(sohu)正文里出现 markdown 图片 ![]() 不再被剥成空白,而是直接以
-- <img> 标签注入 Quill。
--
-- 背景:0038 给 sohu 写的正文 eval 用了 q.clipboard.dangerouslyPasteHTML 优先,
-- 失败回退 innerHTML,但 source 都是 {{content_no_images}}(markdown 图片字面被
-- 完全剥光),用户的文章配图全部丢失。
--
-- 修复:同 0045 baijiahao,JSON_SEARCH 找含 'content_no_images' 的 script 字段,
-- JSON_SET 替换为接受 {{content_html}} 的简化版。Quill 的 dangerouslyPasteHTML
-- 接受 <img src="...">,搜狐编辑器对外链图会自动转存到 sohucs.com 自家 CDN。
--
-- 简化点:不再 escape < > & — 让 <img> 标签作为真 HTML 元素进入 Quill,而不是
-- 被转义成字面文本。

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
  '(function(){var el=document.querySelector(''.ql-editor[contenteditable=true]'');if(!el)return;var q=(window.Quill&&window.Quill.find&&window.Quill.find(el))||el.__quill;var html=({{content_html}}).split(/\\n+/).filter(function(s){return s.trim();}).map(function(s){return ''<p>''+s+''</p>'';}).join('''');if(q&&q.clipboard&&q.clipboard.dangerouslyPasteHTML){q.setSelection(0,0);q.clipboard.dangerouslyPasteHTML(0,html);}else{el.innerHTML=html;el.classList.remove(''ql-blank'');el.dispatchEvent(new Event(''input'',{bubbles:true}));el.dispatchEvent(new Event(''change'',{bubbles:true}));}})()'
)
WHERE `platform_code` = 'sohu'
  AND JSON_SEARCH(
    `browser_steps`, 'one', '%content_no_images%', NULL, '$[*].script'
  ) IS NOT NULL;
