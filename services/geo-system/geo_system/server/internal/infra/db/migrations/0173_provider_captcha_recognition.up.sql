-- LLM provider 增加「验证码识别」开关 captcha_recognition。
-- 测评/发文撞码时,用勾选了此开关的多模态模型看九宫格图判哪些匹配(见 apiprovider.SelectCaptchaLLM);
-- 仅当 multimodal=1 才有意义(应用层 Save 对非多模态强制归 0,前端也只在开了多模态后可勾)。0=否(默认)。
ALTER TABLE api_providers ADD COLUMN captcha_recognition TINYINT NOT NULL DEFAULT 0 AFTER multimodal;
