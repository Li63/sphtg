// Package migration 实现「按代理把名下企业客户数据从中心迁到独立 node 节点」的数据迁移。
//
// 形态:
//   - 中心侧 ExportService:按 agent + 选定 tenant 抽取 ~20 张租户维度表 → 解密密文列
//     (中心 masterKey)→ 打成 tar.gz 迁移包(manifest + 每表 gob + storage 文件)。
//   - node 侧 ImportService:拉包 → 按依赖顺序 INSERT 重分配自增 id → 重写外键链
//     → 用 node masterKey 重新加密密文列 → 行数/哈希对账。
//
// 设计要点:
//   - 行用 gob 编码(不是 JSON):中心/节点同为 Go + 同 schema,gob 保真 int64/time.Time/
//     []byte/nil,导入时把"驱动给出的原值"原样作为 INSERT 参数回传,不做任何格式转换 —
//     避免 JSON 把 int 变 float、datetime 变非法字符串这类跨实例迁移经典坑。
//   - 密文列由 [[tenant-migration-to-node-plan]] 决策:中心解密→随包传明文(仅 HTTPS)→
//     node 重加密;明文只在内存,不落 node 磁盘。
package migration

// BundleVersion 迁移包格式版本;node 导入时校验兼容。
const BundleVersion = 1

// tar entry 名约定。
const (
	entryManifest = "manifest.json"
	dirTables     = "tables/"  // tables/<table>.gob
	dirStorage    = "storage/" // storage/<kind>/<relpath>
)

// storage 类别(决定 node 侧落盘根目录)。
const (
	StorageUploads = "uploads"     // 对应 cfg.Storage.UploadsDir(文章封面/logo/媒体库/生图产物)
	StorageMetric  = "metric_shot" // 对应 metric 截图根目录(metric_queries.screenshot_path)
)

// Manifest 迁移包元数据(tar.gz 内 manifest.json)。
type Manifest struct {
	Version       int          `json:"version"`
	AgentTenantID int64        `json:"agent_tenant_id"` // 导出方代理(license 绑定),node 导入时仅作记录
	ExportedAt    string       `json:"exported_at"`     // RFC3339,中心 handler 用 time.Now 填
	Tenants       []TenantMeta `json:"tenants"`         // 本包含哪些企业(供 node 展示 + mark-migrated 回执)
	Tables        []TableMeta  `json:"tables"`          // 每表行数 + gob 内容哈希(对账)
	Storage       []FileMeta   `json:"storage"`         // 随包 storage 文件清单
	UnresolvedLog []string     `json:"unresolved_log"`  // 导出时无法定位的 storage 文件等(尽力而为,留痕)
}

// TenantMeta 被迁移的企业。
type TenantMeta struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// TableMeta 单表导出统计。
type TableMeta struct {
	Name     string `json:"name"`
	RowCount int    `json:"row_count"`
	SHA256   string `json:"sha256"` // tables/<name>.gob 内容哈希
}

// FileMeta 随包 storage 文件。
type FileMeta struct {
	Kind   string `json:"kind"` // StorageUploads | StorageMetric
	Path   string `json:"path"` // 相对 root 的路径(= tar entry storage/<kind>/<path>)
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}
