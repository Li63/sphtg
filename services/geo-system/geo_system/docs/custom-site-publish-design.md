# 铺矩阵 · 「自定义站点」发布通道设计稿

> 状态:**P1 已实现**(2026-07-11 同日拍板并落地;编译/单测通过,未部署)。拍板结论见 §6,实现落点见 §8。
> 日期:2026-07-11

## 1. 需求与定位

客户(企业租户)在「04 铺矩阵」下新增一类发布目标:**自定义站点**——客户自己拥有/控制的网站(自建官网、独立博客、行业站、站群节点等)。客户填一次接入配置,之后文章可以像发自媒体账号一样一键/自动发布过去。

与现有两类渠道的关系:

| 渠道 | 目标 | 通道 | 计费/审核 |
|---|---|---|---|
| 媒体广场 | 外部付费媒体 | meiti 供应商 API 直发 | 扣费,模板审核后放行 |
| 自媒体账号 | 平台自有账号(百家号/知乎…) | 浏览器自动化(Playwright) | 免费免审 |
| **自定义站点(新)** | **客户自己的网站** | **HTTP 直发(无浏览器)** | 建议:免费免审(同自媒体语义,待拍板) |

技术上完全走 HTTP 直发,不占浏览器/代理 IP 资源,参考 meiti 的"独立对账循环认领 publish_records"模式,而非浏览器发布器注册表。

## 2. 接入类型(核心分叉)

客户的"某个网站"形态不一,一种协议吃不下。建议按覆盖面分三种接入类型,配置时先选类型再填对应参数:

### A. WordPress 直连(推荐 P1)
覆盖面最大的现成 CMS,官方 REST API 标准化,客户**零开发**。
- 认证用 WP 5.6+ 自带的「应用密码」(Application Password),不是登录密码,可随时吊销。
- 能力完整:发文、传图到媒体库、设分类/标签、草稿或直发。

### B. 通用 HTTP 推送 / Webhook(推荐 P1)
万能兜底:我们定协议,客户站点(自研站/任意 CMS)写一个接收端点。
- 我们 POST 标准 JSON(见 §4),HMAC-SHA256 签名防伪造;
- 客户返回 200 + `{"url": "https://.../article/123"}`,系统记录回链;
- 提供协议文档 + PHP/Go/Node 三份接收端示例代码(几十行),降低接入门槛。

### C. Metaweblog XML-RPC(P2 观望)
zblog、typecho 及一批老 CMS 原生支持的老牌博客协议,国内站长生态存量大。
- 实现成本低(一个 XML-RPC client),但协议能力弱(无封面概念、分类支持参差);
- 建议等前两类跑通、确有客户提出再上。

### D. PbootCMS / EyouCMS 官方接入插件(2026-07-12 P1 落地)
两个 CMS 官方 API 均为只读、无「写入文章」端点,业界通行做法是「免登录发布接口文件」。我方把该接口做成官方插件,客户体验对齐 WP 的零开发:
- 流程:新建站点(类型 pbootcms/eyoucms)→ 随机生成通信密钥并保存 → 下载插件(密钥已注入)→ 上传网站根目录(与 index.php 同级,文件名 geo-connector.php)→ 测试连接拉栏目 → 编辑选定「默认栏目」→ 发测试稿。
- 传输层 100% 复用 B 的 webhook 协议(HMAC-SHA256 + 时间窗 ±300s);差异仅:ping 响应回带 `cms/version/categories/limits`(栏目下拉与插件身份核对用),发文必带 `category`(Pboot=栏目 scode,Eyou=栏目 typeid)。
- 插件直连 CMS 数据库入库,动态列白名单兼容小版本差异,自建 `{prefix}geo_pushlog` 幂等表,base64 图片落盘走魔数白名单(密钥泄露也传不上可执行文件)。细节见 §9。

> 织梦 dedecms / 帝国 CMS 无标准开放 API,市面做法是装第三方接口插件——不建议我们逐一适配,统一引导客户走 B(通用推送)。

## 3. 参数清单(研讨核心)

### 3.1 通用参数(所有类型都填)

| 参数 | 必填 | 说明 |
|---|---|---|
| 站点名称 | ✔ | 展示用备注,如「公司官网」「行业博客A」 |
| 站点首页 URL | ✔ | 展示 + 归属识别;也用于回链校验(发布回执 URL 应同域) |
| 接入类型 | ✔ | wordpress / webhook / metaweblog |
| 发布状态 | ✔ | 直接发布 / 存草稿(客户想在自己后台再把一道关就选草稿) |
| 图片处理 | ✔ | ①上传到对方站(推荐,WP=媒体库,webhook=base64 内联字段) ②保留我方外链(省空间但依赖我方图床可用性) |
| 每日发布上限 | 可选 | 默认不限;防自动任务把客户小站刷爆(对齐自媒体每日上限的既有能力) |
| 启用开关 | ✔ | 暂停接入不删配置 |

### 3.2 WordPress 专属

| 参数 | 必填 | 说明 |
|---|---|---|
| 站点地址 | ✔ | 如 `https://blog.example.com`,系统自动拼 `/wp-json/wp/v2/...` |
| 用户名 | ✔ | WP 后台用户名 |
| 应用密码 | ✔ | WP 后台「用户→应用密码」生成;加密存储 |
| 默认分类 | 可选 | 「测试连接」成功后拉取远端分类列表下拉选择;不选=对方默认分类 |
| 默认标签 | 可选 | 逗号分隔,随文提交 |

### 3.3 Webhook(通用 HTTP)专属

| 参数 | 必填 | 说明 |
|---|---|---|
| 接收地址 URL | ✔ | 客户站点的接收端点,建议 https |
| 签名密钥 Secret | ✔ | 双方共享;我方按 §4 签名,客户校验后才入库 |
| 内容格式 | ✔ | HTML(默认)/ Markdown,按客户站渲染能力选 |
| 自定义请求头 | 可选 | K-V 若干,应对客户网关额外要求(如固定 token) |
| 超时秒数 | 可选 | 默认 15s,上限 60s |

### 3.4 Metaweblog 专属(P2)

| 参数 | 必填 | 说明 |
|---|---|---|
| XML-RPC 端点 | ✔ | 如 `https://blog.example.com/xmlrpc.php` |
| 用户名 / 密码 | ✔ | 协议只支持明文口令,加密存储并提示客户建专用账号 |
| 分类名 | 可选 | 字符串,协议按名匹配 |

### 3.5 「测试连接」(每种类型都必须有)

保存前一键验证:WP=调 `/users/me` 验证凭据+拉分类;webhook=发一条 `type=ping` 探活(客户端点须原样回 200);metaweblog=`blogger.getUsersBlogs`。失败给**确切报错**(DNS 不通/证书无效/401 凭据错/签名不一致…),对齐"发文失败给确切提示"的既有原则。另提供「发一篇测试稿」按钮做端到端验证。

## 4. Webhook 协议草案(我方 → 客户站点)

```
POST {接收地址}
Content-Type: application/json
X-Geo-Timestamp: 1783142400          ← Unix 秒
X-Geo-Signature: hex(HMAC-SHA256(secret, timestamp + "." + rawBody))

{
  "type": "article.publish",          // 或 "ping"(测试连接)
  "article": {
    "title": "...",
    "content_html": "...",            // 按配置二选一给 html 或 markdown
    "content_md": "",
    "summary": "...",
    "cover": { "mode": "url|base64", "url": "...", "data": "..." },
    "images": [ { "placeholder_url": "...", "mode": "url|base64", "data": "..." } ],
    "keywords": ["...", "..."],
    "category": "...",
    "publish_status": "publish|draft",
    "source_id": "art-12345"          // 我方文章 id,客户端可做幂等去重
  }
}
```

**响应约定**:`200 + {"ok":true, "url":"https://.../post/1", "id":"1"}` → 我方记 published_url/platform_post_id;非 2xx 或超时 → 失败落 error_message,退避重试(建议 3 次:1min/10min/1h),重试带同一 `source_id`,客户端按其幂等。

## 5. 系统落点(实现时的改动面)

1. **平台清单加分类维度**:`selfmedia/spec.go` 的 `Spec` 增加 `Category` 字段(现有 14 平台=`selfmedia`,新增=`custom_site`);新 platform_code = `customsite`。前端账号管理页按分类分组展示(现在是扁平表)。
2. **站点配置独立表** `custom_site_configs`(一行=一个站点):结构化字段 + 凭据密文列(对齐提示词正文加密的 AES/AAD 做法),**不**塞进 selfmedia_accounts 的 cookie 形态。
3. **发布通道走 meiti 模式**:发布仍写 `publish_records`(platform_code='customsite',account_id 借位存站点配置 id),由独立对账循环认领执行 HTTP 直发——不进浏览器队列,天然并发安全、可重试。前端「发布记录」页零改动即可见。
4. **三个发布入口挂渠道**:手动发布弹窗 / 批量发布 / 自动任务模板「发布方式」新增"自定义站点"复选 + 站点多选。
5. **SSRF 硬防护(红线)**:服务器对客户填的 URL 发起外呼,必须:仅 http/https、解析后 IP 禁内网/环回/链路本地段(127.x、10.x、172.16-31.x、192.168.x、169.254.x)、禁指向我方平台域名;重定向同规则复检。
6. **开关层级**:是否像 `selfmedia_enabled` 一样做「超管→代理→企业」三级开关,待拍板(建议做,白标产品惯例)。

## 6. 决策点(2026-07-11 已全部拍板)

1. **P1 范围**:✅ WordPress + 通用 Webhook 双发;Metaweblog 仍观望不做。
2. **计费/审核**:✅ 免费、免审核(对齐自媒体账号语义,publish_records 走 auto_approved,不计费)。
3. **开关层级**:✅ 做,对齐 selfmedia_enabled 的三级开关形态。
4. **站点数量上限**:✅ 做默认上限,上线可调(存企业级字段,运营侧可改,不硬编码)。
5. **自动任务集成**:✅ P1 直接接进自动任务模板「发布方式」。

## 7. 实现修正(动工前的架构复核)

- **不动 selfmedia 平台清单(spec.go)**:若把 customsite 塞进 Spec 并被 `AllCodes()` 纳入,selfmedia 浏览器对账循环会误认领 customsite 记录并走浏览器路由。正确做法=照 meiti 先例:独立 `platform_code='customsite'` + 独立 domain(internal/domain/customsite)+ 独立对账循环,selfmedia 零侵入。「分类」是前端信息架构概念:铺矩阵下独立菜单页,不需要 Spec 真加 Category 字段。
- **重试持久化**:publish_records 不加列,退避状态放 `Extra` JSON(`{attempts, next_retry_at}`),对账循环只认领 `next_retry_at<=now` 的 pending,3 次后置 failed。
- **account_id 借位**:publish_records.account_id 存 custom_site_configs.id(与 selfmedia 存账号 id 同构),站点删除用软删保住历史记录可读。

## 8. P1 实现落点(2026-07-11 落地,供二开索引)

- **迁移 0169**:custom_site_configs 表 + organizations 三列(custom_site_enabled / custom_site_limit 默认10 / custom_site_agent_enabled)+ automation_templates.custom_sites JSON。
- **后端域 `internal/domain/customsite/`**:service(CRUD/上限/Dispatch 幂等+日限/记录列表/重试)、ssrf(ValidateOutboundURL + safeDialContext 双防线,单测覆盖)、content(图片 link 绝对化 / upload 走 browserkit 反解+下载)、wordpress(REST 直连:users/me、categories、tags term_exists、media 上传、posts)、webhook(HMAC-SHA256 签名协议+ping,单测覆盖)、publisher(permanent/retryable 错误分类,base64 体积护栏 5MB/20MB;**配图门禁**:正文含 inline:// 占位符=插图仍在异步生成,30min 内等待型重挂 error_code=waiting_images 不吃重试次数,超时剥占位符照发,绝不把半成品发到客户站)、testconn(测试连接/发测试稿,WP 强制 draft)、reconciler(30s 认领 CAS 抢占,退避 1min/10min/1h×3 持久化在 Extra,success 必翻文章状态)。
- **接线**:automationexec.dispatchCustomSitesIfConfigured(Run 5.4)/ batchpublish.Config.CustomSites+dispatchCustomsite(免费通道收口 freeChannelNotes)/ handlers/customsite.go(portal 10 端点,gate 按 custom_site_enabled)/ 三级开关(tenant setters + admin orgs/agents 端点 + agent customers 端点 + node fed.Account 下发 custom_site_agent_enabled fail-closed)/ PortalMe 下发 enabled+limit。
- **前端**:portal(CustomSitesView 管理页两 tab / CustomSiteSelect / CustomSitePublishModal / 发布页渠道三+记录卡 / 批量+自动任务模板渠道复选 / 菜单+路由按开关显隐)、admin(OrgsView 开关+上限、AgentsView 能力位列)、agent(CustomerDetailView 开关)。
- **刻意未做(P2 候选)**:Metaweblog XML-RPC;webhook 字段映射模板;ArticleDetailView/ArticlesListView 的手动入口(现在发布走专用发布页);发布记录进自动任务「产物」弹窗渠道明细。

## 9. PbootCMS / EyouCMS 接入插件落点(2026-07-12 落地,供二开索引)

- **迁移 0171**:custom_site_configs 加 `cms_category_id`(Pboot=scode / Eyou=typeid,统一存字符串,空=未选)与 `cms_category_name`(回显冗余)两列;插件地址/密钥复用 wh_url / wh_secret_cipher。
- **后端 customsite 域**:service(TypePbootCMS/TypeEyouCMS + `IsCMSPlugin()`;校验=插件地址必填+SSRF 校验、新建必须给密钥、格式恒 html、headers 清空、**超时恒 [30,60](前端不暴露该字段,表单默认 15 会原样传上来,下限按 30 抬)**;Dispatch 对未选栏目的 CMS 站点先拦截给指引)、webhook(whArticle.Category;whResponse 扩 cms/version/categories/limits;Ping 签名改返回 `*whResponse`)、publisher(CMS 与 webhook 同走 publishWebhook,注入 site.CMSCategoryID + 无栏目永久错误兜底)、testconn(CMS 分支:ping 拉栏目、**插件身份核对**(装 Pboot 插件却选 Eyou 类型测试期点破)、PHP post_max_size 提示;测试稿强制 draft → Pboot `status=0` 隐藏 / Eyou `arcrank=-1` 待审,不见前台)、plugin.go(go:embed plugins/*.php;下载时注入密钥,PHP 单引号转义 `\` 与 `'`)。
- **端点**:GET `/portal/customsite/sites/:id/plugin` 下载插件(登录 + 站点归属校验,密钥绝不落无鉴权 URL)。
- **plugins/pbootcms.php**:读 config/database.php(官方结构=外层 `database` 键 + type/host/user/passwd/port/dbname;mysqli/sqlite 双方言,SQLite 用 pdo_sqlite,默认安装就是 SQLite);表前缀探测(ay_ 缺省,否则按 `%content_sort` 尾缀扫描);入库 `{prefix}content` 动态列白名单(title/content/scode 三必需,其余缺列跳过;**subscode/titlecolor/subtitle/filename/outlink/pics/enclosure 七列官方建表 NOT NULL 无默认,必须显式给空串,否则 SQLite 与 MySQL 严格模式下 INSERT 必失败**);栏目=content_sort LEFT JOIN model(**单页/列表之分在 ay_model.type:1=单页 2=列表**,经 mcode 关联;外链栏目 outlink 非空排除),发文前 geo_assert_listable 再拒一次单页/外链;**MySQL 方言按列真实 varchar 长度前置校验**(官方默认 title 50 / content 10000 字符,超长给确切错误而非静默截断;SQLite 是 TEXT 不受限);图片落盘 `static/upload/image/Ymd/`;回链用官方兼容模式 `index.php?p=/{filename|scode}/{id}.html`(不依赖伪静态/PATH_INFO)。
- **plugins/eyoucms.php**:读 application/database.php(TP5 键名 hostname/username/password/hostport/**prefix 取真实配置值**);连接与建表同 utf8(3 字节),入库前剥 4 字节字符防整条失败;双表写入 ey_archives(channel=1,admin_id=1)+ ey_article_content(存在 content_ey_m 则同写),**MyISAM 无事务 → 内容表失败手工删主表回滚**;栏目=arctype(channeltype=1,排单页外链);total_arc 顺手 +1;seo_pseudo=3(纯静态)时不回假链接。
- **两插件共同**:HMAC-SHA256(hex(ts.body))+ ±300s 时间窗 + `hash_equals`;非法访问一律裸 404;`{prefix}geo_pushlog` 幂等表按 source_id 去重(重试恒同值);base64 图片魔数白名单(jpg/png/gif/webp)+ 服务端随机文件名,单图 10MB / 请求体 64MB 护栏;PHP 5.6+ 语法。
- **前端**:customSites.ts(`isCmsType`/`downloadPlugin`/TestResult.cms_categories)、CustomSitesView(类型四选一;CMS 表单=插件地址+密钥「随机生成」(crypto.getRandomValues 32B hex)+默认栏目下拉;栏目列表由「测试连接」拉回并以 catsSiteId 绑站点,编辑同站保留换站清空;接入四步指引+「下载接入插件」按钮(未保存禁用);列表类型徽签 cyan/gold + 未选栏目黄字提醒)、CustomSiteSelect / CustomSitePublishModal 徽签文案补全。
