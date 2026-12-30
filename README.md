# 来客营销伴侣系统（一期 P0 交付版）

多租户四端营销增长平台（**总后台 / 贴牌代理 / 普通代理 / 商家端** + **电脑伴侣直播套件** + **安卓实景直播助手**）。

## 项目结构

- `apps/api-server/`：Python 3.12 + FastAPI 一期后端服务（兼容 SQLite 本地零配置运行与 PostgreSQL 生产部署，内置 142 项 pytest 回归测试）
- `apps/web-portal/`：Vue 3 + TypeScript + Vite 四端一体化工作台（总后台 4 页、代理端 5 页、商家端 8 页、贴牌动态域名登录页）
- `apps/android-live-helper/`：Kotlin 原生轻量安卓实景直播助手（无障碍弹幕捕获、三模式播控状态机、WebSocket 实时答复与 `PLAYBACK_STATE` 回执）
- `apps/pc-live-extension/`：复用自既有无人直播仓库的 Chrome MV3 抖音网页弹幕扩展
- `docs/api-contract-v1.md`：一期定死的 REST + WebSocket 接口契约
- `双AI开发对接手册.md`：团队协作分工、6 条业务红线、分期排期与验收清单

## 一键本地启动

直接双击根目录 `start-dev.bat`，或分别在终端启动：

```powershell
# 1. 启动后端（http://127.0.0.1:8000，接口文档 /docs）
cd apps/api-server
uv sync
uv run uvicorn app.main:app --host 127.0.0.1 --port 8000 --reload

# 2. 启动四端前端（http://127.0.0.1:5173）
cd apps/web-portal
npm.cmd install
npm.cmd run dev
```

## 默认演示账号

| 端别 | 账号 | 密码 | 说明 |
| --- | --- | --- | --- |
| 总后台 | `admin` | `Admin@123456` | 平台超级管理员 |
| 普通代理 | `agent_normal` | `Agent@123456` | 渠道服务商（客户/空间配额、定价试算、双流水） |
| 贴牌代理 | `agent_oem` | `Agent@123456` | 独立域名 `brand.demo.local`（「星火增长云」）、自有百炼配置 |
| 直属商家 | `coffee_direct` | `Merchant@123456` | 「拾光咖啡」，含扣 `1440.00` 退 `960.00` 净耗 `480.00` 历史对账任务 |
| 代理商家 | `window_oem` | `Merchant@123456` | 「静界门窗展厅」，预置实景直播场景、语音组、商品讲解与关键词 |

## 自动化验证与生产部署说明

```powershell
# 后端全量测试（142 项）
cd apps/api-server
uv run pytest -q --basetemp=.pytest_tmp

# 前端类型检查与生产构建
cd apps/web-portal
npm.cmd run build
```

> **生产部署安全要求**：生产环境首次启动必须配置 `LAIKE_ENV=prod` 与强口令 `LAIKE_BOOTSTRAP_ADMIN_PASSWORD`（系统会自动禁用公开演示账号并隐藏登录页一键填入入口）。
