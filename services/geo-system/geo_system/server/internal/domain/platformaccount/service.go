// Package platformaccount 管理企业的多平台发布账号。
//
// 账号配置分级存储:
//   - cookies_cipher:          AES-256-GCM(JSON.Marshal(CookieBundle))
//   - sensitive_config_cipher: AES-256-GCM(JSON.Marshal(map[string]string))
//   - extra_config:            纯文本 JSON(非敏感发布参数,保留前端可读编辑)
//
// 隔离:
//   - scoped(tenantID) 强制 SQL WHERE tenant_id
//   - handler 层 portal 强 cl.TenantID
package platformaccount

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	"github.com/yuanxujie/geo-system/internal/pkg/crypto"
)

const (
	StatusUnknown = "unknown"
	StatusHealthy = "healthy"
	StatusExpired = "expired"
	StatusBanned  = "banned"
)

var (
	// ErrCredentialConflict 表示账号凭据已被另一登录会话更新，旧候选不得覆盖新凭据。
	ErrCredentialConflict = errors.New("credential_conflict")
	// ErrPlatformSubjectMismatch 表示候选凭据属于另一个第三方账号。
	ErrPlatformSubjectMismatch = errors.New("platform_subject_mismatch")
)

// Account GORM 模型(对应 platform_accounts 表)。
//
// IsPublicPool 为 1 时表示账号由超管池维护(企业用户选用时发布需审核)。
// PublishKind 区分发布手段:browser=浏览器模拟,api=第三方 API 对接。
type Account struct {
	ID           int64  `gorm:"primaryKey" json:"id"`
	TenantID     int64  `gorm:"not null" json:"tenant_id"`
	PlatformCode string `gorm:"size:40;not null" json:"platform_code"`
	// DouyinGroupID ties the image/text and article entries to one physical login.
	// Zero keeps legacy and unrelated platform accounts independent.
	DouyinGroupID         int64           `gorm:"not null;default:0;index" json:"-"`
	AccountName           string          `gorm:"size:120;not null" json:"account_name"`
	IsPublicPool          int8            `gorm:"not null;default:0" json:"is_public_pool"`
	PublishKind           string          `gorm:"size:20;not null;default:'browser'" json:"publish_kind"`
	LoginName             string          `gorm:"size:120;not null;default:''" json:"login_name"`
	CookiesCipher         string          `gorm:"type:mediumtext;not null" json:"-"`
	SensitiveConfigCipher string          `gorm:"type:mediumtext" json:"-"`
	ExtraConfig           json.RawMessage `gorm:"type:json" json:"extra_config,omitempty"`
	// SensitiveConfig 只是给门户的存在状态，绝不包含明文。gorm:"-" 防止误落库。
	SensitiveConfig   map[string]SensitiveValueState `gorm:"-" json:"sensitive_config,omitempty"`
	Status            string                         `gorm:"size:20;not null;default:'unknown'" json:"status"`
	DailyPublishLimit int                            `gorm:"not null;default:10" json:"daily_publish_limit"` // 自媒体每日发布上限:默认10篇/天,0=不限,>0=当天最多几篇(按北京时区当日计);仅自媒体账号生效
	LastCheckAt       *time.Time                     `json:"last_check_at,omitempty"`
	LastCheckNote     string                         `gorm:"size:500;not null;default:''" json:"last_check_note"`
	// LastSubmitStartedAt 是最终不可逆提交开始的持久时间戳，只供发布限流使用。
	LastSubmitStartedAt       *time.Time       `json:"-"`
	CreatedBy                 int64            `gorm:"not null;default:0" json:"created_by"`
	CredentialVersion         uint64           `gorm:"not null;default:0" json:"credential_version"`
	ManualCredentialUpdatedAt *time.Time       `json:"-"`
	MetricRefreshRevision     uint64           `gorm:"not null;default:0" json:"-"`
	PlatformSubjectHash       string           `gorm:"size:64;not null;default:''" json:"-"`
	BundleSchemaVersion       int              `gorm:"not null;default:1" json:"bundle_schema_version"`
	CreatedAt                 time.Time        `json:"created_at"`
	UpdatedAt                 time.Time        `json:"updated_at"`
	DeletedAt                 gorm.DeletedAt   `gorm:"index" json:"-"`
	LastProbe                 *AnswerProbeInfo `gorm:"-" json:"last_probe,omitempty"`
}

// AnswerProbeInfo is the latest operator canary question result, without its
// question, answer, or any account credential.
type AnswerProbeInfo struct {
	Status        string    `json:"status"`
	FailureReason string    `json:"failure_reason,omitempty"`
	CheckedAt     time.Time `json:"checked_at"`
}

// SensitiveValueState 是敏感参数唯一允许返回给门户的形态。
// 不提供 value/preview/length，避免电话、地址等通过响应侧信道泄漏。
type SensitiveValueState struct {
	HasValue bool `json:"has_value"`
}

func (Account) TableName() string { return "platform_accounts" }

// ListOpts 列表查询。
//
// PlatformCodes 可选;非空时强制 WHERE platform_code IN (...)。
// 用于"只看发布平台账号"这种需要按 publishrule 范围二次过滤的场景 — 避免
// metric 扫码登录写入的豆包/DeepSeek 等 AI 测评账号污染文章发布的账号下拉。
type ListOpts struct {
	TenantID int64
	// CreatedBy 非 nil 时只返回该用户创建的账号。Portal 普通成员用此字段做账号级隔离；
	// nil 保持租户管理员和既有调用方的租户全量视图。
	CreatedBy     *int64
	PlatformCode  string
	PlatformCodes []string
	Status        string
	Keyword       string
	Page          int
	PageSize      int
}

// Service 平台账号域服务。
type Service struct {
	db     *gorm.DB
	cipher *crypto.Cipher
}

func NewService(db *gorm.DB, c *crypto.Cipher) *Service {
	return &Service{db: db, cipher: c}
}

func (s *Service) scoped(tenantID int64) *gorm.DB {
	return s.db.Where("tenant_id = ?", tenantID)
}

// NamesByIDs 跨租户批量取账号显示名(发布记录列表用)。
//
// 跨租户:adminG/portalG 调用方各自负责把 tenantID 过滤好后再做权限断言。
// portal 端 PublishHandler 传入本租户 record 的 account_id 集合即可,
// 因为 record.tenant_id == account.tenant_id(发布前已 tenant 校验)。
//
// 返回 map 不含的 id 表示账号已删除或被超管池移除,前端按 id 兜底展示。
func (s *Service) NamesByIDs(ids []int64) (map[int64]string, error) {
	if len(ids) == 0 {
		return map[int64]string{}, nil
	}
	type row struct {
		ID          int64
		AccountName string
		LoginName   string
	}
	var rows []row
	if err := s.db.Unscoped().Model(&Account{}).
		Select("id, account_name, login_name").Where("id IN ?", ids).Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make(map[int64]string, len(rows))
	for _, r := range rows {
		switch {
		case r.AccountName != "":
			out[r.ID] = r.AccountName
		case r.LoginName != "":
			out[r.ID] = r.LoginName
		}
	}
	return out, nil
}

// MetricNamesByIDsForViewer resolves current account remarks for a tenant's
// task detail. Only that tenant's accounts, the internal operator's accounts,
// and legacy public-pool accounts can be named; soft-deleted accounts remain
// identifiable in historical results.
func (s *Service) MetricNamesByIDsForViewer(viewerTenantID, operatorOrgID int64, ids []int64) (map[int64]string, error) {
	out := make(map[int64]string)
	if viewerTenantID <= 0 || len(ids) == 0 {
		return out, nil
	}
	type row struct {
		ID          int64
		AccountName string
	}
	var rows []row
	scope := "id IN ? AND ((tenant_id = ? AND is_public_pool = 0) OR (tenant_id = 0 AND is_public_pool = 1)"
	args := []any{ids, viewerTenantID}
	if operatorOrgID > 0 {
		scope += " OR (tenant_id = ? AND is_public_pool = 0)"
		args = append(args, operatorOrgID)
	}
	scope += ")"
	err := s.db.Unscoped().Model(&Account{}).
		Select("id, account_name").Where(scope, args...).Find(&rows).Error
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		if name := strings.TrimSpace(r.AccountName); name != "" {
			out[r.ID] = name
		}
	}
	return out, nil
}

// MetricAccountIdentity contains only the identifiers an enterprise administrator
// may use to match a metric result to the operator's account list. Credentials,
// proxy details and the platform subject hash are deliberately excluded.
type MetricAccountIdentity struct {
	AccountName string
	LoginName   string
	Source      string
}

// MetricLoginIdentifier excludes the unambiguous cookie-domain placeholder
// written by older metric Cookie imports. A leading-dot domain is not a login
// identifier; keep real saved names, phone numbers and email addresses intact.
func MetricLoginIdentifier(raw string) string {
	name := strings.TrimSpace(raw)
	if strings.HasPrefix(name, ".") && strings.Count(name, ".") >= 2 &&
		!strings.ContainsAny(name, "@ /:") {
		return ""
	}
	return name
}

func (s *Service) MetricIdentitiesByIDsForViewer(viewerTenantID, operatorOrgID int64, ids []int64) (map[int64]MetricAccountIdentity, error) {
	out := make(map[int64]MetricAccountIdentity)
	if viewerTenantID <= 0 || len(ids) == 0 {
		return out, nil
	}
	type row struct {
		ID           int64
		TenantID     int64
		IsPublicPool int8
		AccountName  string
		LoginName    string
	}
	var rows []row
	scope := "id IN ? AND ((tenant_id = ? AND is_public_pool = 0) OR (tenant_id = 0 AND is_public_pool = 1)"
	args := []any{ids, viewerTenantID}
	if operatorOrgID > 0 {
		scope += " OR (tenant_id = ? AND is_public_pool = 0)"
		args = append(args, operatorOrgID)
	}
	scope += ")"
	if err := s.db.Unscoped().Model(&Account{}).
		Select("id, tenant_id, is_public_pool, account_name, login_name").Where(scope, args...).Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, r := range rows {
		source := "enterprise"
		if r.TenantID != viewerTenantID || r.IsPublicPool == 1 {
			source = "platform"
		}
		out[r.ID] = MetricAccountIdentity{
			AccountName: strings.TrimSpace(r.AccountName),
			LoginName:   MetricLoginIdentifier(r.LoginName),
			Source:      source,
		}
	}
	return out, nil
}

// SaveInput 新建/更新参数。
//
// ID=0  → 新建:CookieJSON 必填(可为空 bundle 但要有 domain)。
// ID>0  → 更新:CookieJSON 为空 = 不修改 cookies。
type SaveInput struct {
	ID           int64
	TenantID     int64
	PlatformCode string
	AccountName  string
	IsPublicPool int8
	PublishKind  string
	LoginName    string
	CookieJSON   string // 由前端 / Login() 调用产出
	// CookieDefaultDomain 平台主域(如 "https://baijiahao.baidu.com");仅"粘贴 Cookie"路径用,
	// 给 document.cookie/单 token 等无 per-cookie 域名的来源兜底,否则注入侧会丢弃整条。空=不兜底。
	CookieDefaultDomain string
	ExtraConfig         json.RawMessage
	CreatedBy           int64
}

// AvailableForTenant 列出对租户可用的账号:
//   - 本企业自有账号(tenant_id = tenantID)
//   - 平台公共账号池(tenant_id=0 且 is_public_pool=1)
//
// 用于发布前的账号选择(企业用户)。返回结果不含 cookies。
func (s *Service) AvailableForTenant(tenantID int64, platformCode string) ([]Account, error) {
	if tenantID <= 0 {
		return nil, errors.New("tenant_id required")
	}
	q := s.db.Model(&Account{}).Where(
		"(tenant_id = ?) OR (tenant_id = 0 AND is_public_pool = 1)", tenantID,
	)
	if platformCode != "" {
		q = q.Where("platform_code = ?", platformCode)
	}
	var rows []Account
	if err := q.Order("is_public_pool ASC, id DESC").Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// Save 新建或更新账号。
//
// 允许 TenantID=0(超管维护的公共池),前提是 IsPublicPool=1。
func (s *Service) Save(in SaveInput) (*Account, error) {
	if in.TenantID < 0 {
		return nil, errors.New("tenant_id must be >= 0")
	}
	if in.TenantID == 0 && in.IsPublicPool != 1 {
		return nil, errors.New("tenant_id=0 仅用于平台公共池(is_public_pool=1)")
	}
	in.PlatformCode = strings.TrimSpace(in.PlatformCode)
	in.AccountName = strings.TrimSpace(in.AccountName)
	if in.PlatformCode == "" || in.AccountName == "" {
		return nil, errors.New("platform_code and account_name required")
	}

	a := &Account{
		ID:           in.ID,
		TenantID:     in.TenantID,
		PlatformCode: in.PlatformCode,
		AccountName:  in.AccountName,
		IsPublicPool: in.IsPublicPool,
		PublishKind:  defaultPublishKind(in.PublishKind),
		LoginName:    in.LoginName,
		ExtraConfig:  in.ExtraConfig,
		Status:       StatusUnknown,
		CreatedBy:    in.CreatedBy,
	}
	var expectedCredentialVersion *uint64

	switch {
	case in.CookieJSON != "":
		now := time.Now()
		a.ManualCredentialUpdatedAt = &now
		// 智能解析:接受 CookieBundle 对象 / Cookie-Editor 数组 / snake_case 数组。
		// 解析完用 json.Marshal 回写规范 CookieBundle JSON,保证下游 GetWithCookies
		// 一定能 unmarshal,不会因为用户粘了浏览器扩展数组就在发布时炸。
		cb, err := platform.ParseCookieInputForPlatform([]byte(in.CookieJSON), in.CookieDefaultDomain)
		if err != nil {
			return nil, fmt.Errorf("invalid cookie input: %w", err)
		}
		if in.ID == 0 {
			// 新建的手工 Cookie 账号保持 v1/无 AAD，账号自增 ID 生成前无法绑定 AAD。
			// 首次成功重登时会通过候选提交器惰性升级到 Bundle v2。
			canonical, err := json.Marshal(cb)
			if err != nil {
				return nil, fmt.Errorf("re-marshal cookie bundle: %w", err)
			}
			ct, err := s.cipher.Encrypt(canonical)
			if err != nil {
				return nil, err
			}
			a.CookiesCipher = ct
			break
		}

		// 已有 v2 账号不能把无 AAD 密文写回、同时保留 v2 元数据，否则后续所有读取
		// 都会按 AAD 解密失败。手工替换也递增版本并绑定新 AAD，使并发中的旧登录会话
		// 无法覆盖本次更新。由于粘贴 Cookie 无法证明第三方稳定身份，清空身份摘要。
		var old Account
		if err := s.scoped(in.TenantID).
			Select("id", "platform_code", "credential_version").First(&old, in.ID).Error; err != nil {
			return nil, err
		}
		if old.PlatformCode != in.PlatformCode {
			return nil, errors.New("platform_code cannot be changed for an existing account")
		}
		expectedCredentialVersion = &old.CredentialVersion
		newVersion := old.CredentialVersion + 1
		if cb.SchemaVersion < 2 {
			cb.SchemaVersion = 2
		}
		canonical, err := json.Marshal(cb)
		if err != nil {
			return nil, fmt.Errorf("re-marshal cookie bundle: %w", err)
		}
		ct, err := s.cipher.EncryptWithAAD(canonical, credentialAAD(in.TenantID, in.ID, in.PlatformCode, newVersion))
		if err != nil {
			return nil, err
		}
		a.CookiesCipher = ct
		a.CredentialVersion = newVersion
		a.BundleSchemaVersion = cb.SchemaVersion
		a.PlatformSubjectHash = ""
	case in.ID != 0:
		// 编辑场景未传 cookies → 沿用旧密文
		var old Account
		if err := s.scoped(in.TenantID).
			Select("platform_code", "cookies_cipher", "status", "credential_version", "bundle_schema_version", "platform_subject_hash", "manual_credential_updated_at", "metric_refresh_revision").
			First(&old, in.ID).Error; err != nil {
			return nil, err
		}
		if old.PlatformCode != in.PlatformCode {
			return nil, errors.New("platform_code cannot be changed for an existing account")
		}
		expectedCredentialVersion = &old.CredentialVersion
		a.CookiesCipher = old.CookiesCipher
		a.Status = old.Status
		a.CredentialVersion = old.CredentialVersion
		a.BundleSchemaVersion = old.BundleSchemaVersion
		a.PlatformSubjectHash = old.PlatformSubjectHash
		a.ManualCredentialUpdatedAt = old.ManualCredentialUpdatedAt
		a.MetricRefreshRevision = old.MetricRefreshRevision
	default:
		// 新建但未给 cookies → 允许,落空字符串(表必填,加密一个空 JSON object)
		ct, err := s.cipher.Encrypt([]byte("{}"))
		if err != nil {
			return nil, err
		}
		a.CookiesCipher = ct
	}

	a.UpdatedAt = time.Now()

	// 防越权:更新时强制 WHERE tenant_id。
	// 不用 gorm.Save:Save 是全字段 upsert,会把 a.DeletedAt 零值写成 NULL,
	// 软删账号被意外"复活"。用 Updates 仅写指定字段。
	if a.ID > 0 {
		updates := map[string]any{
			"platform_code":  a.PlatformCode,
			"account_name":   a.AccountName,
			"is_public_pool": a.IsPublicPool,
			"publish_kind":   a.PublishKind,
			"login_name":     a.LoginName,
			"extra_config":   a.ExtraConfig,
			"updated_at":     a.UpdatedAt,
		}
		if in.CookieJSON != "" {
			updates["cookies_cipher"] = a.CookiesCipher
			updates["credential_version"] = a.CredentialVersion
			updates["bundle_schema_version"] = a.BundleSchemaVersion
			updates["platform_subject_hash"] = a.PlatformSubjectHash
			updates["status"] = a.Status
			updates["manual_credential_updated_at"] = a.ManualCredentialUpdatedAt
			updates["metric_refresh_revision"] = uint64(0)
		}
		q := s.scoped(in.TenantID).Model(&Account{}).Where("id = ?", a.ID)
		if expectedCredentialVersion != nil {
			q = q.Where("credential_version = ?", *expectedCredentialVersion)
		}
		res := q.Updates(updates)
		if res.Error != nil {
			return nil, res.Error
		}
		if res.RowsAffected != 1 {
			return nil, ErrCredentialConflict
		}
		// 重新载入,把 created_at 等数据库托管字段读回内存。
		return s.Get(in.TenantID, a.ID)
	}
	a.CreatedAt = time.Now()
	if err := s.db.Create(a).Error; err != nil {
		return nil, err
	}
	return a, nil
}

// SaveInTx performs Save on the caller's transaction. It exists for domain
// workflows whose authorization decision and credential mutation must share a
// single database lock/commit boundary.
func (s *Service) SaveInTx(tx *gorm.DB, in SaveInput) (*Account, error) {
	if tx == nil {
		return nil, errors.New("transaction required")
	}
	return (&Service{db: tx, cipher: s.cipher}).Save(in)
}

// Get 单查(强 tenant 隔离)。
func (s *Service) Get(tenantID, id int64) (*Account, error) {
	var a Account
	if err := s.scoped(tenantID).First(&a, id).Error; err != nil {
		return nil, err
	}
	return &a, nil
}

// GetPublic 读取中心公共池账号。即使历史数据里存在 tenant_id=0 的其它内部账号，
// 也必须同时满足 is_public_pool=1，避免公共池管理接口越界操作。
func (s *Service) GetPublic(id int64) (*Account, error) {
	if id <= 0 {
		return nil, errors.New("account_id required")
	}
	var a Account
	if err := s.db.Where("tenant_id = 0 AND is_public_pool = 1").First(&a, id).Error; err != nil {
		return nil, err
	}
	return &a, nil
}

// GetWithCookies 给 metric 等"租户私有账号"场景调用:取账号 + 解密 cookies。
// 强 tenant 隔离 — 公共池账号(tenant_id=0)用此方法拿不到。
func (s *Service) GetWithCookies(tenantID, id int64) (*Account, *platform.CookieBundle, error) {
	a, err := s.Get(tenantID, id)
	if err != nil {
		return nil, nil, err
	}
	plain, err := s.decryptCredentialBundle(a)
	if err != nil {
		return a, nil, fmt.Errorf("decrypt cookies: %w", err)
	}
	var cb platform.CookieBundle
	if err := json.Unmarshal(plain, &cb); err != nil {
		return a, nil, fmt.Errorf("unmarshal cookies: %w", err)
	}
	return a, &cb, nil
}

// ListMetricCandidates returns only accounts eligible for metric execution from
// one explicitly selected source. publicPool=false is the tenant's private
// account set; publicPool=true is the central tenant_id=0 public pool. The two
// scopes are intentionally disjoint so a configuration change can never fall
// back across credential owners.
func (s *Service) ListMetricCandidates(tenantID int64, platformCode string, publicPool bool) ([]Account, error) {
	if tenantID <= 0 || strings.TrimSpace(platformCode) == "" {
		return nil, errors.New("tenant_id and platform_code required")
	}
	q := s.db.Model(&Account{}).Where("platform_code = ?", strings.TrimSpace(platformCode))
	if publicPool {
		q = q.Where("tenant_id = 0 AND is_public_pool = 1")
	} else {
		q = q.Where("tenant_id = ? AND is_public_pool = 0", tenantID)
	}
	var rows []Account
	if err := q.Order("id DESC").Find(&rows).Error; err != nil {
		return nil, err
	}
	eligible := make([]Account, 0, len(rows))
	for i := range rows {
		a := &rows[i]
		if a.Status != StatusHealthy && a.Status != StatusUnknown {
			continue
		}
		bundle, err := s.DecodeCredentialBundle(a)
		if err != nil || !metricCredentialPresent(bundle) {
			continue
		}
		eligible = append(eligible, *a)
	}
	return eligible, nil
}

// ListOperatorMetricCandidates reads the existing GEO checkup account owner,
// not the old tenant_id=0 public-pool rows. Only confirmed healthy credentials
// are eligible to run a managed enterprise metric task.
func (s *Service) ListOperatorMetricCandidates(operatorOrgID int64, platformCode string) ([]Account, error) {
	if operatorOrgID <= 0 || strings.TrimSpace(platformCode) == "" {
		return nil, errors.New("operator_org_id and platform_code required")
	}
	if err := s.requireInternalOperatorOrg(operatorOrgID); err != nil {
		return nil, err
	}
	var rows []Account
	if err := s.db.Model(&Account{}).
		Where("tenant_id = ? AND is_public_pool = 0 AND platform_code = ? AND status = ?", operatorOrgID, strings.TrimSpace(platformCode), StatusHealthy).
		Order("id DESC").Find(&rows).Error; err != nil {
		return nil, err
	}
	eligible := make([]Account, 0, len(rows))
	for i := range rows {
		bundle, err := s.DecodeCredentialBundle(&rows[i])
		if err == nil && metricCredentialPresent(bundle) {
			eligible = append(eligible, rows[i])
		}
	}
	return eligible, nil
}

func (s *Service) requireInternalOperatorOrg(operatorOrgID int64) error {
	var count int64
	if err := s.db.Model(&tenant.Organization{}).
		Where("id = ? AND org_type = ?", operatorOrgID, "internal").Count(&count).Error; err != nil {
		return err
	}
	if count != 1 {
		return errors.New("operator organization is not internal")
	}
	return nil
}

func metricCredentialPresent(bundle *platform.CookieBundle) bool {
	if bundle == nil {
		return false
	}
	if len(bundle.Cookies) > 0 || len(bundle.LocalStorage) > 0 || len(bundle.SessionStorage) > 0 || len(bundle.Extra) > 0 {
		return true
	}
	for _, origin := range bundle.Origins {
		if len(origin.LocalStorage) > 0 || len(origin.SessionStorage) > 0 {
			return true
		}
	}
	return false
}

// MetricCredentialPresent checks whether a decoded metric account has any
// usable cookie or web-storage material before a browser question is sent.
func MetricCredentialPresent(bundle *platform.CookieBundle) bool {
	return metricCredentialPresent(bundle)
}

// GetWithCookiesForMetricExecution resolves a persisted metric query account.
// It accepts only the tenant's private metric account or a strict central public
// pool row. Portal account-management paths must continue using GetWithCookies.
func (s *Service) GetWithCookiesForMetricExecution(tenantID, id int64) (*Account, *platform.CookieBundle, error) {
	if tenantID <= 0 || id <= 0 {
		return nil, nil, errors.New("tenant_id and account_id required")
	}
	var a Account
	err := s.db.Model(&Account{}).Where("id = ?", id).
		Where("(tenant_id = ? AND is_public_pool = 0) OR (tenant_id = 0 AND is_public_pool = 1)", tenantID).
		First(&a).Error
	if err != nil {
		return nil, nil, err
	}
	bundle, err := s.DecodeCredentialBundle(&a)
	if err != nil {
		return &a, nil, fmt.Errorf("decrypt cookies: %w", err)
	}
	return &a, bundle, nil
}

// GetMetaForMetricExecution 仅校验并读取测评账号路由所需的元数据(不含 cookies_cipher 解密),
// 供调度器每 3s 准入预检批量对齐代理由此避免未抢占槽位前的 N+1 AES-GCM 解密开销。
func (s *Service) GetMetaForMetricExecution(tenantID, id int64) (*Account, error) {
	if tenantID <= 0 || id <= 0 {
		return nil, errors.New("tenant_id and account_id required")
	}
	var a Account
	err := s.db.Model(&Account{}).
		Select("id", "tenant_id", "platform_code", "account_name", "is_public_pool", "publish_kind", "login_name", "status", "last_check_at", "credential_version", "bundle_schema_version").
		Where("id = ? AND ((tenant_id = ? AND is_public_pool = 0) OR (tenant_id = 0 AND is_public_pool = 1))", id, tenantID).
		First(&a).Error
	if err != nil {
		return nil, err
	}
	return &a, nil
}

func (s *Service) GetMetaForMetricExecutionFromOperator(tenantID, id, operatorOrgID int64) (*Account, error) {
	if tenantID <= 0 || id <= 0 || operatorOrgID <= 0 {
		return nil, errors.New("tenant_id, account_id and operator_org_id required")
	}
	if err := s.requireInternalOperatorOrg(operatorOrgID); err != nil {
		return nil, err
	}
	var a Account
	err := s.db.Model(&Account{}).
		Select("id", "tenant_id", "platform_code", "account_name", "is_public_pool", "publish_kind", "login_name", "status", "last_check_at", "credential_version", "bundle_schema_version").
		Where("id = ?", id).
		Where("(tenant_id = ? AND is_public_pool = 0) OR (tenant_id = 0 AND is_public_pool = 1) OR (tenant_id = ? AND is_public_pool = 0)", tenantID, operatorOrgID).
		First(&a).Error
	if err != nil {
		return nil, err
	}
	return &a, nil
}

// GetWithCookiesForMetricExecutionFromOperator additionally allows a persisted
// query to read a credential owned by the exact central GEO checkup workspace.
// Private and historical public-pool rows remain readable for old tasks. The
// caller-provided owner is checked against organizations before authorization.
func (s *Service) GetWithCookiesForMetricExecutionFromOperator(tenantID, id, operatorOrgID int64) (*Account, *platform.CookieBundle, error) {
	if tenantID <= 0 || id <= 0 || operatorOrgID <= 0 {
		return nil, nil, errors.New("tenant_id, account_id and operator_org_id required")
	}
	if err := s.requireInternalOperatorOrg(operatorOrgID); err != nil {
		return nil, nil, err
	}
	var a Account
	err := s.db.Model(&Account{}).Where("id = ?", id).
		Where("(tenant_id = ? AND is_public_pool = 0) OR (tenant_id = 0 AND is_public_pool = 1) OR (tenant_id = ? AND is_public_pool = 0)", tenantID, operatorOrgID).
		First(&a).Error
	if err != nil {
		return nil, nil, err
	}
	bundle, err := s.DecodeCredentialBundle(&a)
	if err != nil {
		return &a, nil, fmt.Errorf("decrypt cookies: %w", err)
	}
	return &a, bundle, nil
}

// IsOperatorMetricAccount recognizes only an account in the existing internal
// GEO checkup workspace; it does not classify the legacy public pool as new
// managed credentials.
func (s *Service) IsOperatorMetricAccount(operatorOrgID, id int64) (bool, error) {
	if operatorOrgID <= 0 || id <= 0 {
		return false, nil
	}
	if err := s.requireInternalOperatorOrg(operatorOrgID); err != nil {
		return false, err
	}
	var count int64
	err := s.db.Model(&Account{}).Where("id = ? AND tenant_id = ? AND is_public_pool = 0", id, operatorOrgID).Count(&count).Error
	return count == 1, err
}

// PublicMetricAccountIDs identifies historical queries that reference a central
// public-pool credential. Callers use this actual row ownership rather than the
// organization's current setting, so switching back to tenant mode cannot
// reveal old account/proxy identifiers.
func (s *Service) PublicMetricAccountIDs(ids []int64) (map[int64]bool, error) {
	out := make(map[int64]bool)
	if len(ids) == 0 {
		return out, nil
	}
	var publicIDs []int64
	if err := s.db.Unscoped().Model(&Account{}).
		Where("id IN ? AND tenant_id = 0 AND is_public_pool = 1", ids).
		Pluck("id", &publicIDs).Error; err != nil {
		return nil, err
	}
	for _, id := range publicIDs {
		out[id] = true
	}
	return out, nil
}

// ManagedMetricAccountIDs redacts credentials in historical public-pool queries
// and current internal-operator queries regardless of the enterprise's present
// account-source setting. Soft-deleted accounts remain classified.
func (s *Service) ManagedMetricAccountIDs(ids []int64) (map[int64]bool, error) {
	return s.ManagedMetricAccountIDsForViewer(0, ids)
}

// ManagedMetricAccountIDsForViewer keeps operator-owned evidence available to
// that same internal workspace while hiding it from enterprise viewers. Legacy
// public-pool credentials are never owned by a positive tenant and stay hidden.
func (s *Service) ManagedMetricAccountIDsForViewer(viewerTenantID int64, ids []int64) (map[int64]bool, error) {
	out := make(map[int64]bool)
	if len(ids) == 0 {
		return out, nil
	}
	var managedIDs []int64
	err := s.db.Unscoped().Model(&Account{}).
		Where("id IN ? AND ((tenant_id = 0 AND is_public_pool = 1) OR (is_public_pool = 0 AND tenant_id <> ? AND tenant_id IN (SELECT id FROM organizations WHERE org_type = ?)))", ids, viewerTenantID, "internal").
		Pluck("id", &managedIDs).Error
	if err != nil {
		return nil, err
	}
	for _, id := range managedIDs {
		out[id] = true
	}
	return out, nil
}

// ReplaceCredentials 仅替换账号登录态并刷新健康状态。
// 手动浏览会话保存时使用,不会改动备注名、登录名、每日上限、发布方式或扩展配置。
func (s *Service) ReplaceCredentials(tenantID, id int64, bundle platform.CookieBundle, status, note string) error {
	return s.ReplaceCredentialsInTx(s.db, tenantID, id, bundle, status, note)
}

// ReplaceCredentialsInTx 与 ReplaceCredentials 相同,但使用调用方事务。
// 会话状态与账号凭据需要一起提交时由 selfmedia 服务调用。
func (s *Service) ReplaceCredentialsInTx(db *gorm.DB, tenantID, id int64, bundle platform.CookieBundle, status, note string) error {
	if tenantID <= 0 || id <= 0 {
		return errors.New("tenant_id and account_id required")
	}
	if db == nil {
		db = s.db
	}
	var current Account
	if err := db.Model(&Account{}).
		Select("id", "tenant_id", "platform_code", "credential_version", "platform_subject_hash").
		Where("tenant_id = ? AND id = ?", tenantID, id).First(&current).Error; err != nil {
		return err
	}
	_, err := s.CommitCredentialCandidateInTx(db, CommitCredentialCandidateInput{
		TenantID: tenantID, AccountID: id, PlatformCode: current.PlatformCode,
		ExpectedVersion: current.CredentialVersion, Bundle: bundle, Status: status, Note: note,
		PlatformSubjectHash: current.PlatformSubjectHash,
	})
	return err
}

// CommitCredentialCandidateInput 是桌面端候选凭据通过云端验活后的唯一提交入口。
// ExpectedVersion 在创建登录会话时快照，提交时使用 CAS 防止旧会话覆盖新凭据。
type CommitCredentialCandidateInput struct {
	TenantID            int64
	AccountID           int64
	PlatformCode        string
	ExpectedVersion     uint64
	Bundle              platform.CookieBundle
	Status              string
	Note                string
	PlatformSubjectHash string
	// AllowPublicPool permits an authenticated enterprise desktop-open session
	// to update the shared tenant_id=0 credential. The account row's actual
	// tenant remains authoritative for encryption AAD and the final CAS.
	AllowPublicPool bool
	// RequireVerifiedSubject makes a shared credential fail closed. A public
	// account must already have a stable subject binding and the candidate must
	// present the same identity; an arbitrary tenant may never establish the
	// first binding while opening the shared account.
	RequireVerifiedSubject bool
	// AllowUnverifiedSubject is reserved for the existing cloud-interactive
	// fallback. That flow cannot currently extract a stable platform subject;
	// when used it clears any prior subject binding instead of pretending the
	// new credential was identity-verified. Desktop handoff must leave this false.
	AllowUnverifiedSubject bool
}

// CommitCredentialCandidateInTx 原子替换候选凭据并递增版本。
// 调用方应在同一事务内把 desktop_login_sessions 置为 success。
func (s *Service) CommitCredentialCandidateInTx(db *gorm.DB, in CommitCredentialCandidateInput) (uint64, error) {
	if db == nil {
		db = s.db
	}
	if in.TenantID <= 0 || in.AccountID <= 0 || strings.TrimSpace(in.PlatformCode) == "" {
		return 0, errors.New("tenant_id, account_id and platform_code required")
	}
	var current Account
	q := db.Model(&Account{}).
		Select("id", "tenant_id", "platform_code", "is_public_pool", "cookies_cipher", "credential_version", "bundle_schema_version", "platform_subject_hash").
		Where("id = ? AND platform_code = ?", in.AccountID, in.PlatformCode)
	if in.AllowPublicPool {
		q = q.Where("(tenant_id = ? AND is_public_pool = 0) OR (tenant_id = 0 AND is_public_pool = 1)", in.TenantID)
	} else {
		q = q.Where("tenant_id = ? AND is_public_pool = 0", in.TenantID)
	}
	err := q.First(&current).Error
	if err != nil {
		return 0, err
	}
	if current.CredentialVersion != in.ExpectedVersion {
		return 0, ErrCredentialConflict
	}
	// 手动浏览/重登保存新凭据时若未显式携带 fingerprint_seed,自动继承旧 bundle 的稳定种子,防指纹突变。
	if strings.TrimSpace(in.Bundle.Extra["fingerprint_seed"]) == "" {
		if prev, decErr := s.DecodeCredentialBundle(&current); decErr == nil && prev != nil {
			if seed := strings.TrimSpace(prev.Extra["fingerprint_seed"]); seed != "" {
				if in.Bundle.Extra == nil {
					in.Bundle.Extra = map[string]string{}
				}
				in.Bundle.Extra["fingerprint_seed"] = seed
			}
		}
	}
	subjectValue, subjectChanged, err := resolveSubjectBinding(current.PlatformSubjectHash, in.PlatformSubjectHash,
		in.AllowUnverifiedSubject, in.RequireVerifiedSubject || current.IsPublicPool == 1)
	if err != nil {
		return 0, err
	}

	newVersion := in.ExpectedVersion + 1
	if in.Bundle.SchemaVersion < 2 {
		in.Bundle.SchemaVersion = 2
	}
	canonical, err := json.Marshal(in.Bundle)
	if err != nil {
		return 0, fmt.Errorf("marshal cookie bundle: %w", err)
	}
	cipherText, err := s.cipher.EncryptWithAAD(canonical, credentialAAD(current.TenantID, in.AccountID, in.PlatformCode, newVersion))
	if err != nil {
		return 0, err
	}
	updates := map[string]any{
		"cookies_cipher":               cipherText,
		"credential_version":           newVersion,
		"manual_credential_updated_at": time.Now(),
		"metric_refresh_revision":      uint64(0),
		"bundle_schema_version":        in.Bundle.SchemaVersion,
		"status":                       in.Status,
		"last_check_at":                time.Now(),
		"last_check_note":              in.Note,
		"updated_at":                   time.Now(),
	}
	if subjectChanged {
		updates["platform_subject_hash"] = subjectValue
	}
	res := db.Model(&Account{}).
		Where("tenant_id = ? AND id = ? AND platform_code = ? AND is_public_pool = ? AND credential_version = ?",
			current.TenantID, in.AccountID, in.PlatformCode, current.IsPublicPool, in.ExpectedVersion).
		Updates(updates)
	if res.Error != nil {
		return 0, res.Error
	}
	if res.RowsAffected == 0 {
		return 0, ErrCredentialConflict
	}
	return newVersion, nil
}

// RefreshMetricSessionBundle 被动写回一次成功问询期间平台滑动续期后的 Cookie/Storage。
//
// 关键不变量:
//   - 仅当 credential_version 仍等于本次执行开始时的 expectedVersion 时才 CAS 写回；若期间管理员已手工重登
//     或替换凭据(credential_version 递增)，本函数静默放弃，绝不拿旧会话覆盖新凭据。
//   - 保持 credential_version 不变(重加密仍绑定当前 AAD)，使常驻浏览器池内的热上下文不被误判失效驱逐，
//     同时也不影响同账号其它在途/排队查询的凭据版本守卫。
func (s *Service) RefreshMetricSessionBundle(accountID int64, expectedVersion, expectedRevision uint64, bundle platform.CookieBundle) (bool, error) {
	if accountID <= 0 || (len(bundle.Cookies) == 0 && len(bundle.LocalStorage) == 0 && len(bundle.SessionStorage) == 0 && len(bundle.Origins) == 0) {
		return false, nil
	}
	var current Account
	if err := s.db.Model(&Account{}).
		Select("id", "tenant_id", "platform_code", "cookies_cipher", "credential_version", "metric_refresh_revision", "bundle_schema_version").
		Where("id = ?", accountID).First(&current).Error; err != nil {
		return false, err
	}
	if current.CredentialVersion != expectedVersion || current.MetricRefreshRevision != expectedRevision {
		return false, nil
	}
	// 继承旧 bundle 里的固定元数据(尤其是 fingerprint_seed),防止续期回写丢失稳定指纹种子。
	if prev, decErr := s.DecodeCredentialBundle(&current); decErr == nil && prev != nil && len(prev.Extra) > 0 {
		if bundle.Extra == nil {
			bundle.Extra = map[string]string{}
		}
		for k, v := range prev.Extra {
			if _, exists := bundle.Extra[k]; !exists {
				bundle.Extra[k] = v
			}
		}
	}
	schemaVer := current.BundleSchemaVersion
	if bundle.SchemaVersion > schemaVer {
		schemaVer = bundle.SchemaVersion
	}
	bundle.SchemaVersion = schemaVer
	canonical, err := json.Marshal(bundle)
	if err != nil {
		return false, fmt.Errorf("marshal refreshed cookie bundle: %w", err)
	}
	var cipherText string
	if schemaVer >= 2 && current.CredentialVersion > 0 {
		cipherText, err = s.cipher.EncryptWithAAD(canonical, credentialAAD(current.TenantID, current.ID, current.PlatformCode, current.CredentialVersion))
	} else {
		cipherText, err = s.cipher.Encrypt(canonical)
	}
	if err != nil {
		return false, err
	}
	now := time.Now()
	res := s.db.Model(&Account{}).
		Where("id = ? AND credential_version = ? AND metric_refresh_revision = ?", current.ID, expectedVersion, expectedRevision).
		Updates(map[string]any{
			"cookies_cipher":          cipherText,
			"metric_refresh_revision": expectedRevision + 1,
			"bundle_schema_version":   schemaVer,
			"last_check_at":           now,
			"updated_at":              now,
		})
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected == 1, nil
}

func resolveSubjectBinding(current, candidate string, allowUnverified, requireVerified bool) (value string, changed bool, err error) {
	if requireVerified {
		if current == "" || candidate == "" || current != candidate {
			return "", false, ErrPlatformSubjectMismatch
		}
		return current, false, nil
	}
	if current == "" {
		if candidate == "" {
			return "", false, nil
		}
		return candidate, true, nil
	}
	if current == candidate {
		return current, false, nil
	}
	if candidate == "" && allowUnverified {
		return "", true, nil
	}
	return "", false, ErrPlatformSubjectMismatch
}

// CreateCredentialCandidateInTx creates a private platform account from a
// cloud-validated Bundle v2. The row and its AAD-bound ciphertext are committed
// in the caller's transaction, so an account is never published with an
// unvalidated credential.
func (s *Service) CreateCredentialCandidateInTx(db *gorm.DB, tenantID, createdBy int64, platformCode, accountName string, bundle platform.CookieBundle, status, note, platformSubjectHash string) (int64, error) {
	if db == nil {
		db = s.db
	}
	platformCode = strings.TrimSpace(platformCode)
	accountName = strings.TrimSpace(accountName)
	if tenantID <= 0 || createdBy <= 0 || platformCode == "" {
		return 0, errors.New("tenant_id, created_by and platform_code required")
	}
	if accountName == "" {
		accountName = platformCode + " 桌面登录账号"
	}
	if bundle.SchemaVersion < 2 {
		bundle.SchemaVersion = 2
	}
	now := time.Now()
	account := &Account{
		TenantID: tenantID, PlatformCode: platformCode, AccountName: accountName,
		PublishKind: "browser", CookiesCipher: "", Status: status, CreatedBy: createdBy,
		CredentialVersion: 1, PlatformSubjectHash: platformSubjectHash,
		BundleSchemaVersion: bundle.SchemaVersion, LastCheckAt: &now, LastCheckNote: note,
		ManualCredentialUpdatedAt: &now,
		CreatedAt:                 now, UpdatedAt: now,
	}
	if err := db.Create(account).Error; err != nil {
		return 0, err
	}
	canonical, err := json.Marshal(bundle)
	if err != nil {
		return 0, fmt.Errorf("marshal cookie bundle: %w", err)
	}
	cipherText, err := s.cipher.EncryptWithAAD(canonical, credentialAAD(tenantID, account.ID, platformCode, account.CredentialVersion))
	if err != nil {
		return 0, err
	}
	res := db.Model(&Account{}).Where("tenant_id = ? AND id = ?", tenantID, account.ID).
		Update("cookies_cipher", cipherText)
	if res.Error != nil {
		return 0, res.Error
	}
	if res.RowsAffected != 1 {
		return 0, gorm.ErrRecordNotFound
	}
	return account.ID, nil
}

// HashPlatformSubject 将平台稳定用户 ID 转成固定长度摘要，避免将外部标识明文落库。
func HashPlatformSubject(platformCode, subject string) string {
	subject = strings.TrimSpace(subject)
	if subject == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(platformCode)) + "\x00" + subject))
	return fmt.Sprintf("%x", sum[:])
}

func credentialAAD(tenantID, accountID int64, platformCode string, version uint64) []byte {
	return []byte(fmt.Sprintf("platform-account:v2:%d:%d:%s:%d", tenantID, accountID, strings.ToLower(strings.TrimSpace(platformCode)), version))
}

func (s *Service) decryptCredentialBundle(a *Account) ([]byte, error) {
	if a == nil {
		return nil, errors.New("account required")
	}
	if a.BundleSchemaVersion >= 2 && a.CredentialVersion > 0 {
		return s.cipher.DecryptWithAAD(a.CookiesCipher, credentialAAD(a.TenantID, a.ID, a.PlatformCode, a.CredentialVersion))
	}
	return s.cipher.Decrypt(a.CookiesCipher)
}

// DecodeCredentialBundle is the single read path for legacy and AAD-bound
// credentials. Command-line maintenance tools must use it rather than calling
// Cipher.Decrypt directly.
func (s *Service) DecodeCredentialBundle(a *Account) (*platform.CookieBundle, error) {
	plain, err := s.decryptCredentialBundle(a)
	if err != nil {
		return nil, err
	}
	var bundle platform.CookieBundle
	if err := json.Unmarshal(plain, &bundle); err != nil {
		return nil, err
	}
	return &bundle, nil
}

// GetForPublish 给发布路径用 — 查询范围同 AvailableForTenant:
// 本企业自有账号(tenant_id = tenantID) ∪ 平台公共池(tenant_id=0 AND is_public_pool=1)。
//
// 必要性:AvailableForTenant 返回的下拉列表里含公共池账号(让企业可选用),
// 但 Get/GetWithCookies 严格 scoped(tenantID) 把公共池账号过滤掉,
// 导致企业选了公共池账号后发布时 record not found。
//
// tenantID == 0 走超管路径(AdminCheckHealth),只命中公共池账号;tenantID < 0 拒绝。
func (s *Service) GetForPublish(tenantID, id int64) (*Account, error) {
	if tenantID < 0 {
		return nil, errors.New("tenant_id must be >= 0")
	}
	q := s.db.Model(&Account{}).Where("id = ?", id)
	if tenantID == 0 {
		// 超管视角:仅公共池
		q = q.Where("tenant_id = 0 AND is_public_pool = 1")
	} else {
		// 企业视角:自有 ∪ 公共池
		q = q.Where("(tenant_id = ?) OR (tenant_id = 0 AND is_public_pool = 1)", tenantID)
	}
	var a Account
	if err := q.First(&a).Error; err != nil {
		return nil, err
	}
	return &a, nil
}

// GetWithCookiesForPublish GetForPublish + 解密 cookies — 发布/活性检测专用。
func (s *Service) GetWithCookiesForPublish(tenantID, id int64) (*Account, *platform.CookieBundle, error) {
	a, err := s.GetForPublish(tenantID, id)
	if err != nil {
		return nil, nil, err
	}
	plain, err := s.decryptCredentialBundle(a)
	if err != nil {
		return a, nil, fmt.Errorf("decrypt cookies: %w", err)
	}
	var cb platform.CookieBundle
	if err := json.Unmarshal(plain, &cb); err != nil {
		return a, nil, fmt.Errorf("unmarshal cookies: %w", err)
	}
	return a, &cb, nil
}

// MarkHealthForPublish 给发布路径写健康度回 — 公共池账号(tenant_id=0)也允许更新,
// 这样企业触发活性检测时,公共池账号的 status/last_check_at 也能被刷新。
// 强隔离的 MarkHealth 用 scoped(tenantID),会拒绝写 tenant_id=0 的行。
//
// tenantID == 0 走超管路径(AdminCheckHealth);tenantID < 0 拒绝。
func (s *Service) MarkHealthForPublish(tenantID, id int64, status, note string) error {
	if tenantID < 0 {
		return errors.New("tenant_id must be >= 0")
	}
	now := time.Now()
	q := s.db.Model(&Account{}).Where("id = ?", id)
	if tenantID == 0 {
		q = q.Where("tenant_id = 0 AND is_public_pool = 1")
	} else {
		q = q.Where("(tenant_id = ?) OR (tenant_id = 0 AND is_public_pool = 1)", tenantID)
	}
	return q.Updates(map[string]any{
		"status":          status,
		"last_check_at":   now,
		"last_check_note": note,
		"updated_at":      now,
	}).Error
}

// RecordHealthCheckForPublish stores a read-only login check only if its
// credential snapshot is still current. An inconclusive result leaves status
// untouched while recording why the latest check could not confirm it.
func (s *Service) RecordHealthCheckForPublish(tenantID, id int64, credentialVersion uint64, startedAt time.Time, status, note string) (bool, error) {
	if tenantID < 0 {
		return false, errors.New("tenant_id must be >= 0")
	}
	now := time.Now()
	q := s.db.Model(&Account{}).Where("id = ? AND credential_version = ?", id, credentialVersion).
		Where("last_check_at IS NULL OR last_check_at <= ?", startedAt)
	if tenantID == 0 {
		q = q.Where("tenant_id = 0 AND is_public_pool = 1")
	} else {
		q = q.Where("tenant_id = ? OR (tenant_id = 0 AND is_public_pool = 1)", tenantID)
	}
	updates := map[string]any{
		"last_check_at": now, "last_check_note": truncateHealthNote(note), "updated_at": now,
	}
	if status != "" {
		updates["status"] = status
	}
	res := q.Updates(updates)
	return res.RowsAffected == 1, res.Error
}

func truncateHealthNote(note string) string {
	r := []rune(note)
	if len(r) > 480 {
		return string(r[:480])
	}
	return note
}

// List 分页列表。
//
// TenantID<0 拒绝;=0 时返回公共池(is_public_pool=1)。
func (s *Service) List(opts ListOpts) ([]Account, int64, error) {
	return s.list(opts, false)
}

// ListAvailableForTenant returns private accounts plus the global public pool.
func (s *Service) ListAvailableForTenant(opts ListOpts) ([]Account, int64, error) {
	return s.list(opts, true)
}

func (s *Service) list(opts ListOpts, includePublic bool) ([]Account, int64, error) {
	if opts.TenantID < 0 {
		return nil, 0, errors.New("tenant_id must be >= 0")
	}
	q := s.db.Model(&Account{})
	if opts.TenantID == 0 {
		q = q.Where("tenant_id = 0 AND is_public_pool = 1")
	} else if includePublic {
		q = q.Where("tenant_id = ? OR (tenant_id = 0 AND is_public_pool = 1)", opts.TenantID)
	} else {
		q = q.Where("tenant_id = ?", opts.TenantID)
	}
	if opts.CreatedBy != nil {
		q = q.Where("created_by = ?", *opts.CreatedBy)
	}
	if opts.PlatformCode != "" {
		q = q.Where("platform_code = ?", opts.PlatformCode)
	}
	if len(opts.PlatformCodes) > 0 {
		q = q.Where("platform_code IN ?", opts.PlatformCodes)
	}
	if opts.Status != "" {
		q = q.Where("status = ?", opts.Status)
	}
	if k := strings.TrimSpace(opts.Keyword); k != "" {
		like := "%" + k + "%"
		q = q.Where("account_name LIKE ? OR login_name LIKE ?", like, like)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	if opts.Page <= 0 {
		opts.Page = 1
	}
	if opts.PageSize <= 0 || opts.PageSize > 200 {
		opts.PageSize = 20
	}
	var rows []Account
	err := q.Order("id DESC").Offset((opts.Page - 1) * opts.PageSize).Limit(opts.PageSize).Find(&rows).Error
	return rows, total, err
}

// ListStaleForHealthCheck 给 HealthScheduler 用:跨租户挑出"该跑活性检测"的账号。
//
// 条件:
//   - 未软删
//   - 不是 banned(已封号没必要再跑,运营得手动处理)
//   - last_check_at IS NULL  或  last_check_at < NOW() - staleAfter
//
// 顺序:从未检测的先(NULL 排前),其次 last_check_at 最旧的;limit=batchSize 截断。
// 跨 tenant_id 全量扫,因此包含公共池(tenant_id=0)与企业自有账号。
func (s *Service) ListStaleForHealthCheck(staleAfter time.Duration, batchSize int) ([]Account, error) {
	if batchSize <= 0 {
		batchSize = 50
	}
	cutoff := time.Now().Add(-staleAfter)
	var rows []Account
	err := s.db.Model(&Account{}).
		Select("id, tenant_id, platform_code, status, last_check_at").
		Where("status <> ?", StatusBanned).
		Where("last_check_at IS NULL OR last_check_at < ?", cutoff).
		Order("last_check_at IS NULL DESC, last_check_at ASC").
		Limit(batchSize).
		Find(&rows).Error
	return rows, err
}

// ListHealthyForNightlyCheck pages across tenant and public-pool accounts.
// PlatformCodes must contain only self-media codes so metric accounts are not
// touched by the self-media browser executor.
func (s *Service) ListHealthyForNightlyCheck(afterID int64, batchSize int, platformCodes []string) ([]Account, error) {
	if len(platformCodes) == 0 {
		return nil, nil
	}
	if batchSize <= 0 || batchSize > 200 {
		batchSize = 50
	}
	var rows []Account
	err := s.db.Model(&Account{}).
		Select("id, tenant_id, platform_code, status").
		Where("id > ? AND status = ? AND platform_code IN ?", afterID, StatusHealthy, platformCodes).
		Order("id ASC").Limit(batchSize).Find(&rows).Error
	return rows, err
}

// MarkHealth 由 publish/health check 任务调用,更新状态 + last_check_at/note。
func (s *Service) MarkHealth(tenantID, id int64, status, note string) error {
	now := time.Now()
	return s.scoped(tenantID).Model(&Account{}).Where("id = ?", id).Updates(map[string]any{
		"status":          status,
		"last_check_at":   now,
		"last_check_note": note,
		"updated_at":      now,
	}).Error
}

// SetPublicStatus 供中心公共池运维手动封禁/恢复账号。恢复时通常置 unknown，随后通过
// 活性检测进入 healthy；方法仍接受四种持久状态，便于修复历史状态。
func (s *Service) SetPublicStatus(id int64, status string) error {
	return s.SetPublicStatusInTx(s.db, id, status)
}

// SetPublicStatusInTx updates a public-pool status inside a caller-owned
// transaction. Public metric maintenance uses this after taking the same
// account-row mutex as the scheduler.
func (s *Service) SetPublicStatusInTx(tx *gorm.DB, id int64, status string) error {
	if id <= 0 {
		return errors.New("account_id required")
	}
	if !validStatus(status) {
		return errors.New("invalid account status")
	}
	if tx == nil {
		tx = s.db
	}
	res := tx.Model(&Account{}).
		Where("id = ? AND tenant_id = 0 AND is_public_pool = 1", id).
		Updates(map[string]any{"status": status, "updated_at": time.Now()})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

func validStatus(status string) bool {
	switch status {
	case StatusUnknown, StatusHealthy, StatusExpired, StatusBanned:
		return true
	default:
		return false
	}
}

// SetDailyPublishLimit 设置账号「每日发布上限」(强 tenant 隔离;limit<0 归一为 0=不限)。
// 仅写本企业自有账号(scoped),由 selfmedia 层在调用前校验是自媒体账号。
func (s *Service) SetDailyPublishLimit(tenantID, id int64, limit int) error {
	if tenantID <= 0 {
		return errors.New("tenant_id required")
	}
	if limit < 0 {
		limit = 0
	}
	res := s.scoped(tenantID).Model(&Account{}).Where("id = ?", id).Updates(map[string]any{
		"daily_publish_limit": limit,
		"updated_at":          time.Now(),
	})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

// SetAccountName 重命名账号显示名(强 tenant 隔离;仅写本企业自有账号)。
// 由 selfmedia 层在调用前校验是自媒体账号;name 在此 trim + 非空 + 截断到列宽 120 字。
func (s *Service) SetAccountName(tenantID, id int64, name string) error {
	return s.setAccountName(s.db, tenantID, id, name)
}

// SetAccountNameInTx keeps an outer authorization row lock held through the
// final account-name write.
func (s *Service) SetAccountNameInTx(tx *gorm.DB, tenantID, id int64, name string) error {
	if tx == nil {
		return errors.New("transaction required")
	}
	return s.setAccountName(tx, tenantID, id, name)
}

func (s *Service) setAccountName(db *gorm.DB, tenantID, id int64, name string) error {
	if tenantID <= 0 {
		return errors.New("tenant_id required")
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("账号名不能为空")
	}
	if r := []rune(name); len(r) > 120 { // account_name VARCHAR(120)
		name = string(r[:120])
	}
	res := db.Where("tenant_id = ?", tenantID).Model(&Account{}).Where("id = ?", id).Updates(map[string]any{
		"account_name": name,
		"updated_at":   time.Now(),
	})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		// MySQL reports changed rows, not matched rows. A repeated name (and an
		// updated_at value rounded to the same TIMESTAMP second) is a valid no-op.
		// Check the scoped row before treating zero changed rows as missing.
		var existing Account
		return db.Model(&Account{}).Select("id").
			Where("tenant_id = ? AND id = ?", tenantID, id).
			Take(&existing).Error
	}
	return nil
}

// SetExtraConfig 更新账号的非敏感扩展配置(强 tenant 隔离)。
// 调用方负责按平台白名单校验字段；敏感发布参数必须走 SetPublishConfigs。
func (s *Service) SetExtraConfig(tenantID, id int64, config json.RawMessage) error {
	if tenantID <= 0 || id <= 0 {
		return errors.New("tenant_id and account_id required")
	}
	if len(config) == 0 {
		config = json.RawMessage(`{}`)
	}
	var obj map[string]any
	if err := json.Unmarshal(config, &obj); err != nil {
		return fmt.Errorf("invalid extra_config: %w", err)
	}
	res := s.scoped(tenantID).Model(&Account{}).Where("id = ?", id).Updates(map[string]any{
		"extra_config": config,
		"updated_at":   time.Now(),
	})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

// DecodeSensitiveConfig 解密账号的敏感发布参数。
// 返回值只能在发布编排和保存合并期间短暂持有，不得写日志或序列化到门户响应。
// 历史行在 0189 迁移后该列为 NULL/空字符串，按空配置兼容。
func (s *Service) DecodeSensitiveConfig(a *Account) (map[string]string, error) {
	if a == nil || strings.TrimSpace(a.SensitiveConfigCipher) == "" {
		return map[string]string{}, nil
	}
	plain, err := s.cipher.Decrypt(a.SensitiveConfigCipher)
	if err != nil {
		return nil, fmt.Errorf("decrypt sensitive config: %w", err)
	}
	var values map[string]string
	if err := json.Unmarshal(plain, &values); err != nil {
		return nil, fmt.Errorf("unmarshal sensitive config: %w", err)
	}
	if values == nil {
		values = map[string]string{}
	}
	return values, nil
}

// SensitiveConfigState 只返回各 key 是否已保存，不返回明文。
func (s *Service) SensitiveConfigState(a *Account) (map[string]SensitiveValueState, error) {
	values, err := s.DecodeSensitiveConfig(a)
	if err != nil {
		return nil, err
	}
	state := make(map[string]SensitiveValueState, len(values))
	for key, value := range values {
		if strings.TrimSpace(value) != "" {
			state[key] = SensitiveValueState{HasValue: true}
		}
	}
	return state, nil
}

// SetPublishConfigs 在同一次 UPDATE 中保存非敏感配置和加密敏感配置。
// 这保证门户点一次「保存」不会出现两类配置只成功一半的状态。
func (s *Service) SetPublishConfigs(tenantID, id int64, extra json.RawMessage, sensitive map[string]string) error {
	if tenantID <= 0 || id <= 0 {
		return errors.New("tenant_id and account_id required")
	}
	if len(extra) == 0 {
		extra = json.RawMessage(`{}`)
	}
	var obj map[string]any
	if err := json.Unmarshal(extra, &obj); err != nil {
		return fmt.Errorf("invalid extra_config: %w", err)
	}
	if sensitive == nil {
		sensitive = map[string]string{}
	}
	plain, err := json.Marshal(sensitive)
	if err != nil {
		return fmt.Errorf("marshal sensitive config: %w", err)
	}
	cipherText, err := s.cipher.Encrypt(plain)
	if err != nil {
		return fmt.Errorf("encrypt sensitive config: %w", err)
	}
	res := s.scoped(tenantID).Model(&Account{}).Where("id = ?", id).Updates(map[string]any{
		"extra_config":            extra,
		"sensitive_config_cipher": cipherText,
		"updated_at":              time.Now(),
	})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

// BulkDelete 批量软删,返回成功删除的条数。
func (s *Service) BulkDelete(tenantID int64, ids []int64) (int64, error) {
	if tenantID <= 0 {
		return 0, errors.New("tenant_id required")
	}
	if len(ids) == 0 {
		return 0, nil
	}
	res := s.scoped(tenantID).Where("id IN ?", ids).Delete(&Account{})
	return res.RowsAffected, res.Error
}

// Delete 软删。
func (s *Service) Delete(tenantID, id int64) error {
	return s.scoped(tenantID).Delete(&Account{}, id).Error
}

// DeletePublic 只软删 tenant_id=0 且 is_public_pool=1 的公共池账号。
func (s *Service) DeletePublic(id int64) error {
	return s.DeletePublicInTx(s.db, id)
}

// DeletePublicInTx soft-deletes a public-pool row inside a caller-owned
// transaction. The caller must serialize it with metric execution first.
func (s *Service) DeletePublicInTx(tx *gorm.DB, id int64) error {
	if id <= 0 {
		return errors.New("account_id required")
	}
	if tx == nil {
		tx = s.db
	}
	res := tx.Where("id = ? AND tenant_id = 0 AND is_public_pool = 1", id).Delete(&Account{})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

// defaultPublishKind 把任意输入都归一到 "browser"。
//
// 通用 API 发布器已下线(2026-05),任何 'api' 旧值在保存时都会被静默改回 browser,
// 避免老前端/老接口拿着 "api" 上送时报错。
func defaultPublishKind(_ string) string {
	return "browser"
}
