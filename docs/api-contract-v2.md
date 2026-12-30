# 来客营销伴侣系统 · 全量 15 应用扩展接口契约 v2.0（定死禁改）

> **强制约束**：本文件为 v1 契约（`docs/api-contract-v1.md`）的增量扩展，统一沿用 v1 的信封 `{code, message, request_id, data}`、错误码（`10001~40009`）、`Authorization` / `X-Idempotency-Key` 规范、算力 `2 位小数字符串`、**人民币金额整数分 `amount_fen`** 以及北京时间 ISO 8601 格式。
> **演示账号授权升级**：开发/演示种子账号 `coffee_direct` 与 `window_oem`、以及代理 `agent_normal`、`agent_oem` 默认补全授权全部 15 个 `app_code`，确保开机即全部可点可验（同时保留零授权测试商家或可动态收回授权以验证越权拦截）。

---

## 第 0 包：上轮终审 A 类生产高危收口要求

1. **生产禁模拟退款**：`POST /api/v1/merchant/tasks/{task_id}/refund-simulate` 在 `LAIKE_ENV=prod` 时直接返回 `403`（`code=10003`），仅 `dev` / 测试环境允许。
2. **财务单任务口径对齐**：`GET /api/v1/merchant/finance/overview` 当传入 `task_id` 且未显式传 `start_date/end_date` 时，忽略默认 `range`（如 `today`）限制，汇总该任务完整周期的 `charged_points / refunded_points / net_points`；与流水表、CSV 导出 100% 一致。
3. **星期防幻觉升级**：`live_service.py` 归一化 `星期日=周日=星期天=周天` 等同义星期，如果知识库写了“周日闭店/不营业/不可预约”，模型回答“星期日可以预约”时必须识别冲突并走兜底回复、不入缓存。
4. **字幕屏只读令牌**：`POST /api/v1/device/live/pair` 额外签发只读 `overlay_token`（`scope="overlay"`），`overlay_url` 仅携带 `overlay_token`，只允许连接字幕屏 WS 观流，禁止用于提交评论或拉取写入接口。
5. **转归属代查全接口隔离**：`GET /api/v1/merchant/live/audio-clips`、`reply-library`、`GET /api/v1/merchant/matrix/publish/records`、`plans` 在新代理代查时同样按创建归属 `agent_id` 过滤，不泄露原代理历史。
6. **长任务中断超时补偿**：启动初始化与调度器定期扫描超过超时阈值仍滞留 `pending` 的矩阵任务，自动回滚标记 `failed` 并幂等全额退回预扣算力。

---

## 第 1 包：本地交易与线下私域（12 视频号团购 + 04 爆店码 + 05 NFC + 顾客端 H5）

> **核心铁律**：
> - 人民币订单/储值/分销佣金/提现走独立现金账本（`amount_fen: int`），**严禁混入算力点数表**。
> - 团购实收统计严格剔除 `cancelled` 与 `refunded` 订单。
> - 团购核销台只验团购券，预约核销台只验预约码；已退款/退款中强阻断核销；限定门店券跨店强阻断；预约改期事务内先占新时段再释放旧时段；订单退款自动冲回关联分销佣金。

### 1.1 视频号团购（`/api/v1/merchant/group-buy/...`，需授权 `group_buy`）
- `GET /overview`：今日实收（分，剔除已取消和已退款）、今日订单数、待核销数、待退款数、预约数、会员总数、最近订单列表。
- **门店/分店/核销员/大屏**：
  - `GET/POST/PUT/DELETE /stores`（字段：`id, name, is_branch, parent_store_id?, address, business_hours, phone, enabled`）
  - `GET/POST/PUT/DELETE /verifiers`（字段：`id, employee_name, phone, miniapp_member_id?, store_ids[], enabled`）
  - `GET /dashboard?store_id=`（门店经营大屏：按门店汇总订单、实收、待核销、已核销）
- **商品与分类**：
  - `GET/POST/DELETE /categories`（`id, name, sort_order`）
  - `GET/POST/PUT/DELETE /products`（`id, category_id?, title, content_desc, price_fen, original_price_fen, stock, applicable_store_ids[], usage_rules, valid_days, status(on_sale|off_sale)`）
- **团购订单与团购核销台**：
  - `GET /orders`（支持 `order_no, pay_status, refund_status, use_status, store_id`）
  - `POST /orders/{order_no}/refund`（退款：修改状态为 `refunded`，自动冲回关联分销佣金；需幂等）
  - `POST /verify/voucher`（团购核销台：请求 `{ voucher_code, store_id, verifier_name?, count?: 1 }`；校验：必须为团购券、已付款、未退款/非退款中、门店在适用范围内、有效期内、未超剩余份数；返回核销记录）
  - `GET /verify/voucher-records`（按 `order_no, store_id, start_date, end_date` 查询）
- **预约表单、预约订单、改期与预约核销台**：
  - `GET/POST/PUT/DELETE /booking-forms`（`id, service_name, store_id, available_dates[], time_slots[{slot, capacity, booked}], required_fields[]`）
  - `GET /bookings`（按 `booking_date, store_id, status` 查询）
  - `POST /bookings/{booking_no}/reschedule`（预约改期：请求 `{ new_date, new_slot }`；原子校验新时段余量、占位并释放原时段名额）
  - `POST /verify/booking`（预约核销台：请求 `{ booking_code, store_id, verifier_name? }`；只验预约码，拒绝团购券）
  - `GET /verify/booking-records`
- **会员体系**：
  - `GET/POST /members`（`id, nickname, phone, store_id, level_id, growth_value, balance_fen, points`）
  - `GET/POST/PUT /member-levels`（`id, name, required_growth, discount_rate, perks_desc`）
  - `GET/POST /recharge-packages`（`id, pay_fen, gift_fen, rules_desc, enabled`）
  - `POST /members/{id}/recharge`（会员储值写入 `balance_logs`；需幂等）
  - `GET /members/balance-logs` & `GET /members/points-logs`
- **营销活动（8 类统一或分接口管理）**：
  - `GET/POST/PUT/DELETE /campaigns`（`campaign_type`: `coupon | banner | points_item | checkin | invite | full_reduction | group_buying | flash_sale`，配合 `title, config_json, start_at, end_at, enabled`；同时提供 `GET /campaigns/records` 查签到/邀请/兑换记录）
- **分销与佣金**：
  - `GET/PUT /distribution/config`（`enabled, commission_rate_pct, settle_node(paid|verified), product_ids[]`）
  - `GET /distribution/relations`、`GET /distribution/commissions`、`GET/POST /distribution/withdrawals`（含 `apply_fen, fee_fen, actual_fen, status`）
- **团购内容与 POI 发布**：
  - `GET/POST /copywritings`（文案库）
  - `GET/POST /videos/compose`（团购视频制作：**强制校验 `middle_asset_ids` 必选**，`intro_asset_id`/`outro_asset_id` 可选，按算力计费生成任务）
  - `GET/POST /pois`（POI 挂载地址：`store_id, poi_name, category, poi_link, address`）
  - `GET/POST /publish-tasks`（团购发布任务与记录，与普通矩阵发布记录分开）
- **小程序与配置**：
  - `GET/PUT /miniapp-config`（AppID、页面路径、底部导航、接口配置，密钥脱敏）

### 1.2 视频号爆店码（`/api/v1/merchant/store-qr/...`，需授权 `store_qr`，仅说明无算力计价行）
- `GET /overview`：参与人数、领券数、核销数、收款订单数与总实收（分）。
- `GET/POST/PUT /shops`（门店与爆店码列表、入驻审核状态、扫码短链 `/c/store-qr/{qr_code}`）
- `GET/POST/PUT/DELETE /coupons`（消费满 `min_spend_fen`、立减 `discount_fen`、领取区间、有效天数）
- `GET/POST /wechat-shops`（关联微信小店）、`GET/POST /redpackets`（每日红包跳转）、`GET/POST /popups`（活动弹窗）
- `GET /orders`（商家收款订单）、`GET /participants`（参与用户记录）
- `POST /verify-discount`（收银优惠防重核验：`{ claim_code, order_amount_fen, store_id, dry_run: bool }`；`dry_run=true` 仅检查资格不扣减，`dry_run=false` 核销一次，二次提交拦截）
- `GET/PUT /channel-config`（小程序 AppID、微信服务商/门店收款商户号、短信服务商/签名/模板，密钥脱敏）

### 1.3 NFC 碰一碰（`/api/v1/merchant/nfc/...`，需授权 `nfc`）
- `GET /overview`：门店数、绑定桌牌数、分享次数、抽奖领奖数。
- `GET/POST/PUT /stores` & `GET/POST/DELETE /tags`（实体桌牌编号 `tag_code` 绑定/解绑门店、碰触地址 `/c/nfc/{tag_code}`；解绑后顾客打开旧桌牌提示已停用）
- `GET/POST/DELETE /copywritings`（分平台文案：`douyin_kuaishou | xiaohongshu | moments | dianping | checkin`，及话题库 `GET/POST /topics`）
- `GET/POST/PUT /share-items`（分享库与分享内容：标题、文案、素材、目标页、是否已使用）
- `GET/POST/PUT /tools`（门店营销工具：团购入口、访客 WiFi 配置、自定义链接、自营小程序）
- `GET/POST /prizes`（奖品库：名称、总库存、剩余库存、领取条件）& `GET/POST /lotteries`（抽奖活动与概率）
- `GET /share-records`、`GET /prize-claims` & `POST /prize-claims/{id}/verify`（奖品核销防重）

### 1.4 顾客端自适应 H5 公开接口（`/api/v1/customer/...`，免商家登录）
- `GET /group-buy/store/{merchant_id}`：浏览门店与在售套餐、预约表单、积分商品与会员信息。
- `POST /group-buy/orders`（模拟下单并支付，可选 `promoter_code` 建立分销关系，生成 `order_no` 与 `voucher_code`；需幂等）
- `GET /group-buy/orders/{order_no}` & `POST /group-buy/orders/{order_no}/refund-apply`（顾客查单、出示券码、申请售后退款）
- `POST /group-buy/bookings`（顾客选门店、服务项目与余量时段提交预约，扣减余量返回 `booking_code`）
- `POST /group-buy/points/redeem`（老客积分兑换商品，原子扣减积分与库存）
- `GET /store-qr/{qr_code}` & `POST /store-qr/{qr_code}/claim`（扫码查看门店活动/弹窗、参与领券或直接结账）
- `GET /nfc/{tag_code}` & `POST /nfc/{tag_code}/share` & `POST /nfc/{tag_code}/draw`（碰一碰打开门店页、领草稿分享记录、参加抽奖并扣减库存）

---

## 第 2 包：AI 创作全家桶（06 数字人 + 08 一键追爆 + 13 探店 + 14 短剧 + 15 详情页 + 总后台模板）

- **06 AI 数字人克隆（`/api/v1/merchant/digital-human/...`，需授权 `digital_human`）**：
  - `GET/POST/PATCH /avatars`（形象库：名称、视频素材、授权截止日 `auth_expires_at`、状态 `active|disabled`；停用或过期拦截新建任务）
  - `GET/POST/PUT /projects`（生成视频草稿与成片：任务名、形象、人声来源 `tts|existing_audio`、文案、音色、语速、音量、循环延长开关、步骤状态 `draft|voiced|rendered|decorated`）
  - `POST /projects/{id}/voice`（按次扣配音算力）& `POST /projects/{id}/render`（按秒扣人物视频合成算力）
- **08 一键追爆（`/api/v1/merchant/viral-clone/...`，需授权 `viral_clone`）**：
  - `GET/POST /accounts`（授权 IP 账号）
  - `GET/POST/PUT /studios`（IP 视频 6 步工作台持久化：`name`, `source_mode(manual|douyin_url|asset)`, `original_text`, `enhanced_text`, `ip_type`, `style_template`, `word_count`, `desensitize(bool)`, `publish_title`, `publish_topics`, `main_title`, `sub_title`, `audio_url`, `video_url`, `decoration_json`）
  - `POST /studios/{id}/extract`（提取文案）、`/enhance`（文案增强与脱敏）、`/voice`（配音）、`/render`（口播与装修合成）、`/handoff`（一键转入 `matrix` 或 `digital_human` 生成草稿）
- **13 探店 / 14 短剧带货 / 15 电商详情页（共用引擎 `/api/v1/merchant/creative/{app_code}/...`，`app_code in (shop_review, short_drama, ecom_detail)`）**：
  - `GET /templates`（每类预置 **16 个行业/商品灵感模板**，支持分类、风格与关键词筛选）
  - `POST /creations`（支持 `mode: template|free`、`template_id?`、参考图、卖点/台词/剧情、时长 `<=30s` 或图片规格；按规格扣算力入统一任务中心）
  - `GET /creations`（我的创作列表与高清预览）
- **总后台模板维护**：`GET/POST/PUT/DELETE /api/v1/admin/templates`（按 `shop_review | short_drama | ecom_detail` 维护模板）。

---

## 第 3 包：获客、CRM、朋友圈广告与商家配置（07 + 16 + 09 + 18）

- **07 CRM 系统（`/api/v1/merchant/crm/...`，需授权 `crm`，仅说明无计价行）**：
  - `GET /overview`（线索/跟进/成交漏斗与渠道归因分析，支持 `first_touch|last_touch` 去重统计）
  - `GET/POST/PUT /leads` & `POST /leads/import`（手动登记/批量导入、自动按手机号提示同商家重复线索）
  - `POST /leads/merge`（人工核对合并两条重复线索，保留全部来源）& `POST /leads/{id}/assign`（派单给属地门店销售）& `POST /leads/{id}/reclaim`（超期回收公海）
  - `POST /leads/{id}/followups`（沟通记录与下次跟进提醒）& `POST /leads/{id}/convert`（转客户 / 转已成交客户）
  - `POST /leads/{id}/opt-out`（顾客撤回营销许可，后续营销人群自动排除，保留售后查单）
- **16 地图获客（`/api/v1/merchant/map-leads/...`，需授权 `map_leads`）**：
  - `POST /search-pois`（圈选形状 `circle|rect|polygon`、地点、行业、店名；高德/腾讯真实 API 或离线模拟商圈数据）
  - `GET/POST /phone-packs`（手机号推广包：来源、许可用途、数量、自动排除拒收名单）
  - `GET/PUT /miniapp`（小程序门店/商品/首页装修预览）
  - `GET /radar`（访客雷达按日期/行为/商品统计）& `GET/POST /inquiries` & `POST /inquiries/{id}/to-crm`（主动留言一键转入 CRM）
  - `GET/POST /customer-packs`（小程序客户包）
- **09 朋友圈广告（`/api/v1/merchant/moments-ad/...`，需授权 `moments_ad`）**：
  - `GET/POST /accounts`（腾讯广告账户微信/QQ 授权）、`GET/POST /wechat-apps`（微信应用）、`GET/POST /audiences`（人群管理，自动过滤营销撤权用户）、`GET/POST /campaigns`（营销单元：目标、人群、出价方式、出价、投放时段）
  - `GET/POST /ads`（新版广告：素材、文案、落地页、预算分；超过门店单日审批阈值进入 `pending_approval` 待复核）
  - `POST /ads/{id}/approve` & `POST /ads/{id}/reject`（负责人预算复核审批）
  - `POST /ads/{id}/preview-wechat`（微信预览按算力计费，与媒体现金预算严格分离）& `GET /executions`（执行记录与曝光/点击/消耗）
- **18 商家配置（`/api/v1/merchant/settings/...`）**：
  - `GET/PUT /maps`（高德/腾讯地图浏览器端 Key 与服务端 Key 双配置，严格脱敏）
  - `GET/PUT /store-profile`（共享门店资料与允许引用的应用清单）
  - `GET/POST/PUT/DELETE /staff`（员工岗位、所属门店与操作权限：查看/制作/发布/导出/核销，撤销即生效）

---

## 第 4 包：GEO 优化系统与城市分站嵌入（10 + 11，关联 `services/geo-system/`）

- **总后台 / 贴牌代理 GEO 服务配置**：
  - `GET/PUT /api/v1/{admin|agent/oem}/geo-bridge/config`（配置外部/Docker `geo_system` 服务地址如 `http://127.0.0.1:8200`、模式 `embedded_live | builtin_demo`、共享密钥脱敏、以及商家 ↔ GEO 企业租户映射）
- **商家端 GEO & 城市分站（`/api/v1/merchant/geo/...` 与 `/api/v1/merchant/geo-city/...`）**：
  - `GET /bridge-status`：实时探测 `services/geo-system`（`:8200`）是否在线，返回嵌入地址 `/geo-embed/portal` 与城市站群地址 `/geo-embed/portal/#/station-group-publish`（及离线演示回退状态）。
  - 后端提供反向代理路由 `/geo-embed/{path:path}`（转发至已配置的 `geo-server`，自动补齐同域 Cookie/Header 避免 iframe 跨域阻塞）。
  - 同时提供完整离线可用的核心演示 CRUD（优化任务与拓展问题、企业/产品知识库、我的站点与城市分站、AI 写文章与指令库、8 平台 AI 收录查询与跨城对比报表、蜘蛛抓取/Sitemap、全景诊断、留资管理与一键同步 CRM），确保未启 Docker 时老板在本地也能完整点通 GEO 与城市分站全部界面！
