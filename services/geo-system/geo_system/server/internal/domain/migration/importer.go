package migration

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"go.uber.org/zap"
	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/pkg/crypto"
	"github.com/yuanxujie/geo-system/internal/pkg/seqno"
)

// ImportService node 侧:把迁移包导入本地库。
//
// 核心:按依赖顺序逐表 INSERT,自增主键由 node 本地重分配(建 旧→新 id 映射),
// 外键列按映射重写(指向未迁/超管的引用落 0),密文列用 node masterKey 重新加密,
// proxy_id 等指向中心共享资源的列置 0。整库导入在单事务内,失败整体回滚。
type ImportService struct {
	db             *gorm.DB
	cipher         *crypto.Cipher
	uploadsDir     string
	metricShotRoot string
	log            *zap.Logger
}

func NewImportService(db *gorm.DB, cipher *crypto.Cipher, uploadsDir, metricShotRoot string, log *zap.Logger) *ImportService {
	if log == nil {
		log = zap.NewNop()
	}
	return &ImportService{db: db, cipher: cipher, uploadsDir: uploadsDir, metricShotRoot: metricShotRoot, log: log}
}

// TableImportStat 单表导入对账。
type TableImportStat struct {
	Name     string `json:"name"`
	Expected int    `json:"expected"` // manifest 行数
	Inserted int    `json:"inserted"` // 实际插入
}

// ImportResult 导入结果(供 node 端 UI 展示对账)。
type ImportResult struct {
	Tenants        []TenantMeta      `json:"tenants"`
	Tables         []TableImportStat `json:"tables"`
	StorageExpect  int               `json:"storage_expected"`
	StorageWritten int               `json:"storage_written"`
	Warnings       []string          `json:"warnings"`
}

// Import 把整个迁移包导入本地库 + 落 storage 文件。
// nodeAgentID:本节点所属代理 id(从中心 fed.Account 学得),迁入企业的 parent_agent_id
// 锚定到它,与 node 端新建企业归属一致(否则 node 控制台按 owner 过滤看不到)。
func (s *ImportService) Import(b *Bundle, nodeAgentID int64) (*ImportResult, error) {
	sqlDB, err := s.db.DB()
	if err != nil {
		return nil, fmt.Errorf("import: get sql.DB: %w", err)
	}
	res := &ImportResult{Tenants: b.Manifest.Tenants}
	expected := map[string]int{}
	for _, tm := range b.Manifest.Tables {
		expected[tm.Name] = tm.RowCount
	}

	// idmap: table → (旧 PK → 新 PK)
	idmap := map[string]map[int64]int64{}

	tx, err := sqlDB.Begin()
	if err != nil {
		return nil, fmt.Errorf("import: begin tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	// 生成列(uniq_* 等 STORED GENERATED)由库自动派生,显式赋值会报 MySQL 3105;
	// 导出端 SELECT * 会带出这些列,导入前须按表剔除让库重算(详见 loadGeneratedColumns)。
	generatedCols, err := loadGeneratedColumns(tx)
	if err != nil {
		return nil, fmt.Errorf("import: load generated columns: %w", err)
	}

	for _, spec := range migrationTables {
		gobBytes, ok := b.Tables[spec.Table]
		if !ok {
			continue // 包里没这表(0 行)
		}
		rows, derr := decodeRows(gobBytes)
		if derr != nil {
			return nil, fmt.Errorf("import decode %s: %w", spec.Table, derr)
		}
		idmap[spec.Table] = map[int64]int64{}

		inserted := 0
		for _, row := range rows {
			oldPK, _ := toInt64(row[spec.PK])

			// 1) tenant 列重映射(隐式 FK→organizations);organizations 自身 tenantCol==PK 走 PK 分支
			if spec.TenantCol != "" && spec.TenantCol != spec.PK {
				row[spec.TenantCol] = remapID(idmap, "organizations", row[spec.TenantCol])
			}
			// 2) 外键列重映射(指向未迁/超管 → 0)
			for _, fk := range spec.FKs {
				row[fk.Col] = remapID(idmap, fk.RefTable, row[fk.Col])
			}
			// 3) 密文列:明文 → node masterKey 重新加密(空值落空串,兼容 NOT NULL)
			for _, sc := range spec.Secrets {
				plain := toBytes(row[sc])
				if len(plain) == 0 {
					row[sc] = ""
					continue
				}
				enc, eerr := s.cipher.Encrypt(plain)
				if eerr != nil {
					return nil, fmt.Errorf("import reencrypt %s.%s: %w", spec.Table, sc, eerr)
				}
				row[sc] = enc
			}
			// 4) 强制覆盖列(proxy_id→0、organizations 迁出态复位等)
			for k, v := range spec.Overrides {
				row[k] = v
			}
			// organizations 的归属锚定到本节点代理(与 node 端新建企业一致)。
			if spec.Table == "organizations" {
				row["parent_agent_id"] = nodeAgentID
			}

			// 5) 插入 + 记 idmap
			if spec.PKAutoInc {
				newID, ierr := insertRow(tx, spec.Table, row, true, spec.PK, generatedCols[spec.Table])
				if ierr != nil {
					return nil, fmt.Errorf("import insert %s: %w", spec.Table, ierr)
				}
				if oldPK != 0 {
					idmap[spec.Table][oldPK] = newID
				}
			} else {
				// 非自增主键(如 knowledge_vector_meta 的 tenant_id):PK 即业务键,需随 tenant 重映射
				if spec.PK == spec.TenantCol {
					row[spec.PK] = remapID(idmap, "organizations", row[spec.PK])
				}
				if _, ierr := insertRow(tx, spec.Table, row, false, spec.PK, generatedCols[spec.Table]); ierr != nil {
					return nil, fmt.Errorf("import insert %s: %w", spec.Table, ierr)
				}
				if nv, ok2 := toInt64(row[spec.PK]); ok2 && oldPK != 0 {
					idmap[spec.Table][oldPK] = nv
				}
			}
			inserted++
		}
		res.Tables = append(res.Tables, TableImportStat{Name: spec.Table, Expected: expected[spec.Table], Inserted: inserted})
		if inserted != expected[spec.Table] {
			res.Warnings = append(res.Warnings,
				fmt.Sprintf("%s 行数对账不一致: 期望 %d 实插 %d", spec.Table, expected[spec.Table], inserted))
		}
	}

	// 回种 seq_no 计数器:迁入的存量行带着中心侧 seq_no(SELECT * 原样复制),但 tenant_seq_counters
	// 不在迁移清单、node 端为空;不回种则迁入企业新建记录会从 1 起,与存量 1..N 视觉重号。
	// 按 node 实际数据把每租户每实体计数器抬到 MAX(seq_no)(幂等,GREATEST 取大),与 0090 回填同口径。
	for _, entity := range seqno.AllEntities {
		// entity 恒等于表名且来自固定常量(非用户输入),直接拼接安全。
		q := fmt.Sprintf(
			"INSERT INTO `tenant_seq_counters` (`tenant_id`, `entity`, `seq`) "+
				"SELECT `tenant_id`, '%s', MAX(`seq_no`) FROM `%s` WHERE `tenant_id` > 0 GROUP BY `tenant_id` "+
				"ON DUPLICATE KEY UPDATE `seq` = GREATEST(`seq`, VALUES(`seq`))", entity, entity)
		if _, rerr := tx.Exec(q); rerr != nil {
			return nil, fmt.Errorf("import reseed seq counter %s: %w", entity, rerr)
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("import: commit: %w", err)
	}
	committed = true

	// DB 提交后再落 storage 文件(失败仅告警,不回滚已入库数据)。
	s.writeStorage(b, res)

	// 透传中心导出阶段记录的未解析项(JSON 内嵌 id / 缺失文件 / 解密失败)。
	res.Warnings = append(res.Warnings, b.Manifest.UnresolvedLog...)
	return res, nil
}

// writeStorage 把包内 storage 文件落到 node 本地对应根目录。
func (s *ImportService) writeStorage(b *Bundle, res *ImportResult) {
	res.StorageExpect = len(b.Manifest.Storage)
	for _, fm := range b.Manifest.Storage {
		key := fm.Kind + "/" + fm.Path
		data, ok := b.Files[key]
		if !ok {
			res.Warnings = append(res.Warnings, "storage 文件未在包内: "+key)
			continue
		}
		if got := sha256Hex(data); got != fm.SHA256 {
			res.Warnings = append(res.Warnings, "storage 文件校验失败: "+key)
			continue
		}
		root := s.uploadsDir
		if fm.Kind == StorageMetric {
			root = s.metricShotRoot
		}
		abs := filepath.Join(root, filepath.FromSlash(fm.Path))
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			res.Warnings = append(res.Warnings, "storage 建目录失败: "+abs+": "+err.Error())
			continue
		}
		if err := os.WriteFile(abs, data, 0o644); err != nil {
			res.Warnings = append(res.Warnings, "storage 写盘失败: "+abs+": "+err.Error())
			continue
		}
		res.StorageWritten++
	}
}

// remapID 把外键现值按 idmap[refTable] 重写:0/nil 保持 0;命中映射用新 id;未命中(指向未迁/超管)落 0。
func remapID(idmap map[string]map[int64]int64, refTable string, val any) any {
	old, ok := toInt64(val)
	if !ok || old == 0 {
		return int64(0)
	}
	if m, ok2 := idmap[refTable]; ok2 {
		if n, ok3 := m[old]; ok3 {
			return n
		}
	}
	return int64(0)
}

// insertRow 动态拼 INSERT。omitPK=true 时跳过自增主键列让库自分配,返回 LastInsertId。
// skip 为该表生成列集合(库自动派生、不可显式赋值,详见 loadGeneratedColumns);nil 表示无需跳过。
func insertRow(tx *sql.Tx, table string, row map[string]any, omitPK bool, pkCol string, skip map[string]bool) (int64, error) {
	cols := insertableCols(row, omitPK, pkCol, skip)
	ph := make([]string, len(cols))
	args := make([]any, len(cols))
	for i, c := range cols {
		ph[i] = "?"
		args[i] = normalizeInsertArg(row[c])
	}
	q := fmt.Sprintf("INSERT INTO `%s` (`%s`) VALUES (%s)",
		table, strings.Join(cols, "`,`"), strings.Join(ph, ","))
	resu, err := tx.Exec(q, args...)
	if err != nil {
		return 0, err
	}
	id, _ := resu.LastInsertId()
	return id, nil
}

// insertableCols 选出本行要写入的列并排序(确定列序便于排查):
// 跳过自增主键(omitPK 时交库自分配)与生成列(skip,库自动派生,显式赋值报 MySQL 3105)。
// skip 可为 nil(读 nil map 返回 false,等价不跳过任何列)。
func insertableCols(row map[string]any, omitPK bool, pkCol string, skip map[string]bool) []string {
	cols := make([]string, 0, len(row))
	for c := range row {
		if omitPK && c == pkCol {
			continue
		}
		if skip[c] {
			continue
		}
		cols = append(cols, c)
	}
	sort.Strings(cols)
	return cols
}

// normalizeInsertArg 修正 gob 往返导致的"空字符串列被当成 NULL 写入"问题。
//
// 背景:导出端 queryRows 把非 NULL 的空字符串列(如 organizations.address = ”)由 driver
// 扫成空 []byte{};但 gob 编解码会把空 []byte{} 收敛成 typed-nil []byte(见 importer 单测)。
// database/sql 把 typed-nil []byte 当 SQL NULL 写入,于是撞上 NOT NULL 列报
// "Column 'address' cannot be null"。
//
// 真正的 SQL NULL 在 gob 往返后是 untyped nil(不是 []byte),不会进入这里的分支,NULL 语义保持不变;
// 非空 []byte(二进制/密文)也原样保留。故只把"长度为 0 的 []byte"复原成空串。
func normalizeInsertArg(v any) any {
	if b, ok := v.([]byte); ok && len(b) == 0 {
		return ""
	}
	return v
}

// toBytes 把密文列明文值转 []byte(gob 解出可能是 []byte 或 string)。
func toBytes(v any) []byte {
	switch x := v.(type) {
	case []byte:
		return x
	case string:
		return []byte(x)
	default:
		return nil
	}
}
