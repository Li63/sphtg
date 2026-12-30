package migration

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"go.uber.org/zap"
	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/pkg/crypto"
)

// ExportService 中心侧:把指定企业(tenant)的租户维度数据打成 tar.gz 迁移包。
//
// 密文列(api_key_cipher/cookies_cipher)用中心 masterKey 解密成明文入包 —— node 侧用
// 自身 masterKey 重新加密(见 [[tenant-migration-to-node-plan]] 的解密-重加密无缝迁移决策)。
// 明文仅在内存/HTTPS 传输,不落盘。
type ExportService struct {
	db             *gorm.DB
	cipher         *crypto.Cipher
	uploadsDir     string // cfg.Storage.UploadsDir 解析后的绝对目录
	metricShotRoot string // metric 截图根目录
	log            *zap.Logger
}

func NewExportService(db *gorm.DB, cipher *crypto.Cipher, uploadsDir, metricShotRoot string, log *zap.Logger) *ExportService {
	if log == nil {
		log = zap.NewNop()
	}
	return &ExportService{db: db, cipher: cipher, uploadsDir: uploadsDir, metricShotRoot: metricShotRoot, log: log}
}

// Export 把 tenants 指定企业的数据写成 tar.gz 到 w。
// tenantIDs 已由调用方(handler)校验归属(parent_agent_id==agent)。
func (s *ExportService) Export(w io.Writer, agentTenantID int64, tenants []TenantMeta, exportedAt string) error {
	sqlDB, err := s.db.DB()
	if err != nil {
		return fmt.Errorf("export: get sql.DB: %w", err)
	}
	tenantIDs := make([]int64, 0, len(tenants))
	for _, t := range tenants {
		tenantIDs = append(tenantIDs, t.ID)
	}
	if len(tenantIDs) == 0 {
		return fmt.Errorf("export: 无可迁移企业")
	}
	if err := s.ensureMetricAccountsPortable(tenantIDs); err != nil {
		return err
	}

	man := &Manifest{
		Version:       BundleVersion,
		AgentTenantID: agentTenantID,
		ExportedAt:    exportedAt,
		Tenants:       tenants,
	}
	tableData := map[string][]byte{}   // table → gob
	storageData := map[string][]byte{} // "kind/relpath" → bytes
	exportedPKs := map[string][]any{}  // table → 已导出行 PK(供子表按父过滤)
	seenStorage := map[string]bool{}

	// 生成列由库自动派生,不入迁移包:导入端无法显式赋值(MySQL 3105),库会自行重算。
	// 此处在源头剔除,使包更小更干净并兼容未更新的旧 node;导入端也会再剔除做双保险。
	generatedCols, err := loadGeneratedColumns(sqlDB)
	if err != nil {
		return fmt.Errorf("export: load generated columns: %w", err)
	}

	for _, spec := range migrationTables {
		where, args := s.buildWhere(spec, tenantIDs, exportedPKs)
		if where == "" {
			// 子表父集为空 → 无数据,跳过(但仍记 0 行表元数据以便对账明确)
			continue
		}
		q := fmt.Sprintf("SELECT * FROM `%s` WHERE %s", spec.Table, where)
		rows, err := queryRows(sqlDB, q, args...)
		if err != nil {
			return fmt.Errorf("export %s: %w", spec.Table, err)
		}

		// 记录本表 PK(供后续子表过滤);剔除生成列和服务端内部列;并解密密文列。
		pks := make([]any, 0, len(rows))
		for _, row := range rows {
			if pkv, ok := row[spec.PK]; ok && pkv != nil {
				pks = append(pks, pkv)
			}
			for col := range generatedCols[spec.Table] {
				delete(row, col) // 生成列不入包(库自动派生,见 loadGeneratedColumns)
			}
			for _, col := range spec.OmitColumns {
				delete(row, col)
			}
			for _, sc := range spec.Secrets {
				cipherText := toStr(row[sc])
				if cipherText == "" {
					row[sc] = nil
					continue
				}
				plain, derr := s.decryptSecretForExport(spec, sc, row, cipherText)
				if derr != nil {
					man.UnresolvedLog = append(man.UnresolvedLog,
						fmt.Sprintf("%s.%s 解密失败(跳过该密文,node 需重配/重登): %v", spec.Table, sc, derr))
					row[sc] = nil
					continue
				}
				row[sc] = plain // 明文 []byte 入包,node 侧重加密
			}
		}
		exportedPKs[spec.Table] = pks

		// 收集 storage 文件
		s.collectStorage(spec.Table, rows, storageData, seenStorage, man)

		// gob 编码
		gobBytes, err := encodeRows(rows)
		if err != nil {
			return fmt.Errorf("export %s: %w", spec.Table, err)
		}
		tableData[spec.Table] = gobBytes
		man.Tables = append(man.Tables, TableMeta{Name: spec.Table, RowCount: len(rows), SHA256: sha256Hex(gobBytes)})
	}

	// JSON 内嵌 id 引用列:v1 不自动重映射,写 manifest 提示代理在 node 复核。
	for tbl, cols := range knownJSONIDRefs {
		if _, ok := tableData[tbl]; ok {
			man.UnresolvedLog = append(man.UnresolvedLog,
				fmt.Sprintf("%s 的 JSON 内嵌 id 列 %s 未自动重映射,迁移后请在 node 端复核", tbl, strings.Join(cols, "/")))
		}
	}

	// 组装迁移包:manifest 最先写。
	bw := NewBundleWriter(w)
	if err := bw.WriteManifest(man); err != nil {
		return err
	}
	for _, spec := range migrationTables {
		if data, ok := tableData[spec.Table]; ok {
			if err := bw.WriteTable(spec.Table, data); err != nil {
				return err
			}
		}
	}
	for _, fm := range man.Storage {
		key := fm.Kind + "/" + fm.Path
		if data, ok := storageData[key]; ok {
			if err := bw.WriteStorageFile(fm.Kind, fm.Path, data); err != nil {
				return err
			}
		}
	}
	return bw.Close()
}

// ensureMetricAccountsPortable rejects migration instead of silently dropping
// central public credentials or reports that reference them. A migrated node is
// normalized to tenant-owned metric accounts and cannot execute tenant_id=0
// credentials, so the operator must first switch the organization and resolve
// historical public-account evidence explicitly.
func (s *ExportService) ensureMetricAccountsPortable(tenantIDs []int64) error {
	var managed int64
	if err := s.db.Table("organizations").
		Where("id IN ? AND metric_account_source = ?", tenantIDs, "platform").
		Count(&managed).Error; err != nil {
		return fmt.Errorf("export: 校验 AI 测评账号来源失败: %w", err)
	}
	if managed > 0 {
		return errors.New("export: 企业正在使用平台托管 AI 测评账号，独立节点不支持该来源，请先切换为企业账号")
	}
	var publicRefs int64
	if err := s.db.Table("metric_queries AS q").
		Joins("INNER JOIN platform_accounts AS a ON a.id = q.account_id AND a.tenant_id = 0 AND a.is_public_pool = 1").
		Where("q.tenant_id IN ?", tenantIDs).
		Count(&publicRefs).Error; err != nil {
		return fmt.Errorf("export: 校验历史公共账号测评记录失败: %w", err)
	}
	if publicRefs > 0 {
		return errors.New("export: 存在引用平台公共账号的历史测评记录，无法安全迁移到独立节点")
	}
	return nil
}

// decryptSecretForExport handles the AAD-bound platform account credential
// introduced by desktop-login-v1. Tenant migration remaps tenant/account IDs,
// so the source AAD cannot be retained. Export the authenticated plaintext and
// deliberately downgrade the migrated row metadata to legacy v1; the importer
// then encrypts it with its own master key and the next successful login lazily
// upgrades it to v2 with the destination IDs.
func (s *ExportService) decryptSecretForExport(spec TableSpec, secretColumn string, row map[string]any, cipherText string) ([]byte, error) {
	if spec.Table == "platform_accounts" && secretColumn == "cookies_cipher" {
		schemaVersion, schemaOK := toInt64(row["bundle_schema_version"])
		credentialVersion, versionOK := toInt64(row["credential_version"])
		if schemaOK && versionOK && schemaVersion >= 2 && credentialVersion > 0 {
			tenantID, tenantOK := toInt64(row["tenant_id"])
			accountID, accountOK := toInt64(row["id"])
			if !tenantOK || !accountOK {
				return nil, errors.New("platform account AAD identifiers are invalid")
			}
			account := &platformaccount.Account{
				ID: accountID, TenantID: tenantID, PlatformCode: toStr(row["platform_code"]),
				CookiesCipher: cipherText, CredentialVersion: uint64(credentialVersion),
				BundleSchemaVersion: int(schemaVersion),
			}
			bundle, err := platformaccount.NewService(nil, s.cipher).DecodeCredentialBundle(account)
			if err != nil {
				return nil, err
			}
			plain, err := json.Marshal(bundle)
			if err != nil {
				return nil, err
			}
			row["credential_version"] = int64(0)
			row["bundle_schema_version"] = int64(1)
			return plain, nil
		}
	}
	return s.cipher.Decrypt(cipherText)
}

// buildWhere 构造某表的过滤条件 + 参数。返回 ("", nil) 表示无数据应跳过。
func (s *ExportService) buildWhere(spec TableSpec, tenantIDs []int64, exportedPKs map[string][]any) (string, []any) {
	var col string
	var inArgs []any
	if spec.TenantCol != "" {
		col = spec.TenantCol
		inArgs = int64sToAny(tenantIDs)
	} else {
		// 子表:按父表已导出 PK 过滤
		col = spec.ParentCol
		inArgs = exportedPKs[spec.ParentTable]
	}
	inClause, args := buildInClause(inArgs)
	if inClause == "" {
		return "", nil
	}
	where := fmt.Sprintf("`%s` IN %s", col, inClause)
	if spec.Filter != "" {
		where += " AND (" + spec.Filter + ")"
	}
	return where, args
}

// collectStorage 把本表行里 storage 列引用的文件读进 storageData(去重),并登记 manifest。
func (s *ExportService) collectStorage(table string, rows []map[string]any, storageData map[string][]byte, seen map[string]bool, man *Manifest) {
	cols, ok := storageColumns[table]
	if !ok {
		return
	}
	for _, row := range rows {
		for _, sc := range cols {
			relPath, absPath := s.resolveStoragePath(sc.Kind, toStr(row[sc.Col]))
			if relPath == "" {
				continue
			}
			key := sc.Kind + "/" + relPath
			if seen[key] {
				continue
			}
			seen[key] = true
			data, err := os.ReadFile(absPath)
			if err != nil {
				man.UnresolvedLog = append(man.UnresolvedLog,
					fmt.Sprintf("storage 文件缺失,未随包: %s (%s.%s)", absPath, table, sc.Col))
				continue
			}
			storageData[key] = data
			man.Storage = append(man.Storage, FileMeta{Kind: sc.Kind, Path: relPath, Size: int64(len(data)), SHA256: sha256Hex(data)})
		}
	}
}

// resolveStoragePath 把列里的路径/URL 解析成 (相对root路径, 绝对磁盘路径)。无法解析返回 ("","")。
func (s *ExportService) resolveStoragePath(kind, raw string) (string, string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", ""
	}
	switch kind {
	case StorageMetric:
		// metric 截图 screenshot_path 是相对截图根目录的相对路径
		rel := filepath.Clean(strings.TrimPrefix(raw, "/"))
		if strings.HasPrefix(rel, "..") {
			return "", ""
		}
		return filepath.ToSlash(rel), filepath.Join(s.metricShotRoot, rel)
	case StorageUploads:
		// uploads 列可能是 "/uploads/xxx" 或 "uploads/xxx" 或完整 URL "http(s)://host/uploads/xxx"
		idx := strings.Index(raw, "/uploads/")
		var rel string
		switch {
		case idx >= 0:
			rel = raw[idx+len("/uploads/"):]
		case strings.HasPrefix(raw, "uploads/"):
			rel = strings.TrimPrefix(raw, "uploads/")
		default:
			return "", "" // 非本地 uploads(外链等),不随包
		}
		rel = filepath.Clean(rel)
		if rel == "." || strings.HasPrefix(rel, "..") {
			return "", ""
		}
		return filepath.ToSlash(rel), filepath.Join(s.uploadsDir, rel)
	default:
		return "", ""
	}
}
