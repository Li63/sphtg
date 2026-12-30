// service.go 站点聚合根的 CRUD 服务(骨架版)。
//
// M1 阶段只暴露最小可用方法,后续 M2/M4/M7 再按需扩展(Publish/Rollback/Fork 等)。
//
// 所有读写按"租户隔离"约束:
//   - Site/Theme/Collection:tenant_id 过滤
//   - Page/PublishLog:site_id 过滤(Site 自带 tenant_id)
package site

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"gorm.io/gorm"
)

// siteDomainRe 完整 FQDN(各 label 1-63 位、至少一个点);与 branding.isValidDomain / nginx reconciler 同口径。
// 用于自有域名「入库即合法」校验,不把安全性独押在下游 reconciler 的正则上。
var siteDomainRe = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// normalizeSiteDomain 小写、去端口、去首尾空白。
func normalizeSiteDomain(host string) string {
	host = strings.ToLower(strings.TrimSpace(host))
	if i := strings.IndexByte(host, ':'); i >= 0 {
		host = host[:i]
	}
	return host
}

// isValidSiteDomain 宽松校验完整域名(总长 ≤253、各 label 合法)。
func isValidSiteDomain(d string) bool { return len(d) <= 253 && siteDomainRe.MatchString(d) }

// siteSlugRe 站点访问路径 slug:小写字母/数字开头,后接小写字母/数字/连字符,1-64 位。
// slug 是 /s/{slug}/ 这一段 URL 路径,必须是「单段、URL 安全」——绝不能含斜杠。
// 一旦含斜杠(如误存成 "/s/al"),前端 `${origin}/s/${slug}/` 会拼出 /s//s/al/ 这类畸形链接,
// 且 gin 的 /s/:slug 路由按段取值会取到错误/空 slug → GetSiteForPublic 查不到 → 官网 404 打不开。
var siteSlugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

// sanitizeSlug 归一化并校验站点 slug,返回干净 slug 或明确错误。
//
// 处理最常见的误填:创建表单输入框带 addon「/s/」提示,用户把整段路径 /s/al 粘进来 →
// slug 入库成 "/s/al" → 官网链接畸形、打不开(本函数即此 bug 的根因收口)。处理顺序:
//   - 小写、去首尾空白
//   - 去首尾斜杠
//   - 去掉误粘的前导 "s/"(即把 /s/ 前缀自愈掉)
//   - 单段 URL 安全字符校验;非法直接返回错误,绝不静默改写成另一个 slug
func sanitizeSlug(raw string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.Trim(s, "/")
	s = strings.TrimPrefix(s, "s/") // 误粘 /s/ 前缀自愈:/s/al → s/al → al
	s = strings.Trim(s, "/")
	if s == "" {
		return "", errors.New("slug 不能为空")
	}
	if !siteSlugRe.MatchString(s) {
		return "", errors.New("slug 只能由小写字母、数字、连字符组成(单段、不含斜杠),长度 1-64")
	}
	return s, nil
}

// CertGuard 企业认证守卫:返回非 nil 表示该企业认证未通过,禁止对外发布。
// 由 app 注入 tenant.Service.EnsureCertVerified;site 不直接依赖 tenant 包,避免循环引用。
type CertGuard func(tenantID int64) error

// Service 站点聚合根服务。
type Service struct {
	db            *gorm.DB
	reconcileHook func()    // 自有域名「可签发集合」变更后通知 nginx reconciler 立即对账(可空)
	certGuard     CertGuard // 可空;非空时 PublishSite 强制企业认证已通过(发布是对外动作)
}

func NewService(db *gorm.DB) *Service { return &Service{db: db} }

// SetCertGuard 注入企业认证守卫(app 接 tenant.Service.EnsureCertVerified)。
func (s *Service) SetCertGuard(g CertGuard) { s.certGuard = g }

// SetReconcileHook 注入「企业官网自有域名集合变更」回调(app 接 nginx reconciler.Kick)。
// 域名/ICP/发布状态变化会改变 CertEligibleDomains,触发后使 stock nginx 的 server_name
// 清单即时对账,避免新发布的企业官网域名要等定时兜底才被 nginx 接管。
func (s *Service) SetReconcileHook(fn func()) { s.reconcileHook = fn }

// kickReconcile 触发一次域名清单对账(钩子未注入则无操作)。
func (s *Service) kickReconcile() {
	if s.reconcileHook != nil {
		s.reconcileHook()
	}
}

// ─── Site CRUD ─────────────────────────────────────────────────────────────

// SiteListOpts 列表参数。
type SiteListOpts struct {
	TenantID int64
	Status   string
	Keyword  string
	Page     int
	PageSize int
}

func (s *Service) ListSites(opts SiteListOpts) ([]Site, int64, error) {
	if opts.TenantID <= 0 {
		return nil, 0, errors.New("tenant_id required")
	}
	q := s.db.Model(&Site{}).Where("tenant_id = ?", opts.TenantID)
	if opts.Status != "" {
		q = q.Where("status = ?", opts.Status)
	}
	if k := strings.TrimSpace(opts.Keyword); k != "" {
		like := "%" + k + "%"
		q = q.Where("name LIKE ? OR slug LIKE ?", like, like)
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
	var rows []Site
	err := q.Order("id DESC").Offset((opts.Page - 1) * opts.PageSize).Limit(opts.PageSize).Find(&rows).Error
	return rows, total, err
}

// GetSite 按 (tenantID, id) 取站点。
func (s *Service) GetSite(tenantID, id int64) (*Site, error) {
	if tenantID <= 0 || id <= 0 {
		return nil, errors.New("tenant_id and id required")
	}
	var st Site
	if err := s.db.Where("tenant_id = ?", tenantID).First(&st, id).Error; err != nil {
		return nil, err
	}
	return &st, nil
}

// GetSiteBySlug 按 (tenantID, slug) 取(portal 路径访问用)。
func (s *Service) GetSiteBySlug(tenantID int64, slug string) (*Site, error) {
	slug = strings.TrimSpace(slug)
	if tenantID <= 0 || slug == "" {
		return nil, errors.New("tenant_id and slug required")
	}
	var st Site
	if err := s.db.Where("tenant_id = ? AND slug = ?", tenantID, slug).First(&st).Error; err != nil {
		return nil, err
	}
	return &st, nil
}

// GetSiteForPublic 对外渲染路径用,按 slug 取(不带 tenantID,因为访客没有 tenant 上下文)。
//
// 实现策略:只有 status=published 的站点可被对外查到;查到后调用方再用 site.TenantID 做后续操作。
func (s *Service) GetSiteForPublic(slug string) (*Site, error) {
	slug = strings.TrimSpace(slug)
	if slug == "" {
		return nil, errors.New("slug required")
	}
	var st Site
	if err := s.db.Where("slug = ? AND status = ?", slug, StatusPublished).First(&st).Error; err != nil {
		return nil, err
	}
	return &st, nil
}

// GetSiteByCustomDomain 按自定义域名反查(autocert/Host 中间件用)。
func (s *Service) GetSiteByCustomDomain(host string) (*Site, error) {
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" {
		return nil, errors.New("host required")
	}
	var st Site
	if err := s.db.Where("custom_domain = ? AND status = ?", host, StatusPublished).First(&st).Error; err != nil {
		return nil, err
	}
	return &st, nil
}

// CertEligibleDomains 列出所有"可自动签发证书"的企业官网自有域名:已发布且有 ICP 备案号。
// 口径与 autocert HostPolicy / tls-allowed 一致,供 cron 自动签拉取待签清单。
func (s *Service) CertEligibleDomains() ([]string, error) {
	var rows []string
	err := s.db.Model(&Site{}).
		Where("custom_domain <> '' AND status = ? AND icp_number <> ''", StatusPublished).
		Pluck("custom_domain", &rows).Error
	return rows, err
}

// MarkDomainVerified 落库自有域名 DNS 校验通过时间。
//
// 不走 UpdateSite —— domain_verified_at 不在其字段白名单(白名单刻意拒绝时间戳类字段),
// 经 UpdateSite 会被静默过滤导致写入丢失。这里直接更新该列。
// 不触发 reconciler:CertEligibleDomains 只看 status+icp_number,与 domain_verified_at 无关。
func (s *Service) MarkDomainVerified(tenantID, id int64, at time.Time) error {
	if tenantID <= 0 || id <= 0 {
		return errors.New("tenant_id and id required")
	}
	return s.db.Model(&Site{}).
		Where("tenant_id = ? AND id = ?", tenantID, id).
		Updates(map[string]any{"domain_verified_at": &at, "updated_at": time.Now()}).Error
}

// MaxSitesPerTenant 每个企业最多 1 个官网。
//
// 未来若要给高级套餐企业开放"多站点"(主站 + 落地页),把这个常量改成 5
// 或者读 systemsettings.GetInt("site.max_per_tenant"),无需改其他代码。
const MaxSitesPerTenant = 1

// CreateSite 新建。slug 必填且租户内唯一;每个 tenant 最多 1 个 site。
func (s *Service) CreateSite(st *Site) error {
	if st.TenantID <= 0 {
		return errors.New("tenant_id required")
	}
	st.Name = strings.TrimSpace(st.Name)
	if st.Name == "" {
		return errors.New("name required")
	}
	// slug = /s/{slug}/ 这段 URL 路径。设计上「默认系统自动生成、企业零感知」:
	//   - 留空(常规路径)→ 生成全局唯一 slug;
	//   - 显式传入(高级/兼容老接口)→ 清洗 + 全局查重,占用则报错。
	// 必须「全局」唯一:公开路由 /s/:slug 没有租户上下文(GetSiteForPublic 全局按 slug 取),
	// 仅靠 (tenant_id, slug) 的库级唯一约束挡不住跨租户同 slug 串户。
	if strings.TrimSpace(st.Slug) == "" {
		slug, err := s.generateUniqueSlug(st.TenantID)
		if err != nil {
			return err
		}
		st.Slug = slug
	} else {
		slug, err := sanitizeSlug(st.Slug)
		if err != nil {
			return err
		}
		taken, err := s.slugTakenGlobally(slug, 0)
		if err != nil {
			return err
		}
		if taken {
			return fmt.Errorf("访问路径 %q 已被占用,请换一个或留空自动生成", slug)
		}
		st.Slug = slug
	}
	if st.Status == "" {
		st.Status = StatusDraft
	}
	// 数量上限校验
	var n int64
	if err := s.db.Model(&Site{}).Where("tenant_id = ?", st.TenantID).Count(&n).Error; err != nil {
		return err
	}
	if int(n) >= MaxSitesPerTenant {
		return errors.New("已达上限:每个企业仅允许 1 个官网。若需要新建,请先删除旧站点。")
	}
	return s.db.Create(st).Error
}

// slugTakenGlobally 判断某 slug 是否已被任一租户的「活跃」站点占用(可排除 excludeID 自身)。
//
// 故意是「全局」查重而非按租户:公开路由 /s/:slug 没有租户上下文、GetSiteForPublic 全局按 slug
// 反查,所以 slug 跨租户也必须唯一,否则 /s/{slug}/ 会随机命中另一家企业的官网(串户)。
// GORM 软删模型会自动带 deleted_at IS NULL,故只统计活跃站点,与 uk_sites_active_tenant_slug 同口径。
func (s *Service) slugTakenGlobally(slug string, excludeID int64) (bool, error) {
	q := s.db.Model(&Site{}).Where("slug = ?", slug)
	if excludeID > 0 {
		q = q.Where("id <> ?", excludeID)
	}
	var n int64
	if err := q.Count(&n).Error; err != nil {
		return false, err
	}
	return n > 0, nil
}

// generateUniqueSlug 生成「全局唯一」站点 slug,作为创建时的默认值(企业零感知,不再手填)。
//
// 基底用 t{租户ID}:每租户最多 1 个官网 ⇒ 天然全局唯一,且短、稳定、URL 安全(纯小写字母数字)。
// 万一基底已被占用(历史脏数据 / 未来放开多站点),依次追加后缀 t{tid}-2、t{tid}-3…… 直到不撞为止。
func (s *Service) generateUniqueSlug(tenantID int64) (string, error) {
	if tenantID <= 0 {
		return "", errors.New("tenant_id required")
	}
	base := fmt.Sprintf("t%d", tenantID)
	candidate := base
	for i := 2; i < 1000; i++ {
		taken, err := s.slugTakenGlobally(candidate, 0)
		if err != nil {
			return "", err
		}
		if !taken {
			return candidate, nil
		}
		candidate = fmt.Sprintf("%s-%d", base, i)
	}
	return "", errors.New("无法生成唯一访问路径,请稍后重试")
}

// UpdateSite 更新允许字段。
//
// 安全:走白名单,拒绝时间戳类字段(前端可能发 ISO 8601 字符串,MySQL TIMESTAMP 列不收)
// 以及 tenant_id / id / slug 等关键标识(slug 一旦确定不允许改,避免外链 404)。
//
// status 刻意不在白名单内:发布/下线是「对外动作」,必须走带认证门禁的 PublishSite /
// SuspendSite 专用方法。否则未认证企业可经 PUT /sites/:id 直接写 status=published,
// 绕过 publish 路由上的 CertVerifiedGate 对外发布(且跳过 publish_log 快照=无审计发布)。
func (s *Service) UpdateSite(tenantID, id int64, updates map[string]any) error {
	if tenantID <= 0 || id <= 0 {
		return errors.New("tenant_id and id required")
	}
	allowed := map[string]bool{
		"name": true, "template_code": true, "theme_id": true,
		"custom_domain": true, "icp_number": true, "gongan_beian": true,
		"settings": true,
	}
	jsonCols := map[string]bool{"settings": true}
	filtered, err := pickAndMarshal(updates, allowed, jsonCols)
	if err != nil {
		return err
	}
	if len(filtered) == 0 {
		return nil
	}
	// 自有域名「入库即合法」:归一化 + 格式校验(与 branding / nginx reconciler 同口径),
	// 非法直接返错,不依赖下游正则兜底。空串(清除域名)放行。
	if v, ok := filtered["custom_domain"]; ok {
		host := normalizeSiteDomain(fmt.Sprint(v))
		if host != "" && !isValidSiteDomain(host) {
			return errors.New("custom_domain 格式非法")
		}
		// 自有域名跨站点唯一(0082 已加 DB 兜底):预检他站占用,给友好提示而非原始 1062。
		// Count 经 GORM 软删过滤,只计活跃站点;排除自身 id。
		if host != "" {
			var cnt int64
			if err := s.db.Model(&Site{}).Where("custom_domain = ? AND id <> ?", host, id).Count(&cnt).Error; err != nil {
				return err
			}
			if cnt > 0 {
				return errors.New("该自有域名已被其它站点占用,请更换或先在原站点解绑")
			}
		}
		filtered["custom_domain"] = host // 写归一化后的小写无端口值
	}
	filtered["updated_at"] = time.Now()
	if err := s.db.Model(&Site{}).Where("tenant_id = ? AND id = ?", tenantID, id).Updates(filtered).Error; err != nil {
		if strings.Contains(err.Error(), "Duplicate entry") {
			return errors.New("该自有域名已被其它站点占用,请更换或先在原站点解绑") // 并发兜底
		}
		return err
	}
	// 仅当改动了影响「可签发集合」的字段(自有域名 / ICP)时才对账,避免改名等无关编辑空跑。
	// status 不再经此方法改动(发布/下线走 PublishSite/SuspendSite,二者各自 kickReconcile)。
	if _, ok := filtered["custom_domain"]; ok {
		s.kickReconcile()
	} else if _, ok := filtered["icp_number"]; ok {
		s.kickReconcile()
	}
	return nil
}

// pickAndMarshal 实现"白名单 + JSON 列自动 marshal"。
//
// 前端通过 gin 反序列化后,JSON 字段会变成 []any / map[string]any。
// GORM 把这些直接传给 MySQL driver,driver 不知道怎么编码 slice/map 到 JSON 列,
// 触发 Error 1241 (Operand should contain 1 column(s))。本函数对 jsonCols 里的字段
// 显式 json.Marshal 成 []byte,再交给 GORM,driver 直接当字符串写入 JSON 列。
func pickAndMarshal(updates map[string]any, allowed, jsonCols map[string]bool) (map[string]any, error) {
	out := make(map[string]any, len(updates))
	for k, v := range updates {
		if !allowed[k] {
			continue
		}
		if jsonCols[k] {
			switch x := v.(type) {
			case nil:
				out[k] = nil
			case []byte:
				out[k] = x
			case json.RawMessage:
				out[k] = []byte(x)
			case string:
				out[k] = []byte(x)
			default:
				b, err := json.Marshal(x)
				if err != nil {
					return nil, fmt.Errorf("marshal %s: %w", k, err)
				}
				out[k] = b
			}
		} else {
			out[k] = v
		}
	}
	return out, nil
}

// PublishSite 发布站点 — 设 status=published + published_at=now + version+1 + 写 publish_log。
//
// 这个方法专门给 portal「发布」按钮用,避免前端拿 ISO 8601 字符串塞 TIMESTAMP 列(MySQL
// 不接受形如 "2026-05-21T17:04:51.663Z" 的 string 值)。
//
// 同时把该 site 所有 status=draft 的 page 都升到 published。
func (s *Service) PublishSite(tenantID, id, userID int64, note string) (*Site, error) {
	if tenantID <= 0 || id <= 0 {
		return nil, errors.New("tenant_id and id required")
	}
	// 认证守卫(服务层不变量):发布是对外动作,与 HTTP 中间件 CertVerifiedGate 同语义。
	// 即便未来有不经 publish 路由的调用方,也无法绕过认证让站点对外可见。
	if s.certGuard != nil {
		if err := s.certGuard(tenantID); err != nil {
			return nil, err
		}
	}
	now := time.Now()

	var st Site
	if err := s.db.Where("tenant_id = ?", tenantID).First(&st, id).Error; err != nil {
		return nil, err
	}
	newVer := st.PublishedVersion + 1

	err := s.db.Transaction(func(tx *gorm.DB) error {
		// 1. 主表
		if err := tx.Model(&Site{}).Where("id = ?", id).Updates(map[string]any{
			"status":            StatusPublished,
			"published_at":      &now,
			"published_version": newVer,
			"updated_at":        now,
		}).Error; err != nil {
			return err
		}
		// 2. 子页面也升 published(只升 draft 的,不动 suspended)
		if err := tx.Model(&Page{}).Where("site_id = ? AND status = ?", id, StatusDraft).
			Update("status", StatusPublished).Error; err != nil {
			return err
		}
		// 3. snapshot pages.layout 到 publish_log 便于回滚
		var pages []Page
		if err := tx.Where("site_id = ?", id).Find(&pages).Error; err != nil {
			return err
		}
		snap := map[string]any{
			"site": map[string]any{
				"id": id, "name": st.Name, "slug": st.Slug, "theme_id": st.ThemeID,
			},
			"pages": pages,
		}
		snapJSON, _ := json.Marshal(snap)
		log := &PublishLog{
			SiteID: id, Version: newVer, Snapshot: snapJSON,
			PublishedBy: userID, Note: note, CreatedAt: now,
		}
		return tx.Create(log).Error
	})
	if err != nil {
		return nil, err
	}

	st.Status = StatusPublished
	st.PublishedAt = &now
	st.PublishedVersion = newVer
	// 站点转为 published → 若有自有域名 + ICP 则进入「应被 nginx 接管」集合,即时对账。
	s.kickReconcile()
	return &st, nil
}

// SuspendSite 把已发布站点改回 draft / suspended。
func (s *Service) SuspendSite(tenantID, id int64, status string) error {
	if status != StatusDraft && status != StatusSuspended {
		return errors.New("status must be draft or suspended")
	}
	if err := s.db.Model(&Site{}).Where("tenant_id = ? AND id = ?", tenantID, id).
		Updates(map[string]any{
			"status":     status,
			"updated_at": time.Now(),
		}).Error; err != nil {
		return err
	}
	// 下线 → 退出「应被 nginx 接管」集合,即时对账(从 server_name 清单移除)。
	s.kickReconcile()
	return nil
}

// DeleteSite 软删站点(GORM DeletedAt 自动处理)。
func (s *Service) DeleteSite(tenantID, id int64) error {
	res := s.db.Where("tenant_id = ?", tenantID).Delete(&Site{}, id)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return errors.New("not found")
	}
	// 删除已发布站点 → 退出「应被 nginx 接管」集合,即时对账。
	s.kickReconcile()
	return nil
}

// ─── Theme CRUD ────────────────────────────────────────────────────────────

// ListSystemThemes 列出全部系统级主题(owner_tenant_id=0)。
func (s *Service) ListSystemThemes() ([]Theme, error) {
	var rows []Theme
	err := s.db.Where("owner_tenant_id = 0 AND enabled = 1").
		Order("sort_order ASC, id ASC").Find(&rows).Error
	return rows, err
}

// ListThemesForTenant 列出系统级 + 该租户自定义主题。
func (s *Service) ListThemesForTenant(tenantID int64) ([]Theme, error) {
	if tenantID <= 0 {
		return nil, errors.New("tenant_id required")
	}
	var rows []Theme
	err := s.db.Where("enabled = 1 AND (owner_tenant_id = 0 OR owner_tenant_id = ?)", tenantID).
		Order("owner_tenant_id ASC, sort_order ASC, id ASC").Find(&rows).Error
	return rows, err
}

// GetTheme 按 id 取主题(任意租户可读,因为可能引用系统主题)。
func (s *Service) GetTheme(id int64) (*Theme, error) {
	if id <= 0 {
		return nil, errors.New("id required")
	}
	var t Theme
	if err := s.db.First(&t, id).Error; err != nil {
		return nil, err
	}
	return &t, nil
}

// GetThemeByCode 按 code 取系统主题(用于 M4 fork 流程)。
func (s *Service) GetThemeByCode(code string) (*Theme, error) {
	code = strings.TrimSpace(code)
	if code == "" {
		return nil, errors.New("code required")
	}
	var t Theme
	if err := s.db.Where("code = ?", code).First(&t).Error; err != nil {
		return nil, err
	}
	return &t, nil
}

// CreateTheme 新建主题。
func (s *Service) CreateTheme(t *Theme) error {
	t.Name = strings.TrimSpace(t.Name)
	if t.Name == "" {
		return errors.New("name required")
	}
	if len(t.Tokens) == 0 {
		return errors.New("tokens required")
	}
	if t.Enabled == 0 {
		t.Enabled = 1
	}
	return s.db.Create(t).Error
}

// UpdateTheme 更新允许字段。系统主题(owner_tenant_id=0)只允许超管改;调用方层强制。
func (s *Service) UpdateTheme(id int64, updates map[string]any) error {
	if id <= 0 {
		return errors.New("id required")
	}
	delete(updates, "id")
	delete(updates, "owner_tenant_id")
	delete(updates, "is_system")
	updates["updated_at"] = time.Now()
	return s.db.Model(&Theme{}).Where("id = ?", id).Updates(updates).Error
}

// ─── Page CRUD ─────────────────────────────────────────────────────────────

// ListPages 列出指定 site 下的全部页面(按 sort_order 升序)。
func (s *Service) ListPages(siteID int64) ([]Page, error) {
	if siteID <= 0 {
		return nil, errors.New("site_id required")
	}
	var rows []Page
	err := s.db.Where("site_id = ?", siteID).Order("sort_order ASC, id ASC").Find(&rows).Error
	return rows, err
}

// GetPage 按 (siteID, id) 取。
func (s *Service) GetPage(siteID, id int64) (*Page, error) {
	if siteID <= 0 || id <= 0 {
		return nil, errors.New("site_id and id required")
	}
	var p Page
	if err := s.db.Where("site_id = ?", siteID).First(&p, id).Error; err != nil {
		return nil, err
	}
	return &p, nil
}

// GetPageByPath 按 (siteID, path) 取(对外渲染入口用)。
func (s *Service) GetPageByPath(siteID int64, path string) (*Page, error) {
	if siteID <= 0 || path == "" {
		return nil, errors.New("site_id and path required")
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	var p Page
	if err := s.db.Where("site_id = ? AND path = ?", siteID, path).First(&p).Error; err != nil {
		return nil, err
	}
	return &p, nil
}

// CanonicalPagePath 把页面 path 归一化为「对外渲染查表」使用的规范形式,是「写入态」与
// 「查询态」不漂移的唯一收口。规则必须与 siterender.normalizeSubPath 完全一致:
//   - 去首尾空白;
//   - 确保前导 "/";
//   - 去掉末尾 "/"(根路径 "/" 除外)。
//
// 存在根因:对外渲染入口 normalizeSubPath 会先把请求路径末尾斜杠剥掉再查库(/about/ → 查 /about),
// 而历史上 CreatePage/UpdatePage 原样存储用户输入,末尾带斜杠的 path(如 "/about/")就永远
// 匹配不到 → 页面 404。这里在「写入侧」做同口径归一,与渲染侧共用本函数,双侧对齐、杜绝再漂移。
func CanonicalPagePath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return "/"
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	if len(p) > 1 && strings.HasSuffix(p, "/") {
		p = strings.TrimRight(p, "/")
	}
	if p == "" { // 输入形如 "///":TrimRight 后为空,回落根路径
		p = "/"
	}
	return p
}

// CreatePage 新建。
func (s *Service) CreatePage(p *Page) error {
	if p.SiteID <= 0 {
		return errors.New("site_id required")
	}
	// path 与对外渲染查表同口径归一(去末尾斜杠等),否则「存 /about/、查 /about」永远查不到 → 页面 404。
	p.Path = CanonicalPagePath(p.Path)
	p.Name = strings.TrimSpace(p.Name)
	if p.Name == "" {
		return errors.New("name required")
	}
	if len(p.Layout) == 0 {
		p.Layout = []byte("[]")
	}
	if p.Status == "" {
		p.Status = StatusDraft
	}
	return s.db.Create(p).Error
}

// UpdatePage 更新允许字段(白名单防御,同 UpdateSite)。
func (s *Service) UpdatePage(siteID, id int64, updates map[string]any) error {
	if siteID <= 0 || id <= 0 {
		return errors.New("site_id and id required")
	}
	allowed := map[string]bool{
		"path": true, "name": true, "template_code": true,
		"layout": true, "seo_title": true, "seo_description": true,
		"og_image_url": true, "sort_order": true, "status": true, "is_home": true,
		"schema_jsonld": true,
	}
	jsonCols := map[string]bool{"layout": true, "schema_jsonld": true}
	// path 与 CreatePage / 对外渲染查表同口径归一(去末尾斜杠等)。本次 bug 即经此路径进来:
	// 编辑器把 path 存成 "/about/",而渲染侧查 "/about" → 永远查不到 → 页面 404。
	// 非字符串(null/数字等畸形/恶意请求)必须显式报错,不能静默跳过归一:否则 null 会写进
	// NOT NULL 列报错、数字会存成无前导斜杠的值(如 "123")→ 渲染侧永远匹配不到 → 页面不可达。
	if v, ok := updates["path"]; ok {
		str, isStr := v.(string)
		if !isStr {
			return errors.New("path must be a string")
		}
		updates["path"] = CanonicalPagePath(str)
	}
	// 结构化数据(schema.org JSON-LD)入库前校验 + 空值归一:
	//   - 空 / 纯空白 → 落 NULL(清除该页结构化数据);
	//   - 非空 → 必须是带 @context 的合法 JSON 对象/数组,否则拒绝(防把坏 JSON 写进 JSON 列报 3140)。
	if v, ok := updates["schema_jsonld"]; ok {
		raw := schemaUpdateBytes(v)
		if strings.TrimSpace(string(raw)) == "" {
			updates["schema_jsonld"] = nil // pickAndMarshal 的 nil 分支 → 写 NULL
		} else if err := ValidateSchemaJSONLD(raw); err != nil {
			return err
		}
	}
	filtered, err := pickAndMarshal(updates, allowed, jsonCols)
	if err != nil {
		return err
	}
	if len(filtered) == 0 {
		return nil
	}
	filtered["updated_at"] = time.Now()
	return s.db.Model(&Page{}).Where("site_id = ? AND id = ?", siteID, id).Updates(filtered).Error
}

// DeletePage 软删页面。
func (s *Service) DeletePage(siteID, id int64) error {
	res := s.db.Where("site_id = ?", siteID).Delete(&Page{}, id)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return errors.New("not found")
	}
	return nil
}

// ─── ArticleCollection CRUD ────────────────────────────────────────────────

// ListCollections 列出指定 site 下的全部文章集合。
func (s *Service) ListCollections(tenantID, siteID int64) ([]ArticleCollection, error) {
	if tenantID <= 0 {
		return nil, errors.New("tenant_id required")
	}
	q := s.db.Where("tenant_id = ?", tenantID)
	if siteID > 0 {
		q = q.Where("site_id = ?", siteID)
	}
	var rows []ArticleCollection
	err := q.Order("id DESC").Find(&rows).Error
	return rows, err
}

// GetCollection 按 (tenantID, id) 取。
func (s *Service) GetCollection(tenantID, id int64) (*ArticleCollection, error) {
	if tenantID <= 0 || id <= 0 {
		return nil, errors.New("tenant_id and id required")
	}
	var c ArticleCollection
	if err := s.db.Where("tenant_id = ?", tenantID).First(&c, id).Error; err != nil {
		return nil, err
	}
	return &c, nil
}

// CreateCollection 新建文章集合。
func (s *Service) CreateCollection(c *ArticleCollection) error {
	if c.TenantID <= 0 || c.SiteID <= 0 {
		return errors.New("tenant_id and site_id required")
	}
	c.Name = strings.TrimSpace(c.Name)
	if c.Name == "" {
		return errors.New("name required")
	}
	if c.Sort == "" {
		c.Sort = SortNewest
	}
	return s.db.Create(c).Error
}

// UpdateCollection 更新(白名单 + JSON 列 marshal,与 UpdateSite/UpdatePage 一致)。
func (s *Service) UpdateCollection(tenantID, id int64, updates map[string]any) error {
	if tenantID <= 0 || id <= 0 {
		return errors.New("tenant_id and id required")
	}
	allowed := map[string]bool{
		"name": true, "description": true,
		"filter": true, "manual_ids": true, "sort": true,
	}
	jsonCols := map[string]bool{"filter": true, "manual_ids": true}
	filtered, err := pickAndMarshal(updates, allowed, jsonCols)
	if err != nil {
		return err
	}
	if len(filtered) == 0 {
		return nil
	}
	filtered["updated_at"] = time.Now()
	return s.db.Model(&ArticleCollection{}).Where("tenant_id = ? AND id = ?", tenantID, id).Updates(filtered).Error
}

// DeleteCollection 软删。
func (s *Service) DeleteCollection(tenantID, id int64) error {
	res := s.db.Where("tenant_id = ?", tenantID).Delete(&ArticleCollection{}, id)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return errors.New("not found")
	}
	return nil
}

// ─── PublishLog ────────────────────────────────────────────────────────────

// AppendPublishLog 写一条发布历史。M4 起会被 Publish 流程调用。
func (s *Service) AppendPublishLog(log *PublishLog) error {
	if log.SiteID <= 0 {
		return errors.New("site_id required")
	}
	if len(log.Snapshot) == 0 {
		log.Snapshot = []byte("{}")
	}
	return s.db.Create(log).Error
}

// ListPublishLogs 倒序列出最近 N 次发布(便于回滚选择)。
func (s *Service) ListPublishLogs(siteID int64, limit int) ([]PublishLog, error) {
	if siteID <= 0 {
		return nil, errors.New("site_id required")
	}
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	var rows []PublishLog
	err := s.db.Where("site_id = ?", siteID).Order("version DESC, id DESC").Limit(limit).Find(&rows).Error
	return rows, err
}

// IsErrNotFound 把 gorm 的 ErrRecordNotFound 暴露给 handler 层,便于返回 404 而非 500。
func IsErrNotFound(err error) bool { return errors.Is(err, gorm.ErrRecordNotFound) }
