// Package convert 实现「就地把一个已部署的独立节点(代理端)升级为完整独立中心」的探测与数据订正核心。
//
// 背景:节点(geo-node)与中心(geo-system)用同一份源码、同一份迁移集、同一套业务表;二者差异只在
//
//	① 二进制形态(编译期 compiledMode=node/central) ② config.yaml(node.mode / license_key)
//	③ 计费/AI/媒体经中心履约(node 模式专属链路,中心模式全为死代码)。
//
// 因此「节点→中心」无需导出/导入,只要:换中心二进制 + 改 config 形态 + 跑前向迁移 + 一组确定性数据订正。
//
// 本包刻意只依赖 infra/db 与 pkg/crypto(不碰 gin/redis 等 HTTP 依赖),以便两个落地面复用:
//   - geoctl convert-from-node(同机原地:直接读旧 config 拿 master_key)
//   - 安装向导 RunConvert(新机器:运维粘贴原 master_key)
//
// 命门:master_key 必须沿用原节点的值(否则既有 api_key_cipher/cookies_cipher 全部解不开)。本包提供
// ValidateMasterKey 用「试解密既有本地密文」做硬校验,把「密钥粘错→静默毁数据」挡在执行之前。
package convert

import (
	"database/sql"
	"fmt"
	"strings"

	"github.com/yuanxujie/geo-system/internal/infra/db"
	"github.com/yuanxujie/geo-system/internal/pkg/crypto"
)

// Probe 描述一个既有库是否可被「升级为独立中心」,以及升级会触及的范围(供 UI/CLI 展示与确认)。
type Probe struct {
	ExistingInstall    bool    `json:"existing_install"`    // setup_state.installed=1(空库/未装时为 false,无可转换内容)
	EnterpriseCount    int     `json:"enterprise_count"`    // org_type='enterprise' 且未软删的企业数
	AgentIDs           []int64 `json:"agent_ids"`           // 这些企业当前归属的代理 id(parent_agent_id>0);转换后统一归 0=超管直属
	EncryptedTemplates int     `json:"encrypted_templates"` // content_encrypted=1 的系统模板数(中心 master_key 加密、本机解不开,将被清理)
	HasCipherSample    bool    `json:"has_cipher_sample"`   // 是否存在可用于校验 master_key 的本地密文样本(无样本则无法硬校验)
	MigrationVersion   uint    `json:"migration_version"`   // 当前迁移版本
	MigrationDirty     bool    `json:"migration_dirty"`     // 迁移 dirty(需先修复才能升级)
}

// ProbeConvert 探测一个 MySQL 连接是否是「可升级为独立中心」的既有节点库,并统计影响范围。
// 不做任何写操作。对全新空库(无 setup_state)安全返回 ExistingInstall=false。
func ProbeConvert(sqlDB *sql.DB) (Probe, error) {
	var p Probe
	p.ExistingInstall = probeInstalled(sqlDB)
	if !p.ExistingInstall {
		return p, nil // 空库/未装:没有可转换的数据
	}
	p.EnterpriseCount = scanInt(sqlDB,
		`SELECT COUNT(*) FROM organizations WHERE org_type='enterprise' AND deleted_at IS NULL`)
	p.AgentIDs = scanInt64s(sqlDB,
		`SELECT DISTINCT parent_agent_id FROM organizations
		 WHERE org_type='enterprise' AND parent_agent_id>0 AND deleted_at IS NULL
		 ORDER BY parent_agent_id`)
	p.EncryptedTemplates = scanInt(sqlDB, `SELECT COUNT(*) FROM prompt_templates WHERE content_encrypted=1`)
	p.HasCipherSample = scanInt(sqlDB, `SELECT COUNT(*) FROM platform_accounts WHERE cookies_cipher<>''`) > 0 ||
		scanInt(sqlDB, `SELECT COUNT(*) FROM api_providers WHERE api_key_cipher<>''`) > 0
	p.MigrationVersion, p.MigrationDirty = probeMigrationState(sqlDB)
	return p, nil
}

// ValidateMasterKey 用「试解密既有本地密文」校验 masterKey 是否正确。
//
// 返回:
//   - ok=true,tested=true   有样本且能解开 → 密钥正确
//   - ok=false,tested=true  有样本但都解不开 → 密钥错误(必须拦截,绝不可继续)
//   - ok=false,tested=false 库里没有可校验的本地密文样本 → 无法硬校验(调用方应强提示运维自行确认)
//   - err!=nil              masterKey 连格式都不对(非 64 hex)
//
// 样本优先取 platform_accounts.cookies_cipher:它是节点本地用此 master_key 无 AAD 加密的,最可靠。
// content_encrypted=1 的模板是「中心 master_key + AAD」加密的,绝不用于校验(键与 AAD 都不同)。
func ValidateMasterKey(sqlDB *sql.DB, masterKey string) (ok bool, tested bool, err error) {
	c, err := crypto.New(strings.TrimSpace(masterKey))
	if err != nil {
		return false, false, err
	}
	samples := scanStrings(sqlDB, `SELECT cookies_cipher FROM platform_accounts WHERE cookies_cipher<>'' LIMIT 8`)
	if len(samples) == 0 {
		samples = scanStrings(sqlDB, `SELECT api_key_cipher FROM api_providers WHERE api_key_cipher<>'' LIMIT 8`)
	}
	if len(samples) == 0 {
		return false, false, nil // 无样本可校验
	}
	for _, s := range samples {
		if _, e := c.Decrypt(s); e == nil {
			return true, true, nil // 任一条能解开即证明密钥正确(GCM 认证,误判概率可忽略)
		}
	}
	return false, true, nil
}

// Options 转换数据订正选项。
type Options struct {
	// AgentIDs 要被「归零(转为超管直属)」的 parent_agent_id 集合;空 = 所有 parent_agent_id>0 的企业一律归 0。
	AgentIDs []int64
	// DeleteEncryptedTemplates 是否删除中心 master_key 加密、本机解不开的系统模板(content_encrypted=1)。
	DeleteEncryptedTemplates bool
	// RunMigrations 是否在订正前先跑前向迁移(把库补到当前二进制最新 schema)。
	RunMigrations bool
}

// Report 转换结果摘要。
type Report struct {
	MigrationsApplied     bool  `json:"migrations_applied"`
	EnterprisesReassigned int64 `json:"enterprises_reassigned"`
	MigrationFlagsCleared int64 `json:"migration_flags_cleared"`
	TemplatesDeleted      int64 `json:"templates_deleted"`
}

// ApplyConvert 就地把既有节点库订正为「独立中心」可用状态:
//   - (可选)前向迁移补 schema
//   - organizations.parent_agent_id 归 0(企业转为超管直属;否则归属指向不存在的代理,列表/登录/计费全乱)
//   - 清 organizations.migration_status 迁出标记(否则被「迁移中」状态拦截)
//   - 删 content_encrypted=1 的系统模板(本机用自己的 master_key 解不开)
//
// 数据订正在单事务内,任一失败整体回滚。绝不触碰客户余额/算力/业务数据本身——那些在中心模式下本地可直接用。
// 注意:迁移(RunMigrations)在事务外先跑(golang-migrate 自管连接),失败则不进入订正事务。
func ApplyConvert(sqlDB *sql.DB, opts Options) (Report, error) {
	var rep Report
	if opts.RunMigrations {
		if err := db.RunMigrationsRaw(sqlDB); err != nil {
			return rep, fmt.Errorf("migrate: %w", err)
		}
		rep.MigrationsApplied = true
	}

	tx, err := sqlDB.Begin()
	if err != nil {
		return rep, err
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	// 1) 企业归属归零(转超管直属)。依赖 organizations.updated_at 的 ON UPDATE CURRENT_TIMESTAMP 自动刷新时间。
	if len(opts.AgentIDs) == 0 {
		var r sql.Result
		if r, err = tx.Exec(`UPDATE organizations SET parent_agent_id=0
			WHERE org_type='enterprise' AND parent_agent_id>0 AND deleted_at IS NULL`); err != nil {
			return rep, err
		}
		rep.EnterprisesReassigned, _ = r.RowsAffected()
	} else {
		ph, args := inClause(opts.AgentIDs)
		var r sql.Result
		if r, err = tx.Exec(`UPDATE organizations SET parent_agent_id=0
			WHERE org_type='enterprise' AND deleted_at IS NULL AND parent_agent_id IN (`+ph+`)`, args...); err != nil {
			return rep, err
		}
		rep.EnterprisesReassigned, _ = r.RowsAffected()
	}

	// 2) 清迁出标记(让因迁出而被禁登录的企业恢复正常)。
	var r2 sql.Result
	if r2, err = tx.Exec(`UPDATE organizations SET migration_status=''
		WHERE migration_status<>'' AND deleted_at IS NULL`); err != nil {
		return rep, err
	}
	rep.MigrationFlagsCleared, _ = r2.RowsAffected()

	// 3) 删本机解不开的系统模板(中心 master_key 加密)。
	if opts.DeleteEncryptedTemplates {
		var r3 sql.Result
		if r3, err = tx.Exec(`DELETE FROM prompt_templates WHERE content_encrypted=1`); err != nil {
			return rep, err
		}
		rep.TemplatesDeleted, _ = r3.RowsAffected()
	}

	if err = tx.Commit(); err != nil {
		return rep, err
	}
	return rep, nil
}

// ─── 私有探测/扫描辅助 ────────────────────────────────────────────────────────

// probeInstalled 读 setup_state.installed;表不存在(全新空库)即视为未装。
func probeInstalled(sqlDB *sql.DB) bool {
	var installed sql.NullInt64
	err := sqlDB.QueryRow(`SELECT COALESCE(MAX(installed),0) FROM setup_state`).Scan(&installed)
	return err == nil && installed.Valid && installed.Int64 == 1
}

// probeMigrationState 读 golang-migrate 的 schema_migrations(单行:version + dirty)。
func probeMigrationState(sqlDB *sql.DB) (version uint, dirty bool) {
	if err := sqlDB.QueryRow(`SELECT version, dirty FROM schema_migrations LIMIT 1`).Scan(&version, &dirty); err != nil {
		return 0, false
	}
	return version, dirty
}

func scanInt(sqlDB *sql.DB, q string, args ...any) int {
	var n int
	if err := sqlDB.QueryRow(q, args...).Scan(&n); err != nil {
		return 0
	}
	return n
}

func scanInt64s(sqlDB *sql.DB, q string, args ...any) []int64 {
	rows, err := sqlDB.Query(q, args...)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var v int64
		if rows.Scan(&v) == nil {
			out = append(out, v)
		}
	}
	return out
}

func scanStrings(sqlDB *sql.DB, q string, args ...any) []string {
	rows, err := sqlDB.Query(q, args...)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v sql.NullString
		if rows.Scan(&v) == nil && v.Valid && v.String != "" {
			out = append(out, v.String)
		}
	}
	return out
}

// inClause 把 id 列表渲染成 "?,?,?" 占位 + args(参数化,杜绝 SQL 注入)。调用方保证 ids 非空。
func inClause(ids []int64) (string, []any) {
	ph := make([]string, len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		ph[i] = "?"
		args[i] = id
	}
	return strings.Join(ph, ","), args
}
