package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/launcher"
	"github.com/go-rod/rod/lib/proto"
	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/domain/platform/browserkit"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
	"github.com/yuanxujie/geo-system/internal/pkg/crypto"
)

const toutiaoArticlesURL = "https://mp.toutiao.com/profile_v4/graphic/articles"

var (
	toutiaoPgcIDRE          = regexp.MustCompile(`^\d{10,30}$`)
	toutiaoItemPathRE       = regexp.MustCompile(`^/item/(\d{10,30})/?$`)
	errRepairSuccessSibling = errors.New("同文章同账号已存在成功兄弟记录")
)

// toutiaoRepairEntry 来自显式 JSON 清单；不支持数据库模糊扫描。
// 清单格式示例：{"123":"1798123456789012345","124":"https://www.toutiao.com/item/1798.../"}
type toutiaoRepairEntry struct {
	RecordID int64
	PgcID    string
	URL      string
}

type toutiaoRepairCandidate struct {
	ID                  int64
	TenantID            int64
	ArticleID           int64
	AccountID           int64
	PlatformCode        string
	Status              string
	ErrorCode           string
	ErrorMessage        string
	PublishedURL        string
	PlatformPostID      string
	Extra               json.RawMessage
	UpdatedAt           time.Time
	ArticleTitle        string
	AccountName         string
	AccountPlatform     string
	AccountTenantID     int64
	CookiesCipher       string
	CredentialVersion   uint64
	BundleSchemaVersion int
}

type toutiaoRepairUpdate struct {
	PgcID       string
	URL         string
	PublishedAt time.Time
	Extra       json.RawMessage
	UpdatedAt   time.Time
}

type toutiaoRepairStore interface {
	LoadCandidate(context.Context, int64) (toutiaoRepairCandidate, error)
	HasSuccessSibling(context.Context, toutiaoRepairCandidate) (bool, error)
	ApplyRepair(context.Context, toutiaoRepairCandidate, toutiaoRepairUpdate) (bool, error)
}

type toutiaoRepairVerifier interface {
	Verify(context.Context, toutiaoRepairCandidate, string) error
}

type toutiaoRepairSummary struct {
	Total    int
	Verified int
	Updated  int
	Rejected int
}

func loadToutiaoRepairManifest(path string) ([]toutiaoRepairEntry, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var raw map[string]string
	if err := json.Unmarshal(b, &raw); err != nil {
		return nil, fmt.Errorf("JSON 必须是 record_id 到 pgc_id/文章链接的对象: %w", err)
	}
	if len(raw) == 0 {
		return nil, errors.New("修复清单为空")
	}
	entries := make([]toutiaoRepairEntry, 0, len(raw))
	for idText, value := range raw {
		id, err := strconv.ParseInt(strings.TrimSpace(idText), 10, 64)
		if err != nil || id <= 0 {
			return nil, fmt.Errorf("record_id %q 非法", idText)
		}
		pgcID, canonical, err := parseToutiaoRepairTarget(value)
		if err != nil {
			return nil, fmt.Errorf("record_id=%d: %w", id, err)
		}
		entries = append(entries, toutiaoRepairEntry{RecordID: id, PgcID: pgcID, URL: canonical})
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].RecordID < entries[j].RecordID })
	return entries, nil
}

func parseToutiaoRepairTarget(raw string) (pgcID, canonicalURL string, err error) {
	target := strings.TrimSpace(raw)
	if toutiaoPgcIDRE.MatchString(target) {
		return target, "https://www.toutiao.com/item/" + target + "/", nil
	}
	u, parseErr := url.Parse(target)
	if parseErr != nil || u.Scheme != "https" {
		return "", "", errors.New("目标必须是纯数字 pgc_id 或 https 今日头条文章链接")
	}
	host := strings.ToLower(u.Hostname())
	if host != "toutiao.com" && host != "www.toutiao.com" {
		return "", "", fmt.Errorf("不是今日头条文章域名: %q", host)
	}
	m := toutiaoItemPathRE.FindStringSubmatch(u.EscapedPath())
	if len(m) != 2 {
		return "", "", fmt.Errorf("文章链接路径不含有效 pgc_id: %q", u.Path)
	}
	return m[1], "https://www.toutiao.com/item/" + m[1] + "/", nil
}

func runToutiaoRepair(
	ctx context.Context,
	store toutiaoRepairStore,
	verifier toutiaoRepairVerifier,
	entries []toutiaoRepairEntry,
	apply bool,
	now time.Time,
	out io.Writer,
) (toutiaoRepairSummary, error) {
	summary := toutiaoRepairSummary{Total: len(entries)}
	for _, entry := range entries {
		candidate, err := store.LoadCandidate(ctx, entry.RecordID)
		if err == nil {
			err = validateToutiaoRepairCandidate(candidate, entry)
		}
		if err == nil {
			var duplicate bool
			duplicate, err = store.HasSuccessSibling(ctx, candidate)
			if err == nil && duplicate {
				err = errRepairSuccessSibling
			}
		}
		if err == nil {
			err = verifier.Verify(ctx, candidate, entry.PgcID)
		}
		if err != nil {
			summary.Rejected++
			fmt.Fprintf(out, "[拒绝] record_id=%d: %v\n", entry.RecordID, err)
			continue
		}

		summary.Verified++
		if !apply {
			fmt.Fprintf(out, "[dry-run 可修复] record_id=%d account=%q title=%q pgc_id=%s url=%s\n",
				candidate.ID, candidate.AccountName, candidate.ArticleTitle, entry.PgcID, entry.URL)
			continue
		}

		extra, err := repairedToutiaoExtra(candidate.Extra)
		if err != nil {
			summary.Rejected++
			summary.Verified--
			fmt.Fprintf(out, "[拒绝] record_id=%d: extra 无法安全更新: %v\n", entry.RecordID, err)
			continue
		}
		publishedAt := candidate.UpdatedAt
		if publishedAt.IsZero() {
			publishedAt = now
		}
		updated, err := store.ApplyRepair(ctx, candidate, toutiaoRepairUpdate{
			PgcID:       entry.PgcID,
			URL:         entry.URL,
			PublishedAt: publishedAt,
			Extra:       extra,
			UpdatedAt:   now,
		})
		if err != nil || !updated {
			summary.Rejected++
			summary.Verified--
			if err == nil {
				err = errors.New("记录状态已变化，条件更新影响 0 行")
			}
			fmt.Fprintf(out, "[拒绝] record_id=%d: %v\n", entry.RecordID, err)
			continue
		}
		summary.Updated++
		fmt.Fprintf(out, "[已修复] record_id=%d pgc_id=%s url=%s（未调用发布接口）\n", entry.RecordID, entry.PgcID, entry.URL)
	}
	if summary.Rejected > 0 {
		return summary, fmt.Errorf("%d 条记录被拒绝，未进行模糊或降级回填", summary.Rejected)
	}
	return summary, nil
}

func validateToutiaoRepairCandidate(candidate toutiaoRepairCandidate, entry toutiaoRepairEntry) error {
	switch {
	case candidate.ID != entry.RecordID:
		return fmt.Errorf("读取到的记录 id=%d 与清单不一致", candidate.ID)
	case candidate.PlatformCode != "toutiao":
		return fmt.Errorf("平台不是 toutiao，而是 %q", candidate.PlatformCode)
	case candidate.AccountPlatform != "toutiao":
		return fmt.Errorf("记录账号不是今日头条账号，而是 %q", candidate.AccountPlatform)
	case candidate.AccountTenantID != candidate.TenantID:
		return fmt.Errorf("账号 tenant_id=%d 与记录 tenant_id=%d 不一致", candidate.AccountTenantID, candidate.TenantID)
	case candidate.Status != publish.StatusFailed:
		return fmt.Errorf("状态不是 failed，而是 %q", candidate.Status)
	case !isToutiaoRepairableFalseFailure(candidate.ErrorCode, candidate.ErrorMessage):
		return fmt.Errorf("错误信息不符合本次假失败特征: %q", candidate.ErrorMessage)
	case strings.TrimSpace(candidate.ArticleTitle) == "":
		return errors.New("文章标题为空")
	case strings.TrimSpace(candidate.AccountName) == "":
		return errors.New("账号名称为空")
	case strings.TrimSpace(candidate.CookiesCipher) == "":
		return errors.New("账号 cookie 为空，无法核验线上文章")
	}
	if candidate.PlatformPostID != "" && candidate.PlatformPostID != entry.PgcID {
		return fmt.Errorf("记录已有不同 platform_post_id=%q", candidate.PlatformPostID)
	}
	if strings.TrimSpace(candidate.PublishedURL) != "" {
		pgcID, _, err := parseToutiaoRepairTarget(candidate.PublishedURL)
		if err != nil || pgcID != entry.PgcID {
			return fmt.Errorf("记录已有不一致 published_url=%q", candidate.PublishedURL)
		}
	}
	return nil
}

// isToutiaoRepairableFalseFailure 只放行已经取证确认的两类头条假失败：
//  1. 历史页面“审核未通过”被误当成本次提交失败；
//  2. 头条签名从 _signature 切到 msToken+a_bogus 后，正式发布 code:0 被旧监听器忽略。
//
// 其它 unknown/content_rejected 一律拒绝，不能把真实发布失败人工改成成功。
func isToutiaoRepairableFalseFailure(errorCode, errorMessage string) bool {
	switch errorCode {
	case "content_rejected":
		return strings.Contains(errorMessage, "审核未通过")
	case "unknown":
		return strings.Contains(errorMessage, "未发出真正的发布请求") &&
			strings.Contains(errorMessage, "签名发布未发出")
	default:
		return false
	}
}

func repairedToutiaoExtra(raw json.RawMessage) (json.RawMessage, error) {
	extra := map[string]any{}
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &extra); err != nil {
			return nil, err
		}
	}
	extra["current_step"] = "发布成功"
	delete(extra, "reasons")
	history := []any{}
	if existing, ok := extra["step_history"]; ok {
		var valid bool
		history, valid = existing.([]any)
		if !valid {
			return nil, errors.New("step_history 不是数组")
		}
	}
	if len(history) == 0 || history[len(history)-1] != "发布成功" {
		history = append(history, "发布成功")
	}
	if len(history) > 40 {
		history = history[len(history)-40:]
	}
	extra["step_history"] = history
	return json.Marshal(extra)
}

type gormToutiaoRepairStore struct {
	db *gorm.DB
}

func (s *gormToutiaoRepairStore) LoadCandidate(ctx context.Context, recordID int64) (toutiaoRepairCandidate, error) {
	var candidate toutiaoRepairCandidate
	res := s.db.WithContext(ctx).Raw(`
		SELECT r.id, r.tenant_id, r.article_id, r.account_id, r.platform_code, r.status,
		       r.error_code, r.error_message, r.published_url, r.platform_post_id, r.extra,
		       r.updated_at, a.title AS article_title, pa.account_name,
		       pa.platform_code AS account_platform, pa.tenant_id AS account_tenant_id,
		       pa.cookies_cipher, pa.credential_version, pa.bundle_schema_version
		FROM publish_records r
		JOIN articles a ON a.id = r.article_id AND a.tenant_id = r.tenant_id
		JOIN platform_accounts pa ON pa.id = r.account_id AND pa.deleted_at IS NULL
		WHERE r.id = ?
		LIMIT 1`, recordID).Scan(&candidate)
	if res.Error != nil {
		return toutiaoRepairCandidate{}, res.Error
	}
	if res.RowsAffected != 1 {
		return toutiaoRepairCandidate{}, gorm.ErrRecordNotFound
	}
	return candidate, nil
}

func (s *gormToutiaoRepairStore) HasSuccessSibling(ctx context.Context, candidate toutiaoRepairCandidate) (bool, error) {
	var count int64
	err := s.db.WithContext(ctx).Model(&publish.Record{}).
		Where("tenant_id = ? AND article_id = ? AND account_id = ? AND platform_code = ? AND id <> ? AND status = ?",
			candidate.TenantID, candidate.ArticleID, candidate.AccountID, "toutiao", candidate.ID, publish.StatusSuccess).
		Count(&count).Error
	return count > 0, err
}

func (s *gormToutiaoRepairStore) ApplyRepair(ctx context.Context, candidate toutiaoRepairCandidate, update toutiaoRepairUpdate) (bool, error) {
	updated := false
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var duplicate int64
		if err := tx.Model(&publish.Record{}).
			Where("tenant_id = ? AND article_id = ? AND account_id = ? AND platform_code = ? AND id <> ? AND status = ?",
				candidate.TenantID, candidate.ArticleID, candidate.AccountID, "toutiao", candidate.ID, publish.StatusSuccess).
			Count(&duplicate).Error; err != nil {
			return err
		}
		if duplicate > 0 {
			return errRepairSuccessSibling
		}
		res := tx.Model(&publish.Record{}).
			Where("id = ? AND tenant_id = ? AND article_id = ? AND account_id = ? AND platform_code = ? AND status = ? AND error_code = ? AND error_message = ? AND updated_at = ?",
				candidate.ID, candidate.TenantID, candidate.ArticleID, candidate.AccountID, "toutiao",
				publish.StatusFailed, candidate.ErrorCode, candidate.ErrorMessage, candidate.UpdatedAt).
			Where(`EXISTS (
				SELECT 1 FROM articles a
				WHERE a.id = publish_records.article_id AND a.tenant_id = publish_records.tenant_id AND a.title = ?
			)`, candidate.ArticleTitle).
			Where(`EXISTS (
				SELECT 1 FROM platform_accounts pa
				WHERE pa.id = publish_records.account_id AND pa.tenant_id = publish_records.tenant_id
				  AND pa.platform_code = 'toutiao' AND pa.account_name = ? AND pa.deleted_at IS NULL
			)`, candidate.AccountName).
			Updates(map[string]any{
				"status":           publish.StatusSuccess,
				"published_url":    update.URL,
				"platform_post_id": update.PgcID,
				"published_at":     update.PublishedAt,
				"error_code":       "",
				"error_message":    "",
				"extra":            update.Extra,
				"updated_at":       update.UpdatedAt,
			})
		if res.Error != nil {
			return res.Error
		}
		updated = res.RowsAffected == 1
		return nil
	})
	return updated, err
}

type toutiaoRepairBrowserVerifier struct {
	cipher  *crypto.Cipher
	browser *rod.Browser
	cleanup func()
}

func newToutiaoRepairBrowserVerifier(cipher *crypto.Cipher, headless bool) (*toutiaoRepairBrowserVerifier, error) {
	bin := findChrome()
	if bin == "" {
		return nil, errors.New("未找到 Chrome/Chromium")
	}
	launch := launcher.New().Bin(bin).Headless(headless).NoSandbox(true)
	controlURL, err := launch.Launch()
	if err != nil {
		return nil, err
	}
	browser := rod.New().ControlURL(controlURL)
	if err := browser.Connect(); err != nil {
		launch.Cleanup()
		return nil, err
	}
	return &toutiaoRepairBrowserVerifier{cipher: cipher, browser: browser, cleanup: launch.Cleanup}, nil
}

func (v *toutiaoRepairBrowserVerifier) Close() {
	if v.browser != nil {
		_ = v.browser.Close()
	}
	if v.cleanup != nil {
		v.cleanup()
	}
}

func (v *toutiaoRepairBrowserVerifier) Verify(ctx context.Context, candidate toutiaoRepairCandidate, pgcID string) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}
	bundlePtr, err := platformaccount.NewService(nil, v.cipher).DecodeCredentialBundle(&platformaccount.Account{
		ID: candidate.AccountID, TenantID: candidate.AccountTenantID, PlatformCode: candidate.AccountPlatform,
		CookiesCipher: candidate.CookiesCipher, CredentialVersion: candidate.CredentialVersion,
		BundleSchemaVersion: candidate.BundleSchemaVersion,
	})
	if err != nil {
		return fmt.Errorf("账号 %q cookie JSON 无效: %w", candidate.AccountName, err)
	}
	bundle := *bundlePtr
	if len(bundle.Cookies) == 0 {
		return fmt.Errorf("账号 %q 没有可用 cookie", candidate.AccountName)
	}
	page, err := v.browser.Page(proto.TargetCreateTarget{URL: "about:blank"})
	if err != nil {
		return err
	}
	defer func() { _ = page.Close() }()
	if err := browserkit.ApplyCookies(page, bundle); err != nil {
		return fmt.Errorf("注入账号 %q cookie 失败: %w", candidate.AccountName, err)
	}
	pg := page.Timeout(45 * time.Second)
	if err := pg.Navigate(toutiaoArticlesURL); err != nil {
		return fmt.Errorf("打开今日头条内容管理页失败: %w", err)
	}
	_ = rod.Try(func() { pg.MustWaitLoad() })
	time.Sleep(3 * time.Second)
	info, _ := page.Info()
	if info != nil && containsAny(strings.ToLower(info.URL), "login", "passport", "wappass") {
		return fmt.Errorf("账号 %q 登录态已失效，不能核验", candidate.AccountName)
	}
	res, err := page.Eval(`(pgcID) => {
		const links = [...document.querySelectorAll('a[href]')].filter(a => {
			try {
				const u = new URL(a.getAttribute('href'), location.href);
				return u.searchParams.get('pgc_id') === pgcID || new RegExp('/item/' + pgcID + '/?$').test(u.pathname);
			} catch (_) { return false; }
		});
		if (!links.length) return JSON.stringify({found:false, body:(document.body && document.body.innerText || '').slice(0,500)});
		const a = links[0];
		const card = a.closest('.article-card,[class*="article-card"],[class*="articleCard"],article,li') || a.parentElement || a;
		return JSON.stringify({found:true, href:a.href, text:(card.innerText || card.textContent || '').trim().slice(0,1000)});
	}`, pgcID)
	if err != nil || res == nil {
		return fmt.Errorf("读取内容管理页失败: %w", err)
	}
	var found struct {
		Found bool   `json:"found"`
		Href  string `json:"href"`
		Text  string `json:"text"`
		Body  string `json:"body"`
	}
	if err := json.Unmarshal([]byte(res.Value.Str()), &found); err != nil {
		return fmt.Errorf("解析内容管理页失败: %w", err)
	}
	if !found.Found {
		return fmt.Errorf("账号 %q 内容管理页不存在 pgc_id=%s（页面片段=%q）", candidate.AccountName, pgcID, found.Body)
	}
	expectedTitle := repairExpectedToutiaoTitle(candidate.ArticleTitle)
	if !strings.Contains(normalizeRepairTitle(found.Text), normalizeRepairTitle(expectedTitle)) {
		return fmt.Errorf("pgc_id=%s 的线上标题与记录不匹配: 期望 %q，卡片=%q", pgcID, expectedTitle, found.Text)
	}
	return nil
}

func repairExpectedToutiaoTitle(raw string) string {
	title := strings.TrimSpace(raw)
	runes := []rune(title)
	if len(runes) <= 30 {
		return title
	}
	cut := strings.TrimRight(string(runes[:28]), "，。！？、,.;:; ")
	return cut + "…"
}

func normalizeRepairTitle(raw string) string {
	return strings.Join(strings.Fields(raw), "")
}
