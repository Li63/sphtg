# 元序界 GEO · geo_system

> Generative Engine Optimization 平台 — 全 Go 单 binary 实现

## 一、定位

旧版 `yuanxujie-geo` 三段式(Go + Python Worker + Vue)在生产暴露了语言混杂、文档脱节、仪表盘硬编码 mock、SQL 风格不一致等问题。本仓库是**完全重写**的新版,目标:

- 单 Go binary,前端 SPA 通过 go:embed 嵌入
- 首次部署有浏览器安装向导
- SQL 用 golang-migrate 强类型管理
- 多租户三角色,所有数据真实落库,不写硬编码 mock

## 二、运行架构

```
浏览器 ──► geo-server  (单 binary)
            ├── /admin/*     embed admin-web SPA
            ├── /portal/*    embed portal-web SPA
            ├── /api/v1/install/*    安装向导
            ├── /api/v1/public/*     登录登出
            ├── /api/v1/admin/*      超管 API
            └── /api/v1/portal/*     企业 API
                   │
        ┌──────────┼──────────┐
        ▼          ▼          ▼
      MySQL     Redis    LLM Provider
   (15 张表)  (session) (DeepSeek/通义/...)
```

## 三、技术栈

| 层 | 选型 |
|---|---|
| 后端 | Go 1.22+ / Gin / GORM / golang-migrate |
| 前端 | Vue3 + Ant Design Vue + UnoCSS + Vite |
| DB | MySQL 5.7+ |
| 缓存/队列 | Redis |
| LLM | OpenAI 兼容协议 + apiprovider 表统一管理 + AES-256-GCM 加密 key |
| 鉴权 | JWT + HttpOnly Cookie + Redis 黑名单 |
| 向量库 | chromem-go (Phase 2) |
| 浏览器自动化 | go-rod (Phase 2) |
| 加密 | AES-256-GCM master_key |
| 打包 | PowerShell `deploy.ps1` → tar.gz |

## 四、目录

```
geo_system/
├── server/          Go 后端 (含 embed SPA + deploy.ps1)
├── admin-web/       超管 SPA (Vue3 + AntdV)
├── portal-web/      企业 SPA (Vue3 + AntdV)
├── docs/            文档
│   ├── architecture.md            架构总览
│   ├── deployment.md              部署手册
│   ├── migration-guide.md         数据库迁移 SOP
│   └── platform-publisher-spec.md 多平台发布器接入规范 (Phase 2)
└── README.md        本文件
```

## 五、开发模式

```powershell
# 后端
cd E:\yxj_geo\geo_system\server
go run .\cmd\geo-server                 # 默认 :8200
go run .\cmd\geoctl version

# 前端(两套独立工程,各自启 dev server)
cd E:\yxj_geo\geo_system\admin-web
npm install --registry=https://registry.npmmirror.com
npm run dev                              # :5173, vite proxy 转发到 :8200

cd E:\yxj_geo\geo_system\portal-web
npm install --registry=https://registry.npmmirror.com
npm run dev                              # :5174
```

## 六、生产打包

```powershell
cd E:\yxj_geo\geo_system\server
.\deploy.ps1 -Version 0.1.0 -Tag v0.1.0
# 产出:server\geo-system-release-YYYYMMDD.tar.gz
# 同一天多次打包:server\geo-system-release-YYYYMMDD-2.tar.gz
```

macOS 可使用仓库内 Bash 脚本打包 Linux 发布包:

```bash
cd /path/to/geo_system
scripts/release-mac.sh --version 0.7.0 --tag v0.7.0
# 产出:server/release/geo-system-release-YYYYMMDD.tar.gz
# 同一天多次打包:server/release/geo-system-release-YYYYMMDD-2.tar.gz
```

Apple Silicon + Colima 构建 `linux/amd64` + `CGO=1` 时需要开启 Rosetta:

```bash
scripts/release-mac.sh --fix-colima-rosetta --version 0.7.0 --tag v0.7.0
```

详细部署见 [`docs/deployment.md`](docs/deployment.md)。

## 七、当前状态

✅ **Phase 1 完成**:基础骨架 + 安装向导 + 三角色鉴权 + Provider/Prompt CRUD + 双 SPA embed

⬜ **Phase 2 待做**:
- 知识库 + chromem-go 向量库 + RAG 检索
- 文章生成 pipeline (SSE 流式输出)
- 4 个发布器适配器:百家号 / 头条号 / 知乎 / 微信公众号
- 仪表盘真实数据聚合
- 升级脚本与回滚

## 八、License

Proprietary. © 元序界网络科技有限公司
