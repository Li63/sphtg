// dto.go 持有安装向导 API 的请求/响应结构。
//
// 所有 *Req 都由 gin binding 校验，关键字段必填。
package install

import "github.com/yuanxujie/geo-system/internal/domain/convert"

// ─── /install/status ──────────────────────────────────────────────────────

type StatusResp struct {
	Installed   bool   `json:"installed"`
	Version     string `json:"version"`
	BuildTag    string `json:"build_tag"`
	ServerMode  string `json:"server_mode"`
	GoVersion   string `json:"go_version"`
	WriteableOK bool   `json:"writeable_ok"`
	ConfigPath  string `json:"config_path"`
	LockPath    string `json:"lock_path"`
	IsNode      bool   `json:"is_node"` // 独立节点构建(编译期固化);向导据此要求填 license_key
}

// ─── /install/db/test ─────────────────────────────────────────────────────

type DBTestReq struct {
	Host     string `json:"host" binding:"required"`
	Port     int    `json:"port" binding:"required"`
	User     string `json:"user" binding:"required"`
	Password string `json:"password"`
	Database string `json:"database" binding:"required"`
}

type DBTestResp struct {
	OK            bool   `json:"ok"`
	Version       string `json:"version"`
	Compatibility string `json:"compatibility"` // best/good/warning
	Note          string `json:"note"`
}

// ─── /install/redis/test ──────────────────────────────────────────────────

type RedisTestReq struct {
	Addr     string `json:"addr" binding:"required"`
	Password string `json:"password"`
	DB       int    `json:"db"`
}

type RedisTestResp struct {
	OK      bool   `json:"ok"`
	Version string `json:"version"`
}

// ─── /install/run ─────────────────────────────────────────────────────────

// RunReq 完整安装请求。
type RunReq struct {
	Database   DBTestReq    `json:"database" binding:"required"`
	Redis      RedisTestReq `json:"redis" binding:"required"`
	Admin      AdminReq     `json:"admin" binding:"required"`
	Site       SiteReq      `json:"site" binding:"required"`
	LicenseKey string       `json:"license_key"` // 独立节点:中心签发的授权密钥(node 构建时必填)
}

type AdminReq struct {
	Username    string `json:"username" binding:"required,min=3,max=40"`
	Email       string `json:"email" binding:"required,email"`
	Password    string `json:"password" binding:"required,min=8,max=64"`
	DisplayName string `json:"display_name"`
}

type SiteReq struct {
	URL  string `json:"url"`
	Name string `json:"name"`
}

// RunResp 完整安装结果。
type RunResp struct {
	OK              bool     `json:"ok"`
	Steps           []string `json:"steps"`
	SuperAdminID    int64    `json:"super_admin_id"`
	ConfigPath      string   `json:"config_path"`
	LockPath        string   `json:"lock_path"`
	WillAutoRestart bool     `json:"will_auto_restart"`
	NextStepMessage string   `json:"next_step_message"`
}

// ─── /install/convert/probe ───────────────────────────────────────────────
// 「节点→独立中心」升级:探测目标库是否是可升级的既有节点库,统计影响范围。请求复用 DBTestReq。

// ConvertProbeResp 探测结果(供前端决定是否提供「升级为独立中心」分支并展示影响范围)。
type ConvertProbeResp struct {
	OK    bool          `json:"ok"`
	Error string        `json:"error,omitempty"`
	Probe convert.Probe `json:"probe"`
}

// ─── /install/convert/run ─────────────────────────────────────────────────

// ConvertRunReq 「节点→独立中心」升级执行请求(新机器场景:运维粘贴原节点 master_key)。
type ConvertRunReq struct {
	Database       DBTestReq    `json:"database" binding:"required"`
	Redis          RedisTestReq `json:"redis" binding:"required"`
	Site           SiteReq      `json:"site" binding:"required"`
	MasterKey      string       `json:"master_key" binding:"required"` // 原节点 config.yaml 的 crypto.master_key(逐字节一致)
	AgentIDs       []int64      `json:"agent_ids"`                     // 要转直属的归属代理 id;空=所有 parent_agent_id>0 的企业一律归 0
	ForceMasterKey bool         `json:"force_master_key"`              // 库内无样本可校验 master_key 时,运维确认强制继续
}
