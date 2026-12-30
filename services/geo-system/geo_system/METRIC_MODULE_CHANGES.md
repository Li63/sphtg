# 测效果(metric)模块 · 完整变更清单

> 本次会话产出的所有文件变更。把仓库 add 后跑 `git status` 应当看到下列文件;
> 修改类文件可 `git diff` 看具体改动。规模合计:**44 新建 + 12 修改 ≈ 8800 行**。

## 一、Server 端(Go)

### 新建(22 个)

```
server/internal/infra/browser/installer.go                              chromium 智能安装(npmmirror/google 自适应)
server/internal/infra/db/migrations/0012_metric.up.sql                  5 张主表
server/internal/infra/db/migrations/0012_metric.down.sql
server/internal/infra/db/migrations/0013_metric_rules.up.sql            规则 DSL 表
server/internal/infra/db/migrations/0013_metric_rules.down.sql
server/internal/infra/db/migrations/0014_metric_task_intent.up.sql      task 加品牌字段 + 租户级代理索引
server/internal/infra/db/migrations/0014_metric_task_intent.down.sql
server/internal/infra/db/migrations/0015_metric_automation_templates.up.sql   自动评测模板表
server/internal/infra/db/migrations/0015_metric_automation_templates.down.sql

server/internal/domain/metric/models.go            5 个 GORM 模型 + 状态机常量
server/internal/domain/metric/repository.go        仓储 + 跨 task 趋势聚合 + 状态机白名单 + LIKE escape + 清理查询
server/internal/domain/metric/service.go           业务编排 + AI 提问词生成 + 扫码 + 模板派发 + 截图权限/清目录
server/internal/domain/metric/scheduler.go         调度器(原子并发限制器 + 防封号节流 + 截图清理 cleanup loop + PNG→JPEG 压缩)
server/internal/domain/metric/analyzer.go          GEO 专业评估模型 + 图 2 风格报告
server/internal/domain/metric/rule/models.go       规则模型 + DSL 子结构
server/internal/domain/metric/rule/service.go      规则 CRUD + 启动期 seed + LIKE escape
server/internal/domain/metric/rule/seed.go         豆包/DeepSeek 默认规则
server/internal/domain/metric/prober/prober.go     Prober interface + Factory
server/internal/domain/metric/prober/common.go     stealth/流式等待/文本清洗/截图基操
server/internal/domain/metric/prober/rule_prober.go  唯一规则驱动引擎
server/internal/domain/metric/template/models.go   自动评测模板模型
server/internal/domain/metric/template/service.go  模板 CRUD + 审核 + cron due 查询
server/internal/domain/metric/template/json.go     json marshal hook

server/internal/app/handlers/metric.go             Portal 17 路由 + Admin 8 路由(含鉴权截图)
```

### 修改(6 个)

```
server/internal/infra/browser/browser.go           +按 proxy URL 隔离 + 锁分层(binMu / mu)
server/internal/domain/proxy/service.go            +ResolveURL +AssignForTenant(跨 namespace 排他) +ReleaseForTenant
server/internal/app/app.go                         +装配 metric services / 截图根目录 / 启停 scheduler / 路由
```

## 二、portal-web(Vue 3 + TS)

### 新建(13 个)

```
portal-web/src/api/metric.ts                                   API 客户端 + 完整 TypeScript 类型
portal-web/src/views/metric/MetricDashboardView.vue            效果看板首页(KPI + 任务表)
portal-web/src/views/metric/MetricTaskCreateView.vue           图 1 提取意图表单 + 提问词编辑
portal-web/src/views/metric/MetricTaskDetailView.vue           任务详情 + 报告 + 截图墙(走鉴权 API)
portal-web/src/views/metric/MetricLoginScanModal.vue           扫码登录 modal(1.5s 轮询)
portal-web/src/views/metric/MetricAutomationTemplatesView.vue  自动评测模板 CRUD
portal-web/src/views/metric/charts/RadarChart.vue              维度雷达(纯 SVG)
portal-web/src/views/metric/charts/VisibilityBar.vue           平台可见度柱条
portal-web/src/views/metric/charts/SentimentPie.vue            情感饼图(纯 SVG)
portal-web/src/views/metric/charts/StageStacked.vue            平台×三阶段堆叠柱
portal-web/src/views/metric/charts/CompetitorList.vue          竞品列表 + 占比
portal-web/src/views/metric/charts/SuggestionList.vue          改进建议
```

### 修改(3 个)

```
portal-web/src/router/index.ts                +4 路由
portal-web/src/layouts/MainLayout.vue          +菜单
portal-web/src/views/HomeView.vue              "驾驶舱"→"效果看板"
```

## 三、admin-web(Vue 3 + TS)

### 新建(3 个)

```
admin-web/src/api/metric.ts                              规则维护 + 模板审核 API
admin-web/src/views/MetricRulesView.vue                  平台规则 CRUD(基本 + 选择器 + 高级 DSL)
admin-web/src/views/MetricAutomationReviewView.vue       自动评测模板审核
```

### 修改(3 个)

```
admin-web/src/router/index.ts                  +2 路由
admin-web/src/layouts/MainLayout.vue           +菜单
admin-web/src/views/AdminSettingsView.vue      categoryLabels.metric = "测效果调度"(11 个调度参数自动出现)
```

## 四、文档(2 个)

```
geo_system/METRIC_MODULE_CHANGES.md            本文档
geo_system/docs/metric-rule-spec.md            DSL 完整规范 + 接入新平台 step-by-step + 截图清理策略
```

## 五、关键设计决策

| 决策 | 实现 |
|---|---|
| 平台规则数据驱动 | `metric_rules` 表 + DSL JSON,新增平台不改 Go 代码 |
| chromium 智能安装 | 探测 dl.google.com 2s 决定优先 npmmirror / google |
| 代理:每企业一 IP | `proxy_assignments` 用 `platform_code='*tenant*'` 占位,跨平台共享,跨 namespace 排他 |
| 提问词:严格一维度一题 + 地域前缀 | prompt 重构 + filterOutBrand 二次过滤 |
| 报告模型 | GEO 专业评估:可见度 / 品牌情感 / 竞品 / 平台×三阶段 / 雷达 / Markdown |
| 自动评测 | 企业建模板 → 超管审核 → 通过 + enabled=1 → cron 自动派发 |
| 智能调度 | 全局/单租户并发(atomic limiter)+ 账号冷却 + 任务时间打散,全部 system_settings 配 |
| 截图存储 | DB 存相对路径 `<taskID>/<file>`,服务端用绝对路径写文件,**前后解耦** |
| 截图访问 | 鉴权 API `/portal/metric/tasks/:id/screenshots/:filename`(双重 tenant 校验 + path traversal 防御) |
| 截图清理 | scheduler `cleanupLoop` 每小时跑:超 7 天 PNG→JPEG(节省 ~70%),超 60 天物理删;原子 .tmp rename;DeleteTask 同步清目录 |
| 不暴露 LLM/token | 所有 portal 文案走业务语义("提问词"/"答复"/"综合分") |

## 六、审查修复(12/12 全部完成)

### 严重(8)
- 信号量重建 token 泄漏 → atomic `concurrentLimiter`
- Resolve 持锁阻塞 → `binMu` / `mu` 锁分层
- worker ID 碰撞 → `crypto/rand` 16 字节 hex
- proxy 通配符 taken 集陷阱 → AssignForTenant 跨 namespace 排他
- 错误路径泄漏 sem → defer release + recover panic
- 状态机无守卫 → `allowedTransitions` 终态固定
- handler 0 值越权 → `parsePositiveID` 守卫
- 截图存储路径耦合 CWD → 绝对路径根 + DB 相对路径

### 中低(4)
- JSON unmarshal silent 失败 → 加日志(`s.log.Warn`)
- LIKE 搜索 escape → `escapeLike` + SQL `ESCAPE '\\\\'`
- 后台 worker context.Background() 不响应 shutdown → Service.rootCtx + Shutdown()
- cancel double-free → `sync.Once.Do(cancel)`

## 七、ship-blocker 紧急修复(本轮)

- **cleanupLoop nil pointer panic**(`scheduler.go:267`)
  - 老写法用 `var tick *time.Ticker` + `case <-tick.C` → ticker 未初始化时 `tick.C` 解引用 nil
  - 改成单个 `time.Timer` + `Reset(1h)`,首次 30s 后跑,之后每 1h 跑一次

- **chromium 启动期 warm-up**
  - app.New 装配 browser 后,后台 goroutine 主动跑一次 `installer.Resolve(ctx)`
  - 把"检测系统 chrome / 自动下载 chromium"提前到服务启动期,避免首个用户请求阻塞数分钟
  - 启动日志能看到 `chromium ready path=...` 或 `chromium 启动期 warm-up 失败,首次任务会再尝试`
  - **失败不让 server 启动失败**:让 server 跑起来,首次任务需要时再触发懒下载兜底

## 八、上线前 checklist

- [ ] 真实环境部署一次,触发 chromium 自动下载验证 npmmirror 路径
- [ ] portal 端扫码登录一次豆包/DeepSeek,验证 cookie 加密存储
- [ ] 创建测效果任务跑通端到端(从提取意图 → AI 生成提问 → 询问 → 报告)
- [ ] admin 端审核一个自动评测模板,验证 cron 定时派发
- [ ] 跑超 7 天后验证截图压缩生效(`metric cleanup: compressed screenshots` 日志)
- [ ] 跑超 60 天后验证截图自动删除
- [ ] 接第三个平台(Kimi/通义)做规则驱动接入验收
