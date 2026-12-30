-- AI 测评保留方式从"截图"改为"对话分享链接":
--   metric_queries.share_url   每次提问跑完抓回的平台对话分享链接;portal 用 iframe 弹窗
--                              内嵌打开 + 展示链接,客户可自行打开查看。空则前端回退展示截图。
--   metric_rules.share_config  分享抓取 DSL(分享按钮→全选→创建/复制→读链接 DOM/剪贴板);
--                              enabled=true 时取代截图,留空则继续走截图老路(向后兼容)。
ALTER TABLE `metric_queries`
  ADD COLUMN `share_url` VARCHAR(1000) NOT NULL DEFAULT ''
    COMMENT 'AI 平台对话分享链接,portal 用 iframe 弹窗内嵌打开;空则回退展示截图';

ALTER TABLE `metric_rules`
  ADD COLUMN `share_config` JSON NULL
    COMMENT '分享链接抓取 DSL:点击序列(分享→全选→创建/复制)+ 链接读取(DOM/剪贴板);enabled=true 时取代截图';
