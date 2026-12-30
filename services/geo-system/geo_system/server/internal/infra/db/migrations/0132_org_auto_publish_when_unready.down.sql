-- 回滚 0132:移除「配图未就绪是否强发」策略开关。
ALTER TABLE organizations
  DROP COLUMN auto_publish_when_unready;
