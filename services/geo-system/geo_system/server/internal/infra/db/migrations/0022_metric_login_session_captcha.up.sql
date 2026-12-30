-- 给扫码登录会话加"人机验证交互"阶段字段。
--
-- 业务流(对比 0018 之前的"二维码→自动判定→cookies"):
--   1. qr_scan      原扫码阶段(0018 已有 debug_screenshot 走截图轮询路径)
--   2. probing      扫码成功后,worker 用同一 page 发一条探针消息触发风控
--   3. captcha_pending  探针检测到 captcha → worker 阻塞,前端走 WS 远程操控 chromium
--   4. finalizing   captcha 通过(自动检测 or 客户点"已完成") → 全量保存 cookies+storage
--
-- 字段语义:
--   phase            主状态机当前阶段;前端按这个字段切视图(二维码/spinner/远程浏览器)
--   captcha_solved   1=客户在前端点了"我已通过验证"按钮 → worker 跳过自动检测直接 finalize
--                    跟 manual_confirm(0018)的语义对应,但作用在 Phase 3 而非 Phase 1
--   probe_question   worker 实际发送的探针问题文本(从 rule 配置或 default 取),
--                    主要用于诊断:出问题时能从 DB 看到当时发的是哪句话
ALTER TABLE `metric_login_sessions`
  ADD COLUMN `phase` VARCHAR(32) NOT NULL DEFAULT 'qr_scan'
    COMMENT '会话主阶段:qr_scan|probing|captcha_pending|finalizing',
  ADD COLUMN `captcha_solved` TINYINT(1) NOT NULL DEFAULT 0
    COMMENT '客户是否手动确认通过人机验证(1=worker 跳过自动检测直接收尾)',
  ADD COLUMN `probe_question` VARCHAR(200) NOT NULL DEFAULT ''
    COMMENT 'Phase 2 探针消息内容(诊断用)';
