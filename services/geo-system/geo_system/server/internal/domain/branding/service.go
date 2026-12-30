package branding

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
	"go.uber.org/zap"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/yuanxujie/geo-system/internal/domain/customdomain"
)

// isDupKey 判断是否 MySQL 唯一键冲突(1062)。
// service 层已先做 count 预检给友好错误;此处用于并发竞态下 DB 唯一索引兜底拦截时,
// 把底层 1062 错误翻译回友好的"已被占用",而非把原始 SQL 错误抛给前端。
func isDupKey(err error) bool {
	var me *mysql.MySQLError
	return errors.As(err, &me) && me.Number == 1062
}

var (
	ErrInvalidSubdomain  = errors.New("branding: 二级域名格式非法")
	ErrSubdomainReserved = errors.New("branding: 该二级域名为保留字,不可用")
	ErrSubdomainTaken    = errors.New("branding: 该二级域名已被占用")
	ErrInvalidDomain     = errors.New("branding: 自有域名格式非法")
	ErrDomainTaken       = errors.New("branding: 该域名已被占用")
	ErrDomainIsPlatform  = errors.New("branding: 不能使用平台主域")
)

// subdomain 仅允许小写字母/数字/连字符,首尾非连字符,长度 1-63。
var subdomainRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// 保留二级域名:避免与平台/系统入口冲突。
var reservedSubdomains = map[string]bool{
	"www": true, "admin": true, "portal": true, "agent": true, "api": true,
	"app": true, "mail": true, "smtp": true, "static": true, "cdn": true,
	"assets": true, "img": true, "m": true, "blog": true, "pay": true,
}

// Service 套牌品牌域服务。
type Service struct {
	db             *gorm.DB
	log            *zap.Logger
	baseDomain     string // 平台主域(从 cfg.Site.URL 解析,如 example.com),用于二级域名拼接/解析
	customCertsDir string // 自有域名证书根目录 <dir>/<域名>/{fullchain.pem,privkey.pem};与 nginx 读取路径一致
	reconcileHook  func() // 自有域名集合变更后通知 nginx reconciler 立即对账(可空;app 接 reconciler.Kick)
}

// NewService 构造。baseURL 取 cfg.Site.URL,用于推导平台主域。
func NewService(db *gorm.DB, log *zap.Logger, baseURL string) *Service {
	return &Service{db: db, log: log, baseDomain: parseBaseDomain(baseURL)}
}

// SetCustomCertsDir 注入自有域名证书根目录(供手动上传落盘;须与 nginx 变量证书读取路径一致)。
func (s *Service) SetCustomCertsDir(dir string) { s.customCertsDir = strings.TrimSpace(dir) }

// SetReconcileHook 注入「自有域名集合变更」回调(app 接 nginx reconciler.Kick)。
// 设置/换绑域名、DNS 校验通过后调用,使 stock nginx 的 server_name 清单即时对账,
// 避免新接入的代理白标域名要等定时兜底才被 nginx 接管。
func (s *Service) SetReconcileHook(fn func()) { s.reconcileHook = fn }

// kickReconcile 触发一次域名清单对账(钩子未注入则无操作)。
func (s *Service) kickReconcile() {
	if s.reconcileHook != nil {
		s.reconcileHook()
	}
}

// BaseDomain 平台主域(供前端拼"完整二级域名"提示)。
func (s *Service) BaseDomain() string { return s.baseDomain }

// Get 取某代理的品牌;不存在返回一个空对象(便于前端表单初始化)。
func (s *Service) Get(agentTenantID int64) (*AgentBranding, error) {
	var b AgentBranding
	err := s.db.Where("agent_tenant_id = ?", agentTenantID).First(&b).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return &AgentBranding{AgentTenantID: agentTenantID}, nil
	}
	if err != nil {
		return nil, err
	}
	return &b, nil
}

// Save upsert 品牌基本信息(名称/logo/主题色 + 备案号),不动域名字段。
func (s *Service) Save(agentTenantID int64, brandName, logoURL, primaryColor, icpNumber, gonganBeian string) error {
	row := &AgentBranding{
		AgentTenantID: agentTenantID,
		BrandName:     strings.TrimSpace(brandName),
		LogoURL:       strings.TrimSpace(logoURL),
		ThemeTokens:   PrimaryColorJSON(strings.TrimSpace(primaryColor)),
		ICPNumber:     strings.TrimSpace(icpNumber),
		GonganBeian:   strings.TrimSpace(gonganBeian),
	}
	return s.db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "agent_tenant_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"brand_name", "logo_url", "theme_tokens_json", "icp_number", "gongan_beian", "updated_at"}),
	}).Create(row).Error
}

// 单个栏目名称/描述长度上限(防超长文案塞爆侧栏/卡片)。
const (
	maxNavNameLen = 40
	maxNavDescLen = 120
)

// SavePortalNav 保存企业控制台导航栏目自定义(名称/描述)。
//
// in 为 {key: {Name, Desc}};只接受 ValidPortalNavKeys、trim、截断超长、丢弃全空项后存储。
// 传入空 map / 全空项 → 落空串(清除,回落默认)。
func (s *Service) SavePortalNav(agentTenantID int64, in map[string]NavOverride) error {
	clean := map[string]NavOverride{}
	for k, v := range in {
		if !ValidPortalNavKeys[k] {
			continue
		}
		name := truncateRunes(strings.TrimSpace(v.Name), maxNavNameLen)
		desc := truncateRunes(strings.TrimSpace(v.Desc), maxNavDescLen)
		if name == "" && desc == "" {
			continue
		}
		clean[k] = NavOverride{Name: name, Desc: desc}
	}
	var jsonStr string
	if len(clean) > 0 {
		b, err := json.Marshal(clean)
		if err != nil {
			return err
		}
		jsonStr = string(b)
	}
	return s.upsertColumn(agentTenantID, "portal_nav_config", jsonStr)
}

// truncateRunes 按 rune 截断(中文安全),避免把多字节字符拦腰截断。
func truncateRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}

// SetSubdomain 设置/清空二级域名(空串=清除)。校验格式、保留字、唯一性。
func (s *Service) SetSubdomain(agentTenantID int64, sub string) error {
	sub = strings.ToLower(strings.TrimSpace(sub))
	if sub != "" {
		if !subdomainRe.MatchString(sub) {
			return ErrInvalidSubdomain
		}
		if reservedSubdomains[sub] {
			return ErrSubdomainReserved
		}
		var n int64
		if err := s.db.Model(&AgentBranding{}).
			Where("subdomain = ? AND agent_tenant_id <> ?", sub, agentTenantID).
			Count(&n).Error; err != nil {
			return err
		}
		if n > 0 {
			return ErrSubdomainTaken
		}
	}
	if err := s.upsertColumn(agentTenantID, "subdomain", sub); err != nil {
		if isDupKey(err) { // 并发竞态:预检通过后被 DB 唯一索引拦下
			return ErrSubdomainTaken
		}
		return err
	}
	return nil
}

// SetCustomDomain 设置/清空自有域名(空串=清除)。换域名会重置校验状态。
func (s *Service) SetCustomDomain(agentTenantID int64, domain string) error {
	domain = normalizeHost(domain)
	if domain != "" {
		if !isValidDomain(domain) {
			return ErrInvalidDomain
		}
		if s.baseDomain != "" && (domain == s.baseDomain || strings.HasSuffix(domain, "."+s.baseDomain)) {
			return ErrDomainIsPlatform
		}
		var n int64
		if err := s.db.Model(&AgentBranding{}).
			Where("custom_domain = ? AND agent_tenant_id <> ?", domain, agentTenantID).
			Count(&n).Error; err != nil {
			return err
		}
		if n > 0 {
			return ErrDomainTaken
		}
	}
	// 换域名:清空 verified_at,需重新校验。
	cur, err := s.Get(agentTenantID)
	if err != nil {
		return err
	}
	row := &AgentBranding{
		AgentTenantID:    agentTenantID,
		BrandName:        cur.BrandName,
		LogoURL:          cur.LogoURL,
		ThemeTokens:      cur.ThemeTokens,
		Subdomain:        cur.Subdomain,
		CustomDomain:     domain,
		DomainVerifiedAt: nil,
	}
	if err := s.db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "agent_tenant_id"}},
		DoUpdates: clause.Assignments(map[string]any{"custom_domain": domain, "domain_verified_at": nil}),
	}).Create(row).Error; err != nil {
		if isDupKey(err) { // 并发竞态:预检通过后被 DB 唯一索引拦下
			return ErrDomainTaken
		}
		return err
	}
	// 换/清域名后清理旧域名落盘的证书+私钥+.manual,避免敏感私钥孤儿残留、
	// 以及旧 SNI 仍被 nginx 变量证书提供旧证书(域名被他人接管时的串证书风险)。
	if old := normalizeHost(cur.CustomDomain); old != "" && old != domain {
		s.removeCertDir(old)
	}
	// 换/清域名会改变「应被 nginx 接管」的域名集合(移除旧域名),触发 server_name 清单对账。
	s.kickReconcile()
	return nil
}

// removeCertDir 删除某域名落盘的证书目录(尽力而为)。仅用于受控的内部域名(已过 normalizeHost),无穿越风险。
func (s *Service) removeCertDir(domain string) {
	if s.customCertsDir == "" || domain == "" || !isValidDomain(domain) {
		return
	}
	_ = os.RemoveAll(filepath.Join(s.customCertsDir, domain))
}

// VerifyCustomDomain 校验自有域名 DNS 是否已 CNAME/A 指向平台;通过则写 domain_verified_at。
// 返回 (是否通过, 实测 CNAME, 实测 IP 列表)。
func (s *Service) VerifyCustomDomain(agentTenantID int64, primaryHosts, primaryDomains []string) (bool, string, []string, error) {
	cur, err := s.Get(agentTenantID)
	if err != nil {
		return false, "", nil, err
	}
	domain := normalizeHost(cur.CustomDomain)
	if domain == "" {
		return false, "", nil, ErrInvalidDomain
	}
	cname, _ := net.LookupCNAME(domain)
	cname = strings.TrimSuffix(strings.ToLower(cname), ".")
	ips, _ := net.LookupHost(domain)

	if hostMatchPlatform(cname, primaryHosts, primaryDomains) {
		now := time.Now()
		if err := s.db.Model(&AgentBranding{}).
			Where("agent_tenant_id = ?", agentTenantID).
			Update("domain_verified_at", &now).Error; err != nil {
			return false, cname, ips, err
		}
		// 域名刚校验通过 → 进入「应被 nginx 接管」集合,即时对账写入 server_name 清单。
		s.kickReconcile()
		return true, cname, ips, nil
	}
	return false, cname, ips, nil
}

// ResolveByHost 按访问 host 解析代理品牌;未命中返回 (nil, nil) 表示回落平台默认。
func (s *Service) ResolveByHost(host string) (*Resolved, error) {
	host = normalizeHost(host)
	if host == "" {
		return nil, nil
	}
	var b AgentBranding
	// 1) 自有域名(必须已校验通过)
	err := s.db.Where("custom_domain = ? AND domain_verified_at IS NOT NULL", host).First(&b).Error
	if err == nil {
		return toResolved(&b), nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	// 2) 二级域名 <sub>.<平台主域>
	if s.baseDomain != "" && strings.HasSuffix(host, "."+s.baseDomain) {
		label := strings.TrimSuffix(host, "."+s.baseDomain)
		if label != "" && !strings.Contains(label, ".") {
			err = s.db.Where("subdomain = ?", label).First(&b).Error
			if err == nil {
				return toResolved(&b), nil
			}
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, err
			}
		}
	}
	return nil, nil
}

// FilingByCustomDomain 按 host 解析"备案归属":仅当 host 命中某代理已验证的【自有域名】时,
// 返回该代理的备案号(matched=true);命中后即便备案为空也返回 matched=true(调用方据此
// 决定不展示而非回落平台号——平台号不应出现在代理自有域名上)。
//
// 与 ResolveByHost(品牌解析)刻意不同:品牌在代理【二级域名】上也套代理品牌,但二级域名
// (<sub>.<平台主域>)归属平台已备案的主域,其页脚备案应显示【平台】号 —— 故这里只认自有域名,
// 不认二级域名;未命中(含二级域名 / 平台主域 / 未知)一律 matched=false,由调用方回落平台默认。
func (s *Service) FilingByCustomDomain(host string) (icp, gongan string, matched bool) {
	host = normalizeHost(host)
	if host == "" {
		return "", "", false
	}
	var b AgentBranding
	if err := s.db.Where("custom_domain = ? AND domain_verified_at IS NOT NULL", host).First(&b).Error; err != nil {
		return "", "", false
	}
	return b.ICPNumber, b.GonganBeian, true
}

// ResolveForTenant 解析某租户应套用的品牌(用于后端生成内容,如 AI 测评报告的出品方)。
//
// 规则:租户本身是代理 → 用其自己品牌;企业且归属某代理 → 用该代理品牌;
// 超管直客 → nil(回落平台默认)。品牌名与 logo 均空时也返回 nil(视作未设置)。
func (s *Service) ResolveForTenant(tenantID int64) (*Resolved, error) {
	r, _, err := s.ResolvePublisher(tenantID)
	return r, err
}

// ResolvePublisher 解析某租户「出品方品牌」并返回其归属类别,供页脚/报告严格按归属套牌。
//
// 返回:
//   - brand:          归属代理的品牌(代理未配品牌时为 nil)。
//   - belongsToAgent: 该租户是否归属某代理(自身是代理 / 有 parent_agent_id)。
//
// 调用方据此区分:
//   - belongsToAgent=true 且 brand=nil → 代理未配品牌:应回落【中性词】,绝不回落平台真名(白标命门)。
//   - belongsToAgent=false(超管直客) → 回落【平台 systemsettings 品牌】。
//
// 这是修正「代理客户看板/报告泄露平台名」的关键:原先平台 site_name 在代理品牌之前被无条件套上,
// 代理未配品牌时就把平台真名漏给了代理的客户。改为严格按归属解析后,平台品牌只兜底直属客户。
func (s *Service) ResolvePublisher(tenantID int64) (*Resolved, bool, error) {
	if tenantID <= 0 {
		return nil, false, nil
	}
	var org struct {
		OrgType       string `gorm:"column:org_type"`
		ParentAgentID int64  `gorm:"column:parent_agent_id"`
	}
	if err := s.db.Table("organizations").
		Select("org_type, parent_agent_id").
		Where("id = ?", tenantID).
		Scan(&org).Error; err != nil {
		return nil, false, err
	}
	var agentID int64
	switch {
	case org.OrgType == "agent":
		agentID = tenantID
	case org.ParentAgentID > 0:
		agentID = org.ParentAgentID
	}
	if agentID == 0 {
		return nil, false, nil // 超管直客:回落平台品牌
	}
	b, err := s.Get(agentID)
	if err != nil {
		return nil, true, err
	}
	if b.BrandName == "" && b.LogoURL == "" {
		return nil, true, nil // 归属代理但代理未配品牌 → 调用方回落中性词,不落平台名
	}
	return toResolved(b), true, nil
}

var (
	ErrCustomCertsDirUnset = errors.New("branding: 平台未配置自有域名证书目录")
	ErrNoCustomDomain      = errors.New("branding: 请先设置自有域名再上传证书")
	ErrCertKeyMismatch     = errors.New("branding: 证书与私钥不匹配或格式不正确")
	ErrCertDomainMismatch  = errors.New("branding: 证书未覆盖该自有域名")
	ErrCertExpired         = errors.New("branding: 证书已过期")
	ErrCertNotYetValid     = errors.New("branding: 证书尚未生效(NotBefore 在未来)")
)

// SaveCustomCert 校验并落盘代理自有域名的"手动上传"证书。
//
// 域名取该代理已设置的 custom_domain(服务端取,不信任入参,杜绝路径穿越/越权写他人域名)。
// 校验:证书与私钥配对、证书覆盖该域名、未过期。落盘到 <dir>/<域名>/{fullchain.pem,privkey.pem}
// 并写 .manual 标记(cron 自动签据此跳过,避免覆盖用户手动证书)。nginx 变量证书下次握手即生效,无需 reload。
func (s *Service) SaveCustomCert(agentTenantID int64, fullchainPEM, keyPEM string) error {
	if s.customCertsDir == "" {
		return ErrCustomCertsDirUnset
	}
	b, err := s.Get(agentTenantID)
	if err != nil {
		return err
	}
	domain := normalizeHost(b.CustomDomain)
	if domain == "" {
		return ErrNoCustomDomain
	}
	// 再保险:域名格式校验(domain 来自库,正常已合法;防御性兜底,确保拼路径安全)。
	if !isValidDomain(domain) {
		return ErrInvalidDomain
	}
	pair, err := tls.X509KeyPair([]byte(fullchainPEM), []byte(keyPEM))
	if err != nil {
		return ErrCertKeyMismatch
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return ErrCertKeyMismatch
	}
	if err := leaf.VerifyHostname(domain); err != nil {
		return ErrCertDomainMismatch
	}
	now := time.Now()
	if now.After(leaf.NotAfter) {
		return ErrCertExpired
	}
	if now.Before(leaf.NotBefore) {
		return ErrCertNotYetValid
	}
	dir := filepath.Join(s.customCertsDir, domain)
	// 权限须让 nginx worker(宝塔以 www 运行)可读:本方案用「变量证书」(ssl_certificate $var),
	// 由 worker 在每次握手现读证书文件。若 geo-server 以 root 运行而把目录/文件设成 0700/0600 root 私有,
	// worker(www)就读不到 → 该域名 TLS 握手失败。故目录 0755、证书 0644(与 acme 自动签输出一致)。
	// 证书私钥落在本机单租户服务器、且与 acme 自动签证书同权限;.manual 标记 nginx 不读、权限无所谓。
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	_ = os.Chmod(dir, 0o755) // MkdirAll 受 umask 影响,显式放权确保 worker 可进入
	// 先把私钥、证书都写到同目录临时文件,再背靠背两次 rename 落定:
	// 覆盖既有证书对时,"新私钥 + 旧证书"的不配对窗口被压到两次 rename 之间的极小区间(无 I/O);
	// 单文件 rename 各自原子。注:跨两文件替换天然非原子,此法只是把窗口降到最小,非彻底消除。
	keyTmp := filepath.Join(dir, "privkey.pem.tmp")
	crtTmp := filepath.Join(dir, "fullchain.pem.tmp")
	if err := os.WriteFile(keyTmp, []byte(keyPEM), 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(crtTmp, []byte(fullchainPEM), 0o644); err != nil {
		_ = os.Remove(keyTmp)
		return err
	}
	if err := os.Rename(keyTmp, filepath.Join(dir, "privkey.pem")); err != nil {
		_ = os.Remove(keyTmp)
		_ = os.Remove(crtTmp)
		return err
	}
	if err := os.Rename(crtTmp, filepath.Join(dir, "fullchain.pem")); err != nil {
		_ = os.Remove(crtTmp)
		return err
	}
	// .manual 标记:声明该域名证书由用户手动维护,cron 自动签跳过、不覆盖。写失败要报错,否则手动锁定不可靠。
	if err := writeFileAtomic(filepath.Join(dir, ".manual"), []byte("1")); err != nil {
		return err
	}
	return nil
}

// writeFileAtomic 同目录 tmp 文件写完再 rename 落定,避免读到半截内容;rename 失败清理 tmp(防敏感残留)。
func writeFileAtomic(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// DeleteCustomCert 移除该代理自有域名的手动证书(含 .manual 标记),改回平台自动签。
// 删除后 cron 下次会重新为该域名签发证书。
func (s *Service) DeleteCustomCert(agentTenantID int64) error {
	if s.customCertsDir == "" {
		return ErrCustomCertsDirUnset
	}
	b, err := s.Get(agentTenantID)
	if err != nil {
		return err
	}
	domain := normalizeHost(b.CustomDomain)
	if domain == "" {
		return ErrNoCustomDomain
	}
	s.removeCertDir(domain)
	return nil
}

// HasManualCert 该代理的自有域名是否已上传手动证书(供前端展示状态)。
func (s *Service) HasManualCert(agentTenantID int64) bool {
	if s.customCertsDir == "" {
		return false
	}
	b, err := s.Get(agentTenantID)
	if err != nil {
		return false
	}
	domain := normalizeHost(b.CustomDomain)
	if domain == "" {
		return false
	}
	if _, err := os.Stat(filepath.Join(s.customCertsDir, domain, ".manual")); err == nil {
		return true
	}
	return false
}

// DomainTLSStatus 据该代理自有域名的「DNS 校验状态 + 本机证书目录落盘」推导证书签发状态视图。
//
// 资格口径与 cron 自动签 / autocert 一致(已 DNS 校验通过即可签);证书是否已签发以落盘文件为准。
// 纯只读,供前端展示「签发状态 + 预计等待时间 + 有效期」并轮询。
func (s *Service) DomainTLSStatus(agentTenantID int64) (customdomain.DomainTLSStatus, error) {
	b, err := s.Get(agentTenantID)
	if err != nil {
		return customdomain.DomainTLSStatus{}, err
	}
	domain := normalizeHost(b.CustomDomain)
	var blockers []string
	if domain != "" && b.DomainVerifiedAt == nil {
		blockers = append(blockers, "完成 DNS 校验")
	}
	eligible := domain != "" && b.DomainVerifiedAt != nil
	var since *time.Time
	if eligible {
		since = b.DomainVerifiedAt
	}
	return customdomain.BuildDomainTLSStatus(customdomain.TLSStatusInput{
		Domain:        domain,
		Eligible:      eligible,
		Blockers:      blockers,
		EligibleSince: since,
		CertDir:       s.customCertsDir,
		Now:           time.Now(),
	}), nil
}

// VerifiedCustomDomains 列出所有"已 DNS 校验通过"的代理自有域名(供 cron 自动签拉取待签清单)。
func (s *Service) VerifiedCustomDomains() ([]string, error) {
	var rows []string
	err := s.db.Model(&AgentBranding{}).
		Where("custom_domain <> '' AND domain_verified_at IS NOT NULL").
		Pluck("custom_domain", &rows).Error
	return rows, err
}

// HasEntrance 该代理是否已配置可被解析的登录入口(二级域名 或 已验证的自有域名)。
// 供登录入口隔离做灰度降级:未配置入口的代理,其旗下企业暂允许走中心登录,避免被锁死。
func (s *Service) HasEntrance(agentTenantID int64) bool {
	if agentTenantID <= 0 {
		return false
	}
	var n int64
	if err := s.db.Model(&AgentBranding{}).
		Where("agent_tenant_id = ?", agentTenantID).
		Where("subdomain <> '' OR (custom_domain <> '' AND domain_verified_at IS NOT NULL)").
		Count(&n).Error; err != nil {
		return false
	}
	return n > 0
}

// AllowsHost 供 autocert HostPolicy 调用:host 是否为某代理已校验通过的自有域名。
func (s *Service) AllowsHost(host string) bool {
	host = normalizeHost(host)
	if host == "" {
		return false
	}
	var n int64
	if err := s.db.Model(&AgentBranding{}).
		Where("custom_domain = ? AND domain_verified_at IS NOT NULL", host).
		Count(&n).Error; err != nil {
		return false
	}
	return n > 0
}

// List 全部代理品牌(超管运维只读)。
func (s *Service) List() ([]AgentBranding, error) {
	var rows []AgentBranding
	if err := s.db.Order("agent_tenant_id ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// upsertColumn 仅更新单列(配合 OnConflict 做 insert-or-update)。
func (s *Service) upsertColumn(agentTenantID int64, col string, val any) error {
	row := map[string]any{"agent_tenant_id": agentTenantID, col: val}
	return s.db.Model(&AgentBranding{}).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "agent_tenant_id"}},
		DoUpdates: clause.Assignments(map[string]any{col: val}),
	}).Create(row).Error
}

func toResolved(b *AgentBranding) *Resolved {
	r := &Resolved{
		AgentTenantID: b.AgentTenantID,
		BrandName:     b.BrandName,
		LogoURL:       b.LogoURL,
		PrimaryColor:  b.PrimaryColor(),
		ICPNumber:     b.ICPNumber,
		GonganBeian:   b.GonganBeian,
	}
	if t := b.tokens(); len(t) > 0 {
		r.ThemeTokens = t
	}
	return r
}

// ── host 解析工具 ───────────────────────────────────────────────────────────

// parseBaseDomain 从 URL(如 https://www.example.com:8200)解析主域 example.com。
func parseBaseDomain(rawURL string) string {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return ""
	}
	if !strings.Contains(rawURL, "://") {
		rawURL = "http://" + rawURL
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	host := normalizeHost(u.Host)
	return strings.TrimPrefix(host, "www.")
}

// normalizeHost 小写、去端口、去首尾空白。
func normalizeHost(host string) string {
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" {
		return ""
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return host
}

// isValidDomain 宽松校验完整域名(至少含一个点,各 label 合法)。
func isValidDomain(domain string) bool {
	if len(domain) > 253 || !strings.Contains(domain, ".") {
		return false
	}
	for label := range strings.SplitSeq(domain, ".") {
		if !subdomainRe.MatchString(label) {
			return false
		}
	}
	return true
}

// hostMatchPlatform cname 是否指向平台主域(精确 OR suffix)。与 sitedomain 校验一致。
func hostMatchPlatform(cname string, primaryHosts, primaryDomains []string) bool {
	cname = strings.ToLower(strings.TrimSpace(cname))
	if cname == "" {
		return false
	}
	for _, p := range primaryHosts {
		if strings.EqualFold(cname, strings.TrimSpace(p)) {
			return true
		}
	}
	for _, d := range primaryDomains {
		d = strings.ToLower(strings.TrimSpace(d))
		if d != "" && (cname == d || strings.HasSuffix(cname, "."+d)) {
			return true
		}
	}
	return false
}
