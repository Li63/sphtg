-- 0037_update_toutiao_browser_steps.down.sql
--
-- 回滚:把 toutiao 的 browser_steps 还原到 0031 写入的「参考翻译版」。
--
-- ⚠️ 与 0031.down 同样的告警:如果运营在 0037 之后又通过 admin 平台规则页
--    改过头条 DSL,这条回滚也会把那些手工修改一并覆盖。回滚前应到 admin
--    另存 JSON 备份。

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
