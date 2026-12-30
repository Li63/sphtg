// Package douyinlife reads a tenant's authorized Douyin Life leads overview.
// It is deliberately separate from the self-media publishing account store.
package douyinlife

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/go-rod/rod"
	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/domain/metric/prober"
	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/infra/browser"
	"github.com/yuanxujie/geo-system/internal/pkg/crypto"
)

const (
	origin   = "https://life.douyin.com"
	homePath = "/p/liteapp/leads_analysis/home"
)

var groupIDPattern = regexp.MustCompile(`^[0-9]{1,32}$`)

var (
	ErrNotBound            = errors.New("尚未绑定抖音来客")
	ErrGroupConflict       = errors.New("已绑定其他商家主体")
	ErrLoginRequired       = errors.New("抖音来客登录态已失效或无权访问该主体")
	ErrAccessDenied        = errors.New("当前来客账号无权访问该商家主体")
	ErrMerchantNotSelected = errors.New("请先在抖音来客官方页面选择要绑定的公司")
	errInitialNavigation   = errors.New("来客概览初次导航失败")
	errRestoredNavigation  = errors.New("来客概览恢复登录态后导航失败")
)

type Binding struct {
	TenantID          int64     `gorm:"primaryKey;column:tenant_id"`
	GroupID           string    `gorm:"column:group_id"`
	GroupName         string    `gorm:"column:group_name"`
	CredentialsCipher string    `gorm:"column:credentials_cipher"`
	Status            string    `gorm:"column:status"`
	CreatedAt         time.Time `gorm:"column:created_at"`
	UpdatedAt         time.Time `gorm:"column:updated_at"`
}

func (Binding) TableName() string { return "douyin_life_bindings" }

type PublicBinding struct {
	GroupID   string    `json:"group_id"`
	GroupName string    `json:"group_name"`
	Status    string    `json:"status"`
	Accounts  []Account `json:"accounts"`
}

type Account struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type Metric struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Value string `json:"value"`
	Unit  string `json:"unit,omitempty"`
}

type Column struct {
	Key   string `json:"key"`
	Label string `json:"label"`
}

type Section struct {
	Status  string              `json:"status"`
	Error   string              `json:"error,omitempty"`
	Metrics []Metric            `json:"metrics,omitempty"`
	Columns []Column            `json:"columns,omitempty"`
	Rows    []map[string]string `json:"rows,omitempty"`
}

type Overview struct {
	StartDate string `json:"start_date"`
	EndDate   string `json:"end_date"`
	AccountID string `json:"account_id"`
	// SourceAt is the time this browser read the official page, not the
	// upstream statistics' last processing timestamp.
	SourceAt *time.Time         `json:"source_at,omitempty"`
	Sections map[string]Section `json:"sections"`
}

type Service struct {
	DB      *gorm.DB
	Cipher  *crypto.Cipher
	Browser *browser.Manager
}

// ParseGroupID permits only the known official overview path. A bare numeric
// group ID is accepted for a user who copied it from the official URL.
func ParseGroupID(overviewURL, groupID string) (string, error) {
	groupID = strings.TrimSpace(groupID)
	if overviewURL != "" {
		u, err := url.Parse(strings.TrimSpace(overviewURL))
		if err != nil || u.Scheme != "https" || u.Hostname() != "life.douyin.com" ||
			u.Port() != "" || u.User != nil || u.Path != homePath {
			return "", errors.New("请粘贴抖音来客官方概览页 URL")
		}
		values := u.Query()["groupid"]
		if len(values) != 1 || !groupIDPattern.MatchString(values[0]) {
			return "", errors.New("概览页 URL 缺少有效 groupid")
		}
		if groupID != "" && groupID != values[0] {
			return "", errors.New("group_id 与概览页 URL 不一致")
		}
		groupID = values[0]
	}
	if !groupIDPattern.MatchString(groupID) {
		return "", errors.New("需要有效的商家主体 group_id 或官方概览页 URL")
	}
	return groupID, nil
}

func HomeURL(groupID string) string {
	return origin + homePath + "?groupid=" + url.QueryEscape(groupID) + "&life_biz_view_id=10&life_account_biz_ids="
}

func OfficialEntryURL() string { return origin + "/" }

// GroupIDFromOfficialURL reads the company selected inside the official app.
// It is only a candidate: ValidateCredential must still prove access to that
// exact company and its overview before a binding is saved.
func GroupIDFromOfficialURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() != "life.douyin.com" || u.Port() != "" || u.User != nil ||
		(!strings.HasPrefix(u.Path, "/p/liteapp/") && u.Path != "/p/settle-v2") {
		return "", ErrMerchantNotSelected
	}
	values := u.Query()["groupid"]
	if len(values) != 1 || !groupIDPattern.MatchString(values[0]) {
		return "", ErrMerchantNotSelected
	}
	return values[0], nil
}

func CurrentOfficialGroupID(page *rod.Page) (string, error) {
	res, err := page.Timeout(5 * time.Second).Eval(`() => location.href`)
	if err != nil {
		return "", ErrMerchantNotSelected
	}
	return GroupIDFromOfficialURL(res.Value.Str())
}

// DiscoverGroupID replays an imported login state at the official entry page.
// The account's selected company comes from the official redirect, never from
// the client request. A successful redirect alone does not authorize binding.
func (s *Service) DiscoverGroupID(ctx context.Context, tenantID int64, bundle platform.CookieBundle) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	raw, err := json.Marshal(bundle)
	if err != nil {
		return "", err
	}
	page, release, err := s.NewPage(tenantID, raw, "merchant-discovery")
	if err != nil {
		return "", err
	}
	defer release()
	if err := ApplyBundle(page, bundle); err != nil {
		return "", err
	}
	if err := page.Timeout(30 * time.Second).Navigate(OfficialEntryURL()); err != nil && !LifePageAvailable(page) {
		return "", ErrMerchantNotSelected
	}
	if err := RestoreStorage(page, bundle); err != nil {
		return "", err
	}
	if err := page.Timeout(30 * time.Second).Navigate(OfficialEntryURL()); err != nil && !LifePageAvailable(page) {
		return "", ErrMerchantNotSelected
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if groupID, err := CurrentOfficialGroupID(page); err == nil {
			return groupID, nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	return "", ErrMerchantNotSelected
}

func (s *Service) GetBinding(ctx context.Context, tenantID int64) (*Binding, error) {
	var b Binding
	err := s.DB.WithContext(ctx).Where("tenant_id = ?", tenantID).First(&b).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotBound
	}
	if err != nil {
		return nil, err
	}
	return &b, nil
}

func (s *Service) PublicBinding(ctx context.Context, tenantID int64) (*PublicBinding, error) {
	b, err := s.GetBinding(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	public := &PublicBinding{GroupID: b.GroupID, GroupName: b.GroupName, Status: b.Status, Accounts: []Account{}}
	if b.Status != "active" {
		return public, nil
	}
	bundle, _, err := s.Credential(ctx, tenantID)
	if err != nil {
		return public, nil
	}
	raw, err := json.Marshal(bundle)
	if err != nil {
		return public, nil
	}
	page, release, err := s.NewPage(tenantID, raw, "account-options")
	if err != nil {
		return public, nil
	}
	defer release()
	capture, err := StartCapture(page, b.GroupID, "", "", "")
	if err != nil {
		return public, nil
	}
	if _, err = Visit(page, b.GroupID, bundle); err != nil {
		return public, nil
	}
	if !capture.WaitForAccount(3 * time.Second) {
		return public, nil
	}
	options, ok := capture.AccountOptions()
	if !ok {
		_ = openAccountDropdown(page)
		options, ok = capture.WaitForAccountOptions(5 * time.Second)
	}
	if ok {
		public.Accounts = options
	}
	return public, nil
}

func aad(tenantID int64) []byte { return []byte(fmt.Sprintf("douyin-life:%d", tenantID)) }

func (s *Service) SaveVerified(ctx context.Context, tenantID int64, groupID, groupName string, bundle platform.CookieBundle) error {
	if len(bundle.Cookies) == 0 {
		return ErrLoginRequired
	}
	if groupName == "" {
		groupName = groupID
	}
	raw, err := json.Marshal(bundle)
	if err != nil {
		return err
	}
	encrypted, err := s.Cipher.EncryptWithAAD(raw, aad(tenantID))
	if err != nil {
		return err
	}
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var existing Binding
		err := tx.Where("tenant_id = ?", tenantID).First(&existing).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err == nil && existing.GroupID != groupID {
			return ErrGroupConflict
		}
		if err == nil {
			return tx.Model(&Binding{}).Where("tenant_id = ?", tenantID).
				Updates(map[string]any{"credentials_cipher": encrypted, "group_name": groupName, "status": "active"}).Error
		}
		return tx.Create(&Binding{TenantID: tenantID, GroupID: groupID, GroupName: groupName, CredentialsCipher: encrypted, Status: "active"}).Error
	})
}

func (s *Service) MarkExpired(ctx context.Context, tenantID int64) {
	_ = s.DB.WithContext(ctx).Model(&Binding{}).Where("tenant_id = ?", tenantID).Update("status", "expired").Error
}

func (s *Service) Credential(ctx context.Context, tenantID int64) (platform.CookieBundle, *Binding, error) {
	b, err := s.GetBinding(ctx, tenantID)
	if err != nil {
		return platform.CookieBundle{}, nil, err
	}
	if b.Status == "expired" {
		return platform.CookieBundle{}, b, ErrLoginRequired
	}
	raw, err := s.Cipher.DecryptWithAAD(b.CredentialsCipher, aad(tenantID))
	if err != nil {
		return platform.CookieBundle{}, nil, err
	}
	var bundle platform.CookieBundle
	if err := json.Unmarshal(raw, &bundle); err != nil {
		return platform.CookieBundle{}, nil, err
	}
	return bundle, b, nil
}

// NewPage allocates a credential-scoped incognito context. For login sessions,
// pass a fresh random scope so an old session can never be reused accidentally.
func (s *Service) NewPage(tenantID int64, material []byte, scope string) (*rod.Page, func(), error) {
	nonce := make([]byte, 16)
	if _, err := rand.Read(nonce); err != nil {
		return nil, nil, err
	}
	scope = "douyin-life:" + scope + ":" + hex.EncodeToString(nonce)
	b, err := s.Browser.MetricIsolatedContextForWithProxy(tenantID, "", material, scope)
	if err != nil {
		return nil, nil, err
	}
	page, err := b.NewPage()
	if err != nil {
		_ = s.Browser.DiscardMetricContext(tenantID, "", material, scope)
		return nil, nil, err
	}
	release := func() {
		_ = page.Timeout(5 * time.Second).Close()
		_ = s.Browser.DiscardMetricContext(tenantID, "", material, scope)
	}
	return page, release, nil
}

func ApplyBundle(page *rod.Page, b platform.CookieBundle) error {
	if err := prober.ApplyCookies(page, b); err != nil {
		return err
	}
	return nil
}

// CollectBundle exports HttpOnly cookies from the isolated browser context.
func CollectBundle(page *rod.Page) (platform.CookieBundle, error) {
	cookies, err := page.Browser().GetCookies()
	if err != nil {
		return platform.CookieBundle{}, err
	}
	out := platform.CookieBundle{Domain: "life.douyin.com", PrimaryOrigin: origin, CapturedAt: time.Now(), Cookies: make([]platform.Cookie, 0, len(cookies))}
	for _, c := range cookies {
		out.Cookies = append(out.Cookies, platform.Cookie{Name: c.Name, Value: c.Value, Domain: c.Domain, Path: c.Path, Secure: c.Secure, HttpOnly: c.HTTPOnly})
	}
	out.LocalStorage, out.SessionStorage = prober.CollectStorage(page)
	return out, nil
}

func RestoreStorage(page *rod.Page, b platform.CookieBundle) error {
	local, session := b.StorageForOrigin(origin)
	payload, err := json.Marshal(map[string]map[string]string{"local": local, "session": session})
	if err != nil {
		return err
	}
	_, err = page.Eval(`(raw) => { const v=JSON.parse(raw); for (const [k,x] of Object.entries(v.local || {})) localStorage.setItem(k,x); for (const [k,x] of Object.entries(v.session || {})) sessionStorage.setItem(k,x); return true }`, string(payload))
	return err
}

// LifePageAvailable accepts a navigation timeout only when the official page
// has already rendered. The later merchant and response checks still decide
// whether the credential is valid and which statistics may be returned.
func LifePageAvailable(page *rod.Page) bool {
	res, err := page.Timeout(3 * time.Second).Eval(`() =>
		location.hostname === 'life.douyin.com' && !!document.body && document.body.childElementCount > 0`)
	return err == nil && res.Value.Bool()
}

// retryReadOnlyNavigation retries only a navigation deadline. The second
// attempt uses the same page and URL; all merchant, auth and BFF checks remain
// in Visit and its caller. A rendered official page may be used despite a
// navigation deadline because some unrelated resources never finish loading.
func retryReadOnlyNavigation(navigate func() error, available func() bool) error {
	for attempt := 0; attempt < 2; attempt++ {
		err := navigate()
		if err == nil || available() {
			return nil
		}
		if !errors.Is(err, context.DeadlineExceeded) || attempt == 1 {
			return err
		}
	}
	return context.DeadlineExceeded
}

func navigateOverview(page *rod.Page, groupID string) error {
	return retryReadOnlyNavigation(
		func() error { return page.Timeout(30 * time.Second).Navigate(HomeURL(groupID)) },
		func() bool { return LifePageAvailable(page) },
	)
}

// Visit opens only the fixed official overview URL. The credentials and
// selected group never appear in logs or an arbitrary caller-supplied URL.
func Visit(page *rod.Page, groupID string, bundle platform.CookieBundle) (DOMSnapshot, error) {
	if err := ApplyBundle(page, bundle); err != nil {
		return DOMSnapshot{}, err
	}
	// Opening the site root can wait indefinitely for unrelated modules. The
	// known overview path is the same entry point used by interactive login.
	// Visit it once to establish the origin before restoring storage, then
	// revisit it so the official app reads the restored values at startup.
	if err := navigateOverview(page, groupID); err != nil {
		return DOMSnapshot{}, fmt.Errorf("%w: %w", errInitialNavigation, err)
	}
	if err := RestoreStorage(page, bundle); err != nil {
		return DOMSnapshot{}, err
	}
	if err := navigateOverview(page, groupID); err != nil {
		return DOMSnapshot{}, fmt.Errorf("%w: %w", errRestoredNavigation, err)
	}
	deadline := time.Now().Add(25 * time.Second)
	for time.Now().Before(deadline) {
		snap, err := SnapshotDOM(page.Timeout(5 * time.Second))
		if err == nil && ValidPage(snap) == nil {
			location, locErr := page.Timeout(5 * time.Second).Eval(`() => location.href`)
			if locErr != nil {
				return DOMSnapshot{}, locErr
			}
			u, parseErr := url.Parse(location.Value.Str())
			if parseErr != nil || u.Hostname() != "life.douyin.com" || u.Path != homePath || u.Query().Get("groupid") != groupID {
				return DOMSnapshot{}, ErrLoginRequired
			}
			return snap, nil
		}
		time.Sleep(500 * time.Millisecond)
	}
	// A missing metrics DOM may mean a site redesign or a transient outage.
	// Only a proven redirect away from this merchant's overview is treated as
	// an expired login.
	if location, err := page.Timeout(5 * time.Second).Eval(`() => location.href`); err == nil {
		u, parseErr := url.Parse(location.Value.Str())
		if parseErr == nil && (u.Hostname() != "life.douyin.com" || u.Path != homePath || u.Query().Get("groupid") != groupID) {
			return DOMSnapshot{}, ErrLoginRequired
		}
	}
	return DOMSnapshot{}, errors.New("抖音来客概览未加载或页面结构已变化")
}

func (s *Service) ValidateCredential(ctx context.Context, tenantID int64, groupID string, bundle platform.CookieBundle) (DOMSnapshot, platform.CookieBundle, error) {
	raw, err := json.Marshal(bundle)
	if err != nil {
		return DOMSnapshot{}, platform.CookieBundle{}, err
	}
	page, release, err := s.NewPage(tenantID, raw, "credential-check")
	if err != nil {
		return DOMSnapshot{}, platform.CookieBundle{}, err
	}
	defer release()
	capture, err := StartCapture(page, groupID, "", "", "")
	if err != nil {
		return DOMSnapshot{}, platform.CookieBundle{}, err
	}
	snap, err := Visit(page, groupID, bundle)
	if err != nil {
		if capture.AuthStatus() == 403 {
			return DOMSnapshot{}, platform.CookieBundle{}, ErrAccessDenied
		}
		return DOMSnapshot{}, platform.CookieBundle{}, err
	}
	responses := capture.WaitForAll(8 * time.Second)
	verified := capture.WaitForAccount(3 * time.Second)
	if capture.AuthStatus() == 403 {
		return DOMSnapshot{}, platform.CookieBundle{}, ErrAccessDenied
	}
	if !verified || !responses["outcome"].OK {
		return DOMSnapshot{}, platform.CookieBundle{}, errors.New("商家主体身份或概览统计请求未验证")
	}
	// The official site may refresh cookies or storage while proving access.
	// Persist the credential state that actually passed validation.
	verifiedBundle, err := CollectBundle(page)
	if err != nil || len(verifiedBundle.Cookies) == 0 {
		return DOMSnapshot{}, platform.CookieBundle{}, ErrLoginRequired
	}
	return snap, verifiedBundle, nil
}

func (s *Service) ReadOverview(ctx context.Context, tenantID int64, startDate, endDate, accountID string) (Overview, error) {
	bundle, b, err := s.Credential(ctx, tenantID)
	if err != nil {
		return Overview{}, err
	}
	out := Overview{StartDate: startDate, EndDate: endDate, AccountID: accountID, Sections: map[string]Section{}}
	failure := func(message string) Overview {
		for _, key := range []string{"outcome", "traffic", "channels", "products", "stores"} {
			out.Sections[key] = Section{Status: "error", Error: message}
		}
		return out
	}
	if accountID != "" && !douyinUIDPattern.MatchString(accountID) {
		return failure("抖音账号 ID 格式无效"), nil
	}
	raw, err := json.Marshal(bundle)
	if err != nil {
		return Overview{}, err
	}
	page, release, err := s.NewPage(tenantID, raw, "overview")
	if err != nil {
		return failure("无法启动抖音来客只读浏览器"), nil
	}
	defer release()
	capture, err := StartCapture(page, b.GroupID, startDate, endDate, accountID)
	if err != nil {
		return failure("无法监听来客统计响应"), nil
	}
	snap, err := Visit(page, b.GroupID, bundle)
	if err != nil {
		if capture.AuthStatus() == 403 {
			return Overview{}, ErrAccessDenied
		}
		if capture.AuthStatus() == 401 {
			s.MarkExpired(ctx, tenantID)
			return Overview{}, ErrLoginRequired
		}
		if errors.Is(err, ErrLoginRequired) {
			s.MarkExpired(ctx, tenantID)
			return Overview{}, ErrLoginRequired
		}
		message := "登录态已失效或无法读取商家主体概览"
		if errors.Is(err, errInitialNavigation) {
			message = "来客概览初次打开超时，请稍后重试"
		} else if errors.Is(err, errRestoredNavigation) {
			message = "来客概览恢复登录态后打开超时，请稍后重试"
		}
		return failure(message), nil
	}
	var selectedAccount Account
	if accountID != "" {
		if !capture.WaitForAccount(3 * time.Second) {
			return failure("无法验证商家主体权限"), nil
		}
		options, ok := capture.AccountOptions()
		if !ok {
			_ = openAccountDropdown(page)
			options, ok = capture.WaitForAccountOptions(5 * time.Second)
		}
		if !ok {
			return failure("无法从官方页面验证抖音账号列表"), nil
		}
		var exists bool
		selectedAccount, exists = accountInOptions(options, accountID)
		if !exists {
			return failure("所选抖音账号不属于当前商家主体"), nil
		}
	}
	if !DateRangeMatches(page, startDate, endDate) {
		capture.Reset()
	}
	waitIdle := page.Timeout(30*time.Second).WaitRequestIdle(800*time.Millisecond, nil, nil, nil)
	if err := SelectDateRange(page, startDate, endDate); err != nil {
		return failure(err.Error()), nil
	}
	waitIdle()
	if accountID != "" {
		capture.Reset()
		if err := selectOfficialAccount(page, selectedAccount); err != nil {
			return failure(err.Error()), nil
		}
		waitIdle = page.Timeout(30*time.Second).WaitRequestIdle(800*time.Millisecond, nil, nil, nil)
		waitIdle()
		if !DateRangeMatches(page, startDate, endDate) {
			return failure("筛选账号后日期范围发生变化"), nil
		}
	}
	responses := capture.WaitForAll(8 * time.Second)
	switch capture.AuthStatus() {
	case 401:
		s.MarkExpired(ctx, tenantID)
		return Overview{}, ErrLoginRequired
	case 403:
		return Overview{}, ErrAccessDenied
	}
	if !capture.WaitForAccount(3 * time.Second) {
		return failure("无法验证当前来客账号对商家主体的访问权限"), nil
	}
	snap, err = SnapshotDOM(page.Timeout(10 * time.Second))
	if err != nil || ValidPage(snap) != nil {
		return failure("来客筛选后无法读取概览页面"), nil
	}
	readAt := time.Now()
	out.SourceAt = &readAt
	out.Sections = ExtractSections(snap)
	allowDOMFallback := accountID == ""
	if accountID != "" {
		for _, response := range responses {
			if response.OK {
				allowDOMFallback = true
				break
			}
		}
	}
	ReconcileBFF(out.Sections, responses, allowDOMFallback)
	return out, nil
}
