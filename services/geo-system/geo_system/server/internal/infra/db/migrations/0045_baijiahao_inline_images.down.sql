-- 0045_baijiahao_inline_images.down.sql
--
-- 反向操作:把 baijiahao 的正文 eval script 切回 {{content_no_images}} 占位符
-- (markdown 图片字面 syntax 被剥光,JS 仍走简化的段落化版本,不再做 < > & 的
-- escape — 不还原到 0038 那段最复杂的 escape 版本,见 0045.up.sql 注释里的回滚
-- 妥协说明)。回滚后再次发布时正文图会丢失,但发布流程不会因此卡死。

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
  '(function(){var f=document.querySelector(''iframe#ueditor_0'');if(!f||!f.contentDocument)return;var b=f.contentDocument.body;var paras=({{content_no_images}}).split(/\\n+/).filter(function(s){return s.trim();}).map(function(s){return ''<p>''+s+''</p>'';}).join('''');b.innerHTML=paras||''<p><br></p>'';b.dispatchEvent(new Event(''input'',{bubbles:true}));})()'
)
WHERE `platform_code` = 'baijiahao'
  AND JSON_SEARCH(
    `browser_steps`, 'one', '%content_html%', NULL, '$[*].script'
  ) IS NOT NULL;
