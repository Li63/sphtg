-- 把"二维码抓取"和"登录态判定"中的硬编码提到规则层,新平台只配规则不改 Go 代码。
--
-- qr_capture 字段 schema(rule.QRCaptureConfig):
--   text_anchors    [][]string  按文本锚点定位(豆包/扫一扫专用),外层 OR,内层 AND
--   size_min        int         二维码元素最小边长(默认 80)
--   size_max        int         二维码元素最大边长(默认 420)
--   strategies      []string    抓取策略优先级链
--   svg_min_circles int         视为 SVG 二维码要求的最少 <circle> 个数(豆包配 80)
--   ancestor_lookup int         文本锚点往上溯几层找 svg/canvas(默认 6)
--
-- login_check 字段 schema(rule.LoginCheckConfig):
--   all_of    LoginCheckRule[]  全部满足才视为已登录(AND)
--   any_of    LoginCheckRule[]  任一满足即视为已登录(OR)
--   js        string            fallback JS,返回 bool
ALTER TABLE `metric_rules`
  ADD COLUMN `qr_capture` JSON NULL
    COMMENT '二维码抓取 DSL:文本锚点 + 尺寸 + 策略优先级 + SVG circle 阈值',
  ADD COLUMN `login_check` JSON NULL
    COMMENT '登录态判定 DSL:no_text/has_visible/has_text/not_on_url 组合 + JS fallback';
