# 来客营销伴侣系统（全量 15 应用 + GEO 引擎内嵌完整版）

多租户四端营销增长平台（**总后台 / 贴牌代理 / 普通代理 / 商家端** + **手机自适应顾客端 H5** + **电脑伴侣直播套件** + **安卓实景直播助手** + **GEO 优化与城市站群引擎**）。

## 项目结构

- `apps/api-server/`：Python 3.12 + FastAPI 全量后端服务（兼容 SQLite 本地零配置运行与 PostgreSQL 生产部署，含 **262 项 pytest 回归测试**）
- `apps/web-portal/`：Vue 3 + TypeScript + Vite 四端一体化工作台（总后台 5 页、代理端 5 页、商家端 15 项业务应用 + 5 项公共中心、3 个免登录手机自适应顾客端 H5、贴牌动态域名登录页）
- `services/geo-system/`：并入本仓库统一管理的自有 GEO 优化系统源码（Go 1.25 + MySQL + Redis + 3 套 Vue 3 SPA，含城市站群引擎），通过后端同域反代 `/geo-embed/*` 无缝内嵌到商家工作台，离线时自动切换聚合演示模式
- `apps/android-live-helper/`：Kotlin 原生轻量安卓实景直播助手（无障碍弹幕捕获、三模式播控状态机、WebSocket 实时答复与 `PLAYBACK_STATE` 回执）
- `apps/pc-live-extension/`：复用自既有无人直播仓库的 Chrome MV3 抖音网页弹幕扩展
- `docs/api-contract-v1.md` & `docs/api-contract-v2.md`：全量 REST + WebSocket 接口契约
- `docs/phase2-3-full-expansion-plan.md` & `双AI开发对接手册.md`：架构规划、业务红线与分工说明

## 已交付 15 项完整业务应用

1. **本地交易与私域**：实景无人直播、视频号团购（8 大功能模块 + 核销/预约/会员/分销/POI）、视频号爆店码（免算力）、NFC 碰一碰 + 手机自适应顾客端 H5（`/c/group-buy/:merchantId`、`/c/store-qr/:qrCode`、`/c/nfc/:tagCode`）
2. **AI 内容创作**：短视频矩阵（含本机 FFmpeg 混剪与排期快照）、AI 数字人克隆、一键追爆（6 步 IP 工作台）、AI 探店视频（16 模板）、AI 短剧带货（16 模板）、AI 电商详情页（16 模板）+ 总后台模板库维护
3. **获客与广告**：CRM 客户线索（免算力，含查重合并/公海/撤权保护）、地图获客（商圈圈选/访客雷达/留资转 CRM）、朋友圈广告（超 ¥1000 预算复核审批 + 微信预览独立算力）
4. **GEO 与城市站群**：GEO 优化系统、GEO 城市分站（同域反代内嵌 + 离线 8 平台收录与留资一键回流 CRM）
5. **公共中心与配置**：素材中心、任务中心、财务中心、商家配置（地图双 Key 脱敏 / 共享门店资料 / 员工分权）、帮助中心

## 一键本地启动

1. **启动来客主系统**：直接双击根目录 `start-dev.bat`（后端 `http://127.0.0.1:8000`，四端前端 `http://127.0.0.1:5173`）。
2. **（可选）一键启动真实 GEO Go+MySQL 容器引擎**：确保已打开 Docker Desktop 后双击根目录 `start-geo-docker.bat`（启动后在商家端「GEO 优化系统 / 城市分站」点击刷新即可切换为在线无缝内嵌模式；未启动时自动使用离线完整工作台）。

## 默认演示账号（开发/演示模式默认全授 15 项应用）

| 端别 | 账号 | 密码 | 说明 |
| --- | --- | --- | --- |
| 总后台 | `admin` | `Admin@123456` | 平台超级管理员（含底价、模板库、GEO 桥接配置） |
| 普通代理 | `agent_normal` | `Agent@123456` | 渠道服务商（客户/空间配额、定价试算、双流水） |
| 贴牌代理 | `agent_oem` | `Agent@123456` | 独立域名 `brand.demo.local`（「星火增长云」）、自有百炼与 GEO 桥接 |
| 直属商家 | `coffee_direct` | `Merchant@123456` | 「拾光咖啡」，15 应用全授，爆店码 `COFFEE-QR`、桌牌 `COFFEE-NFC`、团购券 `V-COFFEE-001` |
| 代理商家 | `window_oem` | `Merchant@123456` | 「静界门窗展厅」，15 应用全授，爆店码 `WINDOW-QR`、桌牌 `WINDOW-NFC`、团购券 `V-WINDOW-001` |

## 自动化验证与生产部署说明

```powershell
# 后端全量测试（262 项）
cd apps/api-server
uv run pytest -q --basetemp=.pytest_tmp

# 前端类型检查与生产构建
cd apps/web-portal
npm.cmd run build
```

> **生产部署安全要求**：生产环境首次启动必须配置 `LAIKE_ENV=prod` 与强口令 `LAIKE_BOOTSTRAP_ADMIN_PASSWORD`（系统自动禁用演示账号与模拟退款接口，并隐藏登录页一键填入入口）。
