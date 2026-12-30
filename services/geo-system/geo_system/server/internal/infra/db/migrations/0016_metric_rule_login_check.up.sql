-- 0016: metric_rules 加 logged_in_check_js + login_prepare_steps
--
-- 背景:
--   豆包的扫码登录流程不同于 DeepSeek:不是访问独立的 /sign_in 页,而是访问
--   /chat 主页 → 点右上"登录"按钮 → 弹 modal 含 SVG 二维码。登录成功后
--   modal 关闭、textarea 渲染。
--
--   纯 LoggedInSelectors=[textarea] 判定会误报:豆包未登录时也有 textarea
--   (placeholder 是"请登录后再开始对话")。需要同时检查"页面右上有没有
--   '登录' 按钮"。
--
-- 这两个新字段允许平台规则配置:
--   - login_prepare_steps:打开 LoginURL 后、开始截二维码前要做的动作。
--     豆包用来"点击右上登录按钮触发 modal"。
--   - logged_in_check_js:可选的 JS 表达式,返回 bool 判定登录态。
--     豆包用 sale/client 同款逻辑:无"登录"按钮 + 有可视 textarea = 登录成功。

ALTER TABLE `metric_rules`
  ADD COLUMN `logged_in_check_js` TEXT NULL
    COMMENT '可选 JS,返回 bool 判定登录态,优先于 logged_in_selectors',
  ADD COLUMN `login_prepare_steps` JSON NULL
    COMMENT '可选,打开登录页后开始截二维码前的动作(如点登录按钮触发弹窗)';
