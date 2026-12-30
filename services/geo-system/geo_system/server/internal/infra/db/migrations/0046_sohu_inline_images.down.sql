-- 0046_sohu_inline_images.down.sql
--
-- 反向:把 sohu 正文 eval script 切回 {{content_no_images}} 占位符。
-- 同 0045.down.sql 妥协:不还原 0038 的复杂 escape 版,只切占位符与简化模板。

UPDATE `platform_publish_rules`
SET `browser_steps` = JSON_SET(
  `browser_steps`,
  CONCAT(
    SUBSTRING_INDEX(
      JSON_UNQUOTE(JSON_SEARCH(
        `browser_steps`, 'one', '%content_html%', NULL, '$[*].script'
      )),
      '.', 1
    ),
    '.script'
  ),
  '(function(){var el=document.querySelector(''.ql-editor[contenteditable=true]'');if(!el)return;var q=(window.Quill&&window.Quill.find&&window.Quill.find(el))||el.__quill;var html=({{content_no_images}}).split(/\\n+/).filter(function(s){return s.trim();}).map(function(s){return ''<p>''+s+''</p>'';}).join('''');if(q&&q.clipboard&&q.clipboard.dangerouslyPasteHTML){q.setSelection(0,0);q.clipboard.dangerouslyPasteHTML(0,html);}else{el.innerHTML=html;el.classList.remove(''ql-blank'');el.dispatchEvent(new Event(''input'',{bubbles:true}));el.dispatchEvent(new Event(''change'',{bubbles:true}));}})()'
)
WHERE `platform_code` = 'sohu'
  AND JSON_SEARCH(
    `browser_steps`, 'one', '%content_html%', NULL, '$[*].script'
  ) IS NOT NULL;
