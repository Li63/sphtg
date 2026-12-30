-- 0029_seed_platform_publish_rules.up.sql
--
-- 灌入 15 个内置内容平台的发布规则种子(基线)。
--
-- 数据出处:参考项目 yuanxujie-geo (worker/geo_worker/publishers/*.py) 实测验证过的
--          HOMEPAGE / EDITOR_URL / 关键 selector / 字段约束。
-- 设计参考:docs/platform-publisher-spec.md     (DSL 语法/占位符/错误码)
-- 详细解释:docs/platform-publisher-rules.md    (每个平台的取值字典与历史教训)
--
-- ┌─ 重要约定 ───────────────────────────────────────────────────────────────┐
-- │ 1) 所有平台默认 enabled=0。                                              │
-- │    参考项目 yuanxujie-geo 的 publish 流程基于 Playwright;本项目        │
-- │    browserpub 走 go-rod,DSL 支持 selector_kind=css/xpath/text/regex    │
-- │    + match_text(等价 :has-text / get_by_text),CSS 选择器可直接复用,   │
-- │    但平台 DOM 经常改版,仍需由运营到 admin "平台发布规则" 页打开有头    │
-- │    浏览器、用 F12 校验每个 step 的 selector 是否还鲜活,才能改          │
-- │    enabled=1 启用真发。                                                  │
-- │                                                                          │
-- │ 2) browser_steps 字段留空数组 JSON_ARRAY()。                             │
-- │    本基线只灌 health_check,让 platform_accounts 添加后能立刻做          │
-- │    "登录态保活"自检。真实发布 DSL 由运营按 spec 第 5/10 节               │
-- │    + rules.md 文档里给的 selector 字典 拼装并入库。                      │
-- │                                                                          │
-- │ 3) health_check.success_selector / expired_selector 默认走纯 CSS,       │
-- │    优先匹配 href / class / id / name / type 这些稳定属性;若需按        │
-- │    "退出登录"按钮文案匹配,加同名 _selector_kind=text + _match_text     │
-- │    字段即可(spec 第 7 节)。                                              │
-- │                                                                          │
-- │ 4) 幂等:INSERT ... ON DUPLICATE KEY UPDATE。重跑不报错。                │
-- │    但手工通过 admin UI 改过的 browser_steps **会被覆盖**。               │
-- │    本迁移仅为首次部署灌基线,后续维护走 publishrule.Service.Save。       │
-- └──────────────────────────────────────────────────────────────────────────┘

-- ─── 1. 百家号 ─────────────────────────────────────────────────────────────
-- 编辑器 https://baijiahao.baidu.com/builder/rc/edit?type=news
-- selector 实测:[data-testid=news-title-input] [contenteditable=true]、iframe#ueditor_0、button[data-testid=publish-btn]
-- 字段约束:标题 5-64 字、正文 ≥200 字、封面必填(jpg/png≤5MB)
INSERT INTO `platform_publish_rules`
  (`platform_code`, `platform_name`, `publish_kind`,
   `browser_steps`, `health_check`, `extract_url`,
   `allow_user_account`, `enabled`)
VALUES (
  'baijiahao', '百家号', 'browser',
  JSON_ARRAY(),
  JSON_OBJECT(
    'url','https://baijiahao.baidu.com/builder/rc/home',
    'success_selector','[data-testid="user-avatar"], img.user-avatar',
    'expired_selector','a[href*="passport.baidu.com"]',
    'banned_selector','.banned-tip, [data-testid="account-banned"]',
    'login_url','https://passport.baidu.com/'
  ),
  NULL,
  1, 0
)
ON DUPLICATE KEY UPDATE
  `platform_name`=VALUES(`platform_name`),
  `publish_kind`=VALUES(`publish_kind`),
  `browser_steps`=VALUES(`browser_steps`),
  `health_check`=VALUES(`health_check`),
  `extract_url`=VALUES(`extract_url`),
  `allow_user_account`=VALUES(`allow_user_account`),
  `enabled`=VALUES(`enabled`);

-- ─── 2. 搜狐号 ─────────────────────────────────────────────────────────────
-- 编辑器 https://mp.sohu.com/mpfe/v4/contentManagement/news/addarticle?contentStatus=1
-- 60 秒账号 publish 冷却
-- 旧 v3 路径 /mpfe/v3/main/write 已 redirect 到 v4 首页,禁用
INSERT INTO `platform_publish_rules`
  (`platform_code`, `platform_name`, `publish_kind`,
   `browser_steps`, `health_check`, `extract_url`,
   `allow_user_account`, `enabled`)
VALUES (
  'sohu', '搜狐号', 'browser',
  JSON_ARRAY(),
  JSON_OBJECT(
    'url','https://mp.sohu.com/profile?from=newhome',
    'success_selector','.user-avatar, .mp-user-info, [class*="user-name"]',
    'expired_selector','a[href*="passport.sohu.com"], .login-btn',
    'banned_selector','.account-banned',
    'login_url','https://passport.sohu.com/'
  ),
  NULL,
  1, 0
)
ON DUPLICATE KEY UPDATE
  `platform_name`=VALUES(`platform_name`),
  `publish_kind`=VALUES(`publish_kind`),
  `browser_steps`=VALUES(`browser_steps`),
  `health_check`=VALUES(`health_check`),
  `extract_url`=VALUES(`extract_url`),
  `allow_user_account`=VALUES(`allow_user_account`),
  `enabled`=VALUES(`enabled`);

-- ─── 3. 博客园 ─────────────────────────────────────────────────────────────
-- 文章编辑器 https://i.cnblogs.com/articles/edit (注:发到「文章」而非「随笔」)
-- 备用 https://i.cnblogs.com/posts/edit
INSERT INTO `platform_publish_rules`
  (`platform_code`, `platform_name`, `publish_kind`,
   `browser_steps`, `health_check`, `extract_url`,
   `allow_user_account`, `enabled`)
VALUES (
  'cnblogs', '博客园', 'browser',
  JSON_ARRAY(),
  JSON_OBJECT(
    'url','https://i.cnblogs.com/',
    'success_selector','.user-info, .account-info, [class*="user-name"]',
    'expired_selector','a[href*="account.cnblogs.com/signin"]',
    'login_url','https://account.cnblogs.com/signin'
  ),
  NULL,
  1, 0
)
ON DUPLICATE KEY UPDATE
  `platform_name`=VALUES(`platform_name`),
  `publish_kind`=VALUES(`publish_kind`),
  `browser_steps`=VALUES(`browser_steps`),
  `health_check`=VALUES(`health_check`),
  `extract_url`=VALUES(`extract_url`),
  `allow_user_account`=VALUES(`allow_user_account`),
  `enabled`=VALUES(`enabled`);

-- ─── 4. CSDN ──────────────────────────────────────────────────────────────
-- 编辑器 https://mp.csdn.net/mp_blog/creation/editor
-- 标签必填(默认 fallback: ["AI","经验分享"])、默认"原创"+"全部可见"
-- 60 秒账号 publish 冷却
INSERT INTO `platform_publish_rules`
  (`platform_code`, `platform_name`, `publish_kind`,
   `browser_steps`, `health_check`, `extract_url`,
   `allow_user_account`, `enabled`)
VALUES (
  'csdn', 'CSDN', 'browser',
  JSON_ARRAY(),
  JSON_OBJECT(
    'url','https://mp.csdn.net/',
    'success_selector','.user-name, .mp-user, [class*="avatar"]',
    'expired_selector','a[href*="passport.csdn.net"]',
    'login_url','https://passport.csdn.net/'
  ),
  NULL,
  1, 0
)
ON DUPLICATE KEY UPDATE
  `platform_name`=VALUES(`platform_name`),
  `publish_kind`=VALUES(`publish_kind`),
  `browser_steps`=VALUES(`browser_steps`),
  `health_check`=VALUES(`health_check`),
  `extract_url`=VALUES(`extract_url`),
  `allow_user_account`=VALUES(`allow_user_account`),
  `enabled`=VALUES(`enabled`);

-- ─── 5. 简书 ───────────────────────────────────────────────────────────────
-- 编辑器 https://www.jianshu.com/writer (注:不要带 #/notebooks,会 404)
-- 已发文章 URL https://www.jianshu.com/p/{shortid}
-- 必须绑手机号否则发布弹"绑定手机"占位
INSERT INTO `platform_publish_rules`
  (`platform_code`, `platform_name`, `publish_kind`,
   `browser_steps`, `health_check`, `extract_url`,
   `allow_user_account`, `enabled`)
VALUES (
  'jianshu', '简书', 'browser',
  JSON_ARRAY(),
  JSON_OBJECT(
    'url','https://www.jianshu.com/writer',
    'success_selector','.avatar, .nav-write-btn, [class*="user-avatar"]',
    'expired_selector','a[href*="/sign_in"]',
    'banned_selector','.banned-tip',
    'login_url','https://www.jianshu.com/sign_in'
  ),
  JSON_OBJECT('selector','a[href*="/p/"]','attr','href','wait_sec',15),
  1, 0
)
ON DUPLICATE KEY UPDATE
  `platform_name`=VALUES(`platform_name`),
  `publish_kind`=VALUES(`publish_kind`),
  `browser_steps`=VALUES(`browser_steps`),
  `health_check`=VALUES(`health_check`),
  `extract_url`=VALUES(`extract_url`),
  `allow_user_account`=VALUES(`allow_user_account`),
  `enabled`=VALUES(`enabled`);

-- ─── 6. 知乎 ───────────────────────────────────────────────────────────────
-- 编辑器 https://zhuanlan.zhihu.com/write
-- 关键 cookie z_c0 必须非空;正文 .public-DraftEditor-content 必须真键盘
-- 已发文章 https://zhuanlan.zhihu.com/p/<id>
INSERT INTO `platform_publish_rules`
  (`platform_code`, `platform_name`, `publish_kind`,
   `browser_steps`, `health_check`, `extract_url`,
   `allow_user_account`, `enabled`)
VALUES (
  'zhihu', '知乎', 'browser',
  JSON_ARRAY(),
  JSON_OBJECT(
    'url','https://www.zhihu.com/',
    'success_selector','.AppHeader-userInfo, .Avatar--circle, [class*="user-avatar"]',
    'expired_selector','.SignFlow, .SignContainer-switch',
    'banned_selector','.error-page',
    'login_url','https://www.zhihu.com/signin'
  ),
  JSON_OBJECT('selector','a[href*="zhuanlan.zhihu.com/p/"]','attr','href','wait_sec',15),
  1, 0
)
ON DUPLICATE KEY UPDATE
  `platform_name`=VALUES(`platform_name`),
  `publish_kind`=VALUES(`publish_kind`),
  `browser_steps`=VALUES(`browser_steps`),
  `health_check`=VALUES(`health_check`),
  `extract_url`=VALUES(`extract_url`),
  `allow_user_account`=VALUES(`allow_user_account`),
  `enabled`=VALUES(`enabled`);

-- ─── 7. 今日头条 ───────────────────────────────────────────────────────────
-- 发布 URL https://mp.toutiao.com/profile_v4/graphic/publish
-- 标题 textarea[placeholder*="文章标题"], 正文 .ProseMirror
-- 关键 cookie sessionid / sid_tt / ttwid 三者同时非空
-- 真发布需点两次:右上"预览并发布" → 预览页"确认发布"
INSERT INTO `platform_publish_rules`
  (`platform_code`, `platform_name`, `publish_kind`,
   `browser_steps`, `health_check`, `extract_url`,
   `allow_user_account`, `enabled`)
VALUES (
  'toutiao', '今日头条', 'browser',
  JSON_ARRAY(),
  JSON_OBJECT(
    'url','https://mp.toutiao.com/',
    'success_selector','.user-info, .mp-username, [class*="user-avatar"]',
    'expired_selector','.sso-login, .login-area',
    'banned_selector','.account-banned',
    'login_url','https://sso.toutiao.com/'
  ),
  JSON_OBJECT('selector','a[href*="/item/"]','attr','href','wait_sec',15),
  1, 0
)
ON DUPLICATE KEY UPDATE
  `platform_name`=VALUES(`platform_name`),
  `publish_kind`=VALUES(`publish_kind`),
  `browser_steps`=VALUES(`browser_steps`),
  `health_check`=VALUES(`health_check`),
  `extract_url`=VALUES(`extract_url`),
  `allow_user_account`=VALUES(`allow_user_account`),
  `enabled`=VALUES(`enabled`);

-- ─── 8. 微信公众号 ─────────────────────────────────────────────────────────
-- 仅扫码登录,无用户名密码 cookie。必须勾选"7 天免登录"再导 cookie
-- 关键 cookie:slave_user / slave_sid / data_bizuin
-- allow_user_account=0:仅平台公共池,发布走 admin 审核流程
INSERT INTO `platform_publish_rules`
  (`platform_code`, `platform_name`, `publish_kind`,
   `browser_steps`, `health_check`, `extract_url`,
   `allow_user_account`, `enabled`)
VALUES (
  'weixin_mp', '微信公众号', 'browser',
  JSON_ARRAY(),
  JSON_OBJECT(
    'url','https://mp.weixin.qq.com/',
    'success_selector','.weui-desktop-account__nickname, .frame_main_content_avatar',
    'expired_selector','.login__type__container, .login_box',
    'login_url','https://mp.weixin.qq.com/'
  ),
  NULL,
  0, 0
)
ON DUPLICATE KEY UPDATE
  `platform_name`=VALUES(`platform_name`),
  `publish_kind`=VALUES(`publish_kind`),
  `browser_steps`=VALUES(`browser_steps`),
  `health_check`=VALUES(`health_check`),
  `extract_url`=VALUES(`extract_url`),
  `allow_user_account`=VALUES(`allow_user_account`),
  `enabled`=VALUES(`enabled`);

-- ─── 9. 网易号 ─────────────────────────────────────────────────────────────
-- 后台首页 https://mp.163.com/
-- 编辑器(占位) https://mp.163.com/edit  — DOM selector 待 explore
-- 登录跳转 dl.reg.163.com / reg.163.com
INSERT INTO `platform_publish_rules`
  (`platform_code`, `platform_name`, `publish_kind`,
   `browser_steps`, `health_check`, `extract_url`,
   `allow_user_account`, `enabled`)
VALUES (
  'netease', '网易号', 'browser',
  JSON_ARRAY(),
  JSON_OBJECT(
    'url','https://mp.163.com/',
    'success_selector','.user-name, .userInfo, .header-user, [class*="nickname"]',
    'expired_selector','a[href*="dl.reg.163.com"], a[href*="reg.163.com"]',
    'login_url','https://dl.reg.163.com/'
  ),
  NULL,
  1, 0
)
ON DUPLICATE KEY UPDATE
  `platform_name`=VALUES(`platform_name`),
  `publish_kind`=VALUES(`publish_kind`),
  `browser_steps`=VALUES(`browser_steps`),
  `health_check`=VALUES(`health_check`),
  `extract_url`=VALUES(`extract_url`),
  `allow_user_account`=VALUES(`allow_user_account`),
  `enabled`=VALUES(`enabled`);

-- ─── 10. 微博 ──────────────────────────────────────────────────────────────
-- 首页 https://weibo.com/
-- 长文编辑器(占位) https://card.weibo.com/article/v3/editor
-- 新号 3-7 天实名+养号期:publish 任务直接 skipped,不进 publisher
INSERT INTO `platform_publish_rules`
  (`platform_code`, `platform_name`, `publish_kind`,
   `browser_steps`, `health_check`, `extract_url`,
   `allow_user_account`, `enabled`)
VALUES (
  'weibo', '微博', 'browser',
  JSON_ARRAY(),
  JSON_OBJECT(
    'url','https://weibo.com/',
    'success_selector','.gn_position, [class*="woo-avatar"], [class*="Nav_avatar"], .gn_nav_list_top',
    'expired_selector','a[href*="passport.weibo.com"], a[href*="login.sina.com.cn"]',
    'banned_selector','.account-banned',
    'login_url','https://passport.weibo.com/'
  ),
  NULL,
  1, 0
)
ON DUPLICATE KEY UPDATE
  `platform_name`=VALUES(`platform_name`),
  `publish_kind`=VALUES(`publish_kind`),
  `browser_steps`=VALUES(`browser_steps`),
  `health_check`=VALUES(`health_check`),
  `extract_url`=VALUES(`extract_url`),
  `allow_user_account`=VALUES(`allow_user_account`),
  `enabled`=VALUES(`enabled`);

-- ─── 11. B 站专栏 ─────────────────────────────────────────────────────────
-- 创作中心 https://member.bilibili.com/platform/home
-- 专栏编辑器 https://member.bilibili.com/platform/upload/text/new-article
-- captcha 类型:geetest
INSERT INTO `platform_publish_rules`
  (`platform_code`, `platform_name`, `publish_kind`,
   `browser_steps`, `health_check`, `extract_url`,
   `allow_user_account`, `enabled`)
VALUES (
  'bilibili', 'B 站专栏', 'browser',
  JSON_ARRAY(),
  JSON_OBJECT(
    'url','https://member.bilibili.com/platform/home',
    'success_selector','.user-info, .bili-avatar, [class*="header-avatar"]',
    'expired_selector','a[href*="passport.bilibili.com/login"]',
    'login_url','https://passport.bilibili.com/login'
  ),
  NULL,
  1, 0
)
ON DUPLICATE KEY UPDATE
  `platform_name`=VALUES(`platform_name`),
  `publish_kind`=VALUES(`publish_kind`),
  `browser_steps`=VALUES(`browser_steps`),
  `health_check`=VALUES(`health_check`),
  `extract_url`=VALUES(`extract_url`),
  `allow_user_account`=VALUES(`allow_user_account`),
  `enabled`=VALUES(`enabled`);

-- ─── 12. 企鹅号 ───────────────────────────────────────────────────────────
-- 创作中心 https://om.qq.com/main/index
-- 文章编辑器 https://om.qq.com/main/creation/article
-- captcha 类型:tcaptcha
INSERT INTO `platform_publish_rules`
  (`platform_code`, `platform_name`, `publish_kind`,
   `browser_steps`, `health_check`, `extract_url`,
   `allow_user_account`, `enabled`)
VALUES (
  'om_qq', '企鹅号', 'browser',
  JSON_ARRAY(),
  JSON_OBJECT(
    'url','https://om.qq.com/main/index',
    'success_selector','.user-info, .head-user, [class*="user-name"]',
    'expired_selector','a[href*="om.qq.com/login"], a[href*="xui.ptlogin2.qq.com"]',
    'login_url','https://om.qq.com/login'
  ),
  NULL,
  1, 0
)
ON DUPLICATE KEY UPDATE
  `platform_name`=VALUES(`platform_name`),
  `publish_kind`=VALUES(`publish_kind`),
  `browser_steps`=VALUES(`browser_steps`),
  `health_check`=VALUES(`health_check`),
  `extract_url`=VALUES(`extract_url`),
  `allow_user_account`=VALUES(`allow_user_account`),
  `enabled`=VALUES(`enabled`);

-- ─── 13. 商业新知 ─────────────────────────────────────────────────────────
-- 编辑器 https://{user}.shangyexinzhi.com/admin/#/addTuwen
-- {user} 是账号特有子域,必须在 platform_accounts.extra_config.user_subdomain 配置,
-- 在 browser_steps 用 {{extra.user_subdomain}} 占位引用
INSERT INTO `platform_publish_rules`
  (`platform_code`, `platform_name`, `publish_kind`,
   `browser_steps`, `health_check`, `extract_url`,
   `allow_user_account`, `enabled`)
VALUES (
  'sxz', '商业新知', 'browser',
  JSON_ARRAY(),
  JSON_OBJECT(
    'url','https://{{extra.user_subdomain}}.shangyexinzhi.com/admin/#/',
    'success_selector','.user-name, .avatar, [class*="user-avatar"]',
    'expired_selector','.login-form, input[name="password"]',
    'login_url','https://www.shangyexinzhi.com/login'
  ),
  NULL,
  1, 0
)
ON DUPLICATE KEY UPDATE
  `platform_name`=VALUES(`platform_name`),
  `publish_kind`=VALUES(`publish_kind`),
  `browser_steps`=VALUES(`browser_steps`),
  `health_check`=VALUES(`health_check`),
  `extract_url`=VALUES(`extract_url`),
  `allow_user_account`=VALUES(`allow_user_account`),
  `enabled`=VALUES(`enabled`);

-- ─── 14. 列举网 ──────────────────────────────────────────────────────────
-- 首页 https://www.lieju.com/
-- 发布入口 https://post.lieju.com/<city>/<cat>/ (108=保定 / 103=商务设计 等)
-- 关键 cookie:lieju_passport / token_secret / USR (全部非空)
-- 图片限制:最多 2 张(免费套餐;付费可升 4),单图 ≤1MB
-- ExtraConfig 必填:city_code / category_code / linkman / mobphone / dizhi
INSERT INTO `platform_publish_rules`
  (`platform_code`, `platform_name`, `publish_kind`,
   `browser_steps`, `health_check`, `extract_url`,
   `allow_user_account`, `enabled`)
VALUES (
  'lieju', '列举网', 'browser',
  JSON_ARRAY(),
  JSON_OBJECT(
    'url','https://www.lieju.com/',
    'success_selector','.user-info, a[href*="logout"], a[href*="loginout"]',
    'expired_selector','a[href*="/login"]',
    'login_url','https://www.lieju.com/login'
  ),
  NULL,
  1, 0
)
ON DUPLICATE KEY UPDATE
  `platform_name`=VALUES(`platform_name`),
  `publish_kind`=VALUES(`publish_kind`),
  `browser_steps`=VALUES(`browser_steps`),
  `health_check`=VALUES(`health_check`),
  `extract_url`=VALUES(`extract_url`),
  `allow_user_account`=VALUES(`allow_user_account`),
  `enabled`=VALUES(`enabled`);

-- ─── 15. 无忧商务网 ──────────────────────────────────────────────────────
-- 用户后台 http://ua.cn5135.com/_App/Users/Enterprise/Default.aspx
-- 发资讯 http://ua.cn5135.com/_App/Users/Enterprise/tech/tech_Add.aspx?Action=Add
-- 公开详情 http://www.cn5135.com/OfferDetail-<id>.html
-- 协议 HTTP (非 HTTPS),cookie secure=false;前置 safedog WAF
-- 关键 cookie:UsersInfo (值含 SessionID= / MemberID=)
INSERT INTO `platform_publish_rules`
  (`platform_code`, `platform_name`, `publish_kind`,
   `browser_steps`, `health_check`, `extract_url`,
   `allow_user_account`, `enabled`)
VALUES (
  'wuyou', '无忧商务网', 'browser',
  JSON_ARRAY(),
  JSON_OBJECT(
    'url','http://ua.cn5135.com/_App/Users/Enterprise/Default.aspx',
    'success_selector','a[href*="LoginOut.aspx"], a[href*="Logout.aspx"]',
    'expired_selector','form[action*="Login.aspx"], input[name*="Password"]',
    'login_url','http://ua.cn5135.com/_App/Login.aspx'
  ),
  NULL,
  1, 0
)
ON DUPLICATE KEY UPDATE
  `platform_name`=VALUES(`platform_name`),
  `publish_kind`=VALUES(`publish_kind`),
  `browser_steps`=VALUES(`browser_steps`),
  `health_check`=VALUES(`health_check`),
  `extract_url`=VALUES(`extract_url`),
  `allow_user_account`=VALUES(`allow_user_account`),
  `enabled`=VALUES(`enabled`);
