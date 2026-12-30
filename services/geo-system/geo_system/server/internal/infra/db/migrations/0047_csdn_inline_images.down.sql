-- 0047_csdn_inline_images.down.sql
--
-- 反向:把 csdn 正文 eval script 切回 {{content_no_images}} 占位符。
-- 同 0045/0046 妥协,只切占位符与简化模板,不还原 0039 复杂 escape 版。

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
  '(function(){var html=({{content_no_images}}).split(/\\n+/).filter(function(s){return s.trim();}).map(function(s){return ''<p>''+s+''</p>'';}).join('''')||''<p><br></p>'';if(window.CKEDITOR&&window.CKEDITOR.instances){var k=Object.keys(window.CKEDITOR.instances);if(k.length){window.CKEDITOR.instances[k[0]].setData(html);return;}}var f=document.querySelector(''iframe.cke_wysiwyg_frame'');if(f&&f.contentDocument){var b=f.contentDocument.querySelector(''body.cke_editable'')||f.contentDocument.body;b.innerHTML=html;b.dispatchEvent(new Event(''input'',{bubbles:true}));b.dispatchEvent(new Event(''change'',{bubbles:true}));}})()'
)
WHERE `platform_code` = 'csdn'
  AND JSON_SEARCH(
    `browser_steps`, 'one', '%content_html%', NULL, '$[*].script'
  ) IS NOT NULL;
