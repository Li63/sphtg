package prober

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"go.uber.org/zap"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/infra/pybrowser"
)

// pyEngine 把单次询问交给 geo-pybrowser 执行,并把 8 码归一回 prober.ErrXxx。
//
// rule 经请求传给 Python(Python 不读 DB):从 go 侧的 RuleProber 取整条 rule.Rule 序列化下发。
// 截图契约对齐:Python 把截图写到 screenshot_dir(共享 storage)并回传 screenshot_path,
// 这里把它对齐到 in.ScreenshotPath,保持 scheduler 下游 relPath 逻辑零改动。
type pyEngine struct {
	cli      *pybrowser.Client
	code     string
	src      Prober // go 侧 prober(用于取 rule);通常是 *RuleProber
	evalKind string
	log      *zap.Logger // 撞验证码落现场调试包时打路径;可 nil
}

// NewPyEngine 构造。src 传同平台的 go Prober(Factory.Get 的产物),用于把规则 DSL 下发给 Python。
// log 用于撞验证码时打出现场调试包落盘路径(可 nil)。
func NewPyEngine(cli *pybrowser.Client, src Prober, evalKind string, log *zap.Logger) Engine {
	return &pyEngine{cli: cli, code: src.Code(), src: src, evalKind: evalKind, log: log}
}

func (e *pyEngine) Code() string { return e.code }

// persistDebugBundle 把 Python 回传的失败现场调试包(base64 zip)解码落本机 storage。
// 落到**独立目录** <storage根>/metric_debug/<taskID>/<queryID>-debug.zip:绝不与截图同目录 ——
// 截图目录经租户级只读端点(handlers/metric.go Screenshot)对外服务,而调试包含 cookie/localStorage
// 等登录态,只能经超管代入的下载端点取。供超管代入下载做离线排障(含验证码逐平台过码分析)。
// 全 best-effort:无截图目标(影子运行)/ 无现场包 / 解码失败一律静默跳过,绝不干扰失败归一。
func (e *pyEngine) persistDebugBundle(err error, in AskInput) {
	if in.ScreenshotPath == "" {
		return
	}
	ae, ok := pybrowser.AsAPIError(err)
	if !ok || ae.DebugBundleZipB64 == "" {
		return
	}
	data, derr := base64.StdEncoding.DecodeString(ae.DebugBundleZipB64)
	if derr != nil || len(data) == 0 {
		return
	}
	// in.ScreenshotPath = <root>/metric-screenshots/<taskID>/<platform>-<queryID>.png;
	// 调试包落到平行的 <root>/metric_debug/<taskID>/,与对外只读的截图目录隔离。
	shotTaskDir := filepath.Dir(in.ScreenshotPath)
	taskID := filepath.Base(shotTaskDir)
	storageRoot := filepath.Dir(filepath.Dir(shotTaskDir))
	debugRoot := filepath.Join(storageRoot, "metric_debug")
	dir := filepath.Join(debugRoot, taskID)
	p := filepath.Join(dir, fmt.Sprintf("%d-debug.zip", in.QueryID))
	if mkErr := os.MkdirAll(dir, 0o700); mkErr != nil {
		return
	}
	// MkdirAll/WriteFile preserve broader permissions on existing paths. These
	// bundles contain cookies and Web Storage, so explicitly tighten both newly
	// created and pre-existing directories/files before writing any new bytes.
	if chmodErr := os.Chmod(debugRoot, 0o700); chmodErr != nil {
		return
	}
	if chmodErr := os.Chmod(dir, 0o700); chmodErr != nil {
		return
	}
	f, openErr := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if openErr != nil {
		return
	}
	if chmodErr := f.Chmod(0o600); chmodErr != nil {
		_ = f.Close()
		return
	}
	_, writeErr := f.Write(data)
	closeErr := f.Close()
	if writeErr != nil || closeErr != nil {
		return
	}
	if e.log != nil {
		e.log.Warn("测评失败,现场调试包已落盘",
			zap.String("platform", e.code), zap.Int64("query", in.QueryID), zap.String("path", p))
	}
}

func (e *pyEngine) Ask(ctx context.Context, in AskInput) (AskResult, error) {
	accDTO := toAccountDTO(in.Account)
	accDTO.CredentialVersion = in.CredentialVersion
	req := pybrowser.AskRequestDTO{
		PlatformCode:               e.code,
		Question:                   in.Question,
		ProxyURL:                   in.ProxyURL,
		Account:                    accDTO,
		BrandNames:                 in.BrandNames,
		Debug:                      in.Debug,
		QueryID:                    in.QueryID,
		ExpectedExecutorInstanceID: in.ExecutorInstanceID,
		DispatchOwner:              in.DispatchOwner,
		EvalKind:                   e.evalKind,
		CaptchaVisionURL:           in.CaptchaVisionURL,
		CaptchaSolveURL:            in.CaptchaSolveURL,
		GuidedFollowUp: pybrowser.GuidedFollowUpDTO{
			Enabled: in.GuidedFollowUp.Enabled,
			Prompt:  in.GuidedFollowUp.Prompt,
		},
	}
	// 截图目录:debug 显式给了 ScreenshotDir 用它;否则取主截图绝对路径的目录,Python 写到同目录。
	shotDir := in.ScreenshotDir
	if shotDir == "" && in.ScreenshotPath != "" {
		shotDir = filepath.Dir(in.ScreenshotPath)
	}
	req.ScreenshotDir = shotDir
	if in.Timeout > 0 {
		req.TimeoutMs = in.Timeout.Milliseconds()
	}
	// 整条规则 DSL 下发(Python parse_rule 据 json tag 解析;Go rule.Rule 的 json tag 即契约)。
	if rp, ok := e.src.(*RuleProber); ok && rp != nil {
		r := rp.Rule()
		if raw, err := json.Marshal(r); err == nil {
			req.Rule = raw
			if req.TimeoutMs == 0 && r != nil && r.AskTimeoutSec > 0 {
				req.TimeoutMs = int64(r.AskTimeoutSec) * 1000
			}
		}
	}

	out, err := e.cli.MetricAsk(ctx, req)
	res := AskResult{
		ShareURL:           out.ShareURL,
		ResponseText:       out.ResponseText,
		DurationMs:         out.DurationMs,
		CaptchaPassedCount: out.CaptchaPassedCount,
		MentionedBrand:     out.MentionedBrand,
		MentionRank:        out.MentionRank,
		GuidedStatus:       out.GuidedStatus,
		GuidedErrorCode:    out.GuidedErrorCode,
		GuidedErrorDetail:  out.GuidedErrorDetail,
		ResultMode:         out.ResultMode,
	}
	res.FirstRound = toAskRound(out.FirstRound)
	res.GuidedRound = toAskRound(out.GuidedRound)
	for _, round := range []*AskRound{res.FirstRound, res.GuidedRound} {
		if round != nil && !round.MentionedBrand && round.MentionRank == 0 && len(in.BrandNames) > 0 {
			round.MentionedBrand, round.MentionRank = AnalyzeBrandMention(round.ResponseText, in.BrandNames)
		}
	}
	// Citation 字段映射:pybrowser {title,url} → prober {link,title}。
	for _, c := range out.Citations {
		res.Citations = append(res.Citations, Citation{Link: c.URL, Title: c.Title})
	}
	if err != nil {
		e.persistDebugBundle(err, in) // 失败时仍保留已回传的两轮审计字段
		return res, mapProberErr(err)
	}
	// 截图落本机 storage,使 scheduler 的 relPath(预算的相对路径)与磁盘文件一致。
	//   主路径:base64 字节(geo-server 宿主与 pybrowser 容器无共享 FS 时唯一可行)——解码后写 in.ScreenshotPath。
	//   兼容路径:共享存储部署里 Python 已落盘 → 把 out.ScreenshotPath 改名到 in.ScreenshotPath(同卷改名)。
	// 仅当截图真写出文件后才置 res.ScreenshotPath 非空;否则留空,杜绝 scheduler 存了相对路径却无文件 → portal 破图。
	if in.ScreenshotPath != "" && out.ScreenshotB64 != "" {
		if data, derr := base64.StdEncoding.DecodeString(out.ScreenshotB64); derr == nil && len(data) > 0 {
			if mkErr := os.MkdirAll(filepath.Dir(in.ScreenshotPath), 0o755); mkErr == nil {
				if wErr := os.WriteFile(in.ScreenshotPath, data, 0o644); wErr == nil {
					res.ScreenshotPath = in.ScreenshotPath
				}
			}
		}
	}
	if res.ScreenshotPath == "" && out.ScreenshotPath != "" {
		// 共享存储部署:Python 落的盘 Go 也看得到。优先对齐到 in.ScreenshotPath(同卷改名);
		// 改名失败(跨卷/路径不可见)则保留 Python 原路径,仅在该路径 Go 可访问时有效。
		res.ScreenshotPath = out.ScreenshotPath
		if in.ScreenshotPath != "" && out.ScreenshotPath != in.ScreenshotPath {
			if rerr := os.Rename(out.ScreenshotPath, in.ScreenshotPath); rerr == nil {
				res.ScreenshotPath = in.ScreenshotPath
			}
		}
	}
	if out.RefreshedBundle != nil && len(out.RefreshedBundle.Cookies) > 0 {
		rb := fromPyCookieBundle(*out.RefreshedBundle)
		res.RefreshedBundle = &rb
	}
	// 品牌命中复核:Python 未算 mention 而本地有 BrandNames 时,用同一 Go 算法兜底,
	// 保证 go/python 两路对 mentioned/rank 口径一致(影子比对才有意义)。
	if !res.MentionedBrand && res.MentionRank == 0 && len(in.BrandNames) > 0 {
		res.MentionedBrand, res.MentionRank = AnalyzeBrandMention(res.ResponseText, in.BrandNames)
	}
	return res, nil
}

func toAskRound(in *pybrowser.AskRoundDTO) *AskRound {
	if in == nil {
		return nil
	}
	out := &AskRound{
		Question: in.Question, ResponseText: in.ResponseText, DurationMs: in.DurationMs,
		MentionedBrand: in.MentionedBrand, MentionRank: in.MentionRank,
	}
	for _, c := range in.Citations {
		out.Citations = append(out.Citations, Citation{Link: c.URL, Title: c.Title})
	}
	return out
}

func (e *pyEngine) CheckHealth(ctx context.Context, account *platform.Account, proxyURL string) (platform.HealthReport, error) {
	// 保留 Engine 既有接口；若内部调用者使用 Python 健康检查，必须与该账号
	// 登录/问询复用同一个企业出口，不得因遗漏 proxyURL 造成异 IP 误判。
	rep, err := e.cli.HealthAccountWithProxy(ctx, toAccountDTO(account), proxyURL)
	if err != nil {
		return platform.HealthReport{Status: "unknown", Note: err.Error()}, nil
	}
	return platform.HealthReport{OK: rep.OK, Status: rep.Status, Note: rep.Note, QuotaLeft: rep.QuotaLeft, AccountName: rep.AccountName}, nil
}

// mapProberErr 把 pybrowser 中立错误码归一成 prober.ErrXxx(prober 只有 6 类)。
func mapProberErr(err error) error {
	ae, ok := pybrowser.AsAPIError(err)
	if !ok {
		return fmt.Errorf("%w: %v", ErrUnknown, err)
	}
	// 只有 Python 执行器以 HTTP 200 in-band 返回的业务码才具有明确阶段语义。
	// Status=0(子进程断连/超时)或非 200(内部鉴权/HTTP 异常)时，Go 无法知道
	// Python 是否已经向真实平台派发问题；必须 fail closed 为 ErrUnknown，禁止换号/换代理重放。
	if ae.Status != http.StatusOK {
		return fmt.Errorf("%w: %w", ErrUnknown, ae)
	}
	switch ae.Code {
	case pybrowser.CodeLoginRequired:
		return fmt.Errorf("%w: %w", ErrLoginRequired, ae)
	case pybrowser.CodeCaptcha:
		return fmt.Errorf("%w: %w", ErrCaptcha, ae)
	case pybrowser.CodeRateLimit:
		return fmt.Errorf("%w: %w", ErrRateLimit, ae)
	case pybrowser.CodeAccountBanned:
		return fmt.Errorf("%w: %w", ErrAccountBanned, ae)
	case pybrowser.CodePlatformDown:
		return fmt.Errorf("%w: %w", ErrPlatformDown, ae)
	default: // content_rejected / unsupported / unknown → prober 无对应,折叠 ErrUnknown
		return fmt.Errorf("%w: %w", ErrUnknown, ae)
	}
}

// toAccountDTO 把 platform.Account 逐字段拷成 pybrowser.AccountDTO(含 cookies/storage)。
// 注意:cookie 的 HttpOnly 与 storage 的 camelCase tag 由 pybrowser DTO 负责对齐 Python。
func toAccountDTO(a *platform.Account) pybrowser.AccountDTO {
	if a == nil {
		return pybrowser.AccountDTO{}
	}
	return pybrowser.AccountDTO{
		ID:           a.ID,
		TenantID:     a.TenantID,
		PlatformCode: a.PlatformCode,
		AccountName:  a.AccountName,
		LoginName:    a.LoginName,
		Cookies:      toCookieBundle(a.Cookies),
		ExtraConfig:  a.ExtraConfig,
	}
}

func toCookieBundle(b platform.CookieBundle) pybrowser.CookieBundle {
	out := pybrowser.CookieBundle{
		SchemaVersion:  b.SchemaVersion,
		Domain:         b.Domain,
		PrimaryOrigin:  b.PrimaryOrigin,
		Extra:          b.Extra,
		LocalStorage:   b.LocalStorage,
		SessionStorage: b.SessionStorage,
		BrowserVersion: b.BrowserVersion,
		RuleVersion:    b.RuleVersion,
	}
	if !b.ExpiresAt.IsZero() {
		out.ExpiresAt = b.ExpiresAt.Format("2006-01-02T15:04:05Z07:00")
	}
	for _, c := range b.Cookies {
		out.Cookies = append(out.Cookies, pybrowser.Cookie{
			Name:         c.Name,
			Value:        c.Value,
			Domain:       c.Domain,
			Path:         c.Path,
			Secure:       c.Secure,
			HttpOnly:     c.HttpOnly,
			Expires:      c.Expires,
			SameSite:     c.SameSite,
			PartitionKey: c.PartitionKey,
		})
	}
	if !b.CapturedAt.IsZero() {
		out.CapturedAt = b.CapturedAt.UTC().Format(time.RFC3339)
	}
	for _, origin := range b.Origins {
		out.Origins = append(out.Origins, pybrowser.OriginStorage{Origin: origin.Origin,
			LocalStorage: origin.LocalStorage, SessionStorage: origin.SessionStorage})
	}
	return out
}

func fromPyCookieBundle(b pybrowser.CookieBundle) platform.CookieBundle {
	out := platform.CookieBundle{
		SchemaVersion:  b.SchemaVersion,
		Domain:         b.Domain,
		PrimaryOrigin:  b.PrimaryOrigin,
		Extra:          b.Extra,
		LocalStorage:   b.LocalStorage,
		SessionStorage: b.SessionStorage,
		BrowserVersion: b.BrowserVersion,
		RuleVersion:    b.RuleVersion,
	}
	if b.ExpiresAt != "" {
		if t, err := time.Parse(time.RFC3339, b.ExpiresAt); err == nil {
			out.ExpiresAt = t
		}
	}
	for _, c := range b.Cookies {
		out.Cookies = append(out.Cookies, platform.Cookie{
			Name:         c.Name,
			Value:        c.Value,
			Domain:       c.Domain,
			Path:         c.Path,
			Secure:       c.Secure,
			HttpOnly:     c.HttpOnly,
			Expires:      c.Expires,
			SameSite:     c.SameSite,
			PartitionKey: normalizePartitionKey(c.PartitionKey),
		})
	}
	if b.CapturedAt != "" {
		out.CapturedAt, _ = time.Parse(time.RFC3339, b.CapturedAt)
	}
	for _, origin := range b.Origins {
		out.Origins = append(out.Origins, platform.StorageOrigin{
			Origin:         origin.Origin,
			LocalStorage:   origin.LocalStorage,
			SessionStorage: origin.SessionStorage,
		})
	}
	return out
}

func normalizePartitionKey(v any) string {
	switch pk := v.(type) {
	case string:
		return pk
	case map[string]any:
		if site, ok := pk["topLevelSite"].(string); ok {
			return site
		}
	}
	return ""
}
