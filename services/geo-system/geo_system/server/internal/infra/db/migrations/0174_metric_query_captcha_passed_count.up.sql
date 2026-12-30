-- 记录每条 AI 测评询问中，自动识别、执行并复验通过的人机验证次数。
-- 只有执行器确认验证码连续消失后才增长；未出现验证码和处理失败均保持 0。
ALTER TABLE metric_queries
  ADD COLUMN captcha_passed_count INT UNSIGNED NOT NULL DEFAULT 0 AFTER duration_ms;
