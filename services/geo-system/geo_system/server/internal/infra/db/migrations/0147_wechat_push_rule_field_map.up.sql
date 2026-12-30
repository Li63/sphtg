-- ============================================================================
-- 0147 · 微信公众号推送规则:按字段自定义内容(field_map)。
--
-- 在 0144 的 wechat_push_rules 上新增 field_map 列:存「模板字段 → 内容模板」的
-- JSON(如 {"first":"您的文章已生成","keyword1":"{kind}","keyword2":"{title}",
-- "keyword3":"{time}","remark":"点击查看文章详情。"});内容模板里 {var} 占位由
-- 发送时按事件实际变量替换。为空(NULL/''))时回落到代码内置默认(push.go EventMeta),
-- 保持既有行为不变 —— 配置方可在「推送规则」里改字段内容、适配任意已申请模板的字段名。
-- ============================================================================

ALTER TABLE `wechat_push_rules`
  ADD COLUMN `field_map` MEDIUMTEXT NULL
  COMMENT '模板字段内容映射JSON {fieldKey: contentTemplate(含{var}占位)};空=用内置默认'
  AFTER `template_id`;
