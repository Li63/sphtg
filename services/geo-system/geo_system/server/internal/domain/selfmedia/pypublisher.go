package selfmedia

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/infra/pybrowser"
)

// maxInlineImageBytes 单张图内联进发布请求的字节上限(12MB)。超限/读不到则不内联该图——
// Python 端拿不到字节会退回原 cover_local_path 语义(在容器内不存在 → 该图被跳过/封面缺失报错),
// 但绝不让一张异常大图把请求体撑爆。常规封面/插图(已压缩)远小于此。
const maxInlineImageBytes = 12 << 20

// pyPublisher 把发文交给 geo-pybrowser,实现 platform.Publisher(只用到 Publish/CheckHealth)。
// proxyURL 在 runPublish 处按企业代理出口预解析后注入(Python PublishRequest.proxy_url 顶层字段)。
type pyPublisher struct {
	cli      *pybrowser.Client
	code     string
	name     string
	proxyURL string
	// recordID = viewer_session_id:Python 据此把发文 page 注册到 /internal/viewer/{id},供 Go 只读反代旁观。
	recordID int64
	// callbackURL:Python 每步进度和最终提交检查点 POST 回此端点。真实发布必填。
	callbackURL string
	// captchaSolveURL:Python 遇验证码时同步 POST 验证码图到此拿坐标/角度(空=未配打码,遇码回落人工)。
	captchaSolveURL string
}

func (p *pyPublisher) Code() string { return p.code }
func (p *pyPublisher) Name() string { return p.name }

func (p *pyPublisher) Publish(ctx context.Context, acc *platform.Account, art *platform.Article, opts platform.PublishOpts) (platform.PublishResult, error) {
	if opts.OnStep != nil {
		// 仅粗粒度步;实时帧画面走独立 viewer 反代(RecordViewerWS→DialViewer→Python /internal/viewer),
		// 细粒度步靠 callbackURL→PublishProgress 回流。
		opts.OnStep("交给 geo-pybrowser 执行", "")
	}
	req := pybrowser.PublishRequestDTO{
		PlatformCode: p.code,
		ProxyURL:     p.proxyURL,
		Account:      toAccountDTO(acc),
		Article:      toArticleDTO(art),
		Opts: pybrowser.PublishOptsDTO{
			AllowManualIntervention: opts.AllowManualIntervention,
			DryRun:                  opts.DryRun,
			PageRulesVersion:        opts.PageRulesVersion,
			Category:                opts.Category,
			SnapshotDir:             opts.SnapshotDir,
			CallbackURL:             p.callbackURL,                     // Python 每步进度回调地址(空=不回调)
			CaptchaSolveURL:         p.captchaSolveURL,                 // Python 遇码同步调此拿坐标/角度(空=未配打码,遇码回落人工)
			ViewerSessionID:         strconv.FormatInt(p.recordID, 10), // Python 据此把发文 page 注册到 /internal/viewer/{id} 供 viewer 只读反代
			RecordID:                p.recordID,                        // 契约完整(schemas.py:66)
			AttemptID:               opts.AttemptID,
			DeclareAIGenerated:      opts.DeclareAIGenerated, // 透传「AI 生成声明」开关到 Python publisher
		},
	}
	if !opts.ScheduleAt.IsZero() {
		req.Opts.ScheduleAt = opts.ScheduleAt.Format(time.RFC3339)
	}
	out, err := p.cli.Publish(ctx, req)
	if err != nil {
		return platform.PublishResult{}, publishExecutorError(err)
	}
	res := platform.PublishResult{
		URL:                  out.URL,
		PreviewURL:           out.PreviewURL,
		PlatformPostID:       out.PlatformPostID,
		SubmissionReceipt:    out.SubmissionReceipt,
		NavigationTargetKind: out.NavigationTargetKind,
		NavigationPageSource: out.NavigationPageSource,
	}
	if validation := out.FormatValidation; validation != nil {
		res.FormatValidation = &platform.PublishFormatValidation{
			Strategy: validation.Strategy, Capability: validation.Capability,
			ExpectedStructure: validation.ExpectedStructure,
			ActualStructure:   validation.ActualStructure,
			TextCoverage:      validation.TextCoverage, FormatPreserved: validation.FormatPreserved,
			DraftReloaded: validation.DraftReloaded, Reason: validation.Reason,
		}
	}
	res.PreSubmitDiagnostic = toPreSubmitDiagnostic(out.PreSubmitDiagnostic)
	res.PostSubmitDiagnostic = toPostSubmitDiagnostic(out.PostSubmitDiagnostic)
	if out.PublishedAt != "" {
		if ts, perr := time.Parse(time.RFC3339, out.PublishedAt); perr == nil {
			res.PublishedAt = ts
		}
	}
	return res, nil
}

func publishExecutorError(err error) error {
	mapped := mapPlatformErr(err)
	if apiErr, ok := pybrowser.AsAPIError(err); ok {
		if apiErr.FormatValidation != nil {
			// Keep bounded evidence typed across error wrappers. The domain
			// validates it again before persistence.
			mapped = &executorFormatEvidenceError{err: mapped, validation: apiErr.FormatValidation}
		}
		if apiErr.TransportAmbiguous {
			mapped = &transportAmbiguousPlatformError{err: mapped}
		}
		if apiErr.PreSubmitDiagnostic != nil {
			mapped = &preSubmitDiagnosticError{err: mapped, diagnostic: toPreSubmitDiagnostic(apiErr.PreSubmitDiagnostic)}
		}
		if apiErr.PostSubmitDiagnostic != nil {
			mapped = &postSubmitDiagnosticError{err: mapped, diagnostic: toPostSubmitDiagnostic(apiErr.PostSubmitDiagnostic)}
		}
	}
	return mapped
}

func toPreSubmitDiagnostic(dto *pybrowser.PreSubmitDiagnosticDTO) *platform.PublishPreSubmitDiagnostic {
	if dto == nil {
		return nil
	}
	out := &platform.PublishPreSubmitDiagnostic{
		Stage: dto.Stage, FailureSubstage: dto.FailureSubstage,
		FinalRequestStatus:        dto.FinalRequestStatus,
		FinalReceiptStatus:        dto.FinalReceiptStatus,
		NavigatedAfterSave:        dto.NavigatedAfterSave,
		EditorReacquired:          dto.EditorReacquired,
		EditorNavigationResult:    dto.EditorNavigationResult,
		WordSyncState:             dto.WordSyncState,
		FrameCountBucket:          dto.FrameCountBucket,
		ImageToolbarResult:        dto.ImageToolbarResult,
		ImageToolbarReason:        dto.ImageToolbarReason,
		ImageToolbarEditorBucket:  dto.ImageToolbarEditorBucket,
		ImageToolbarButtonBucket:  dto.ImageToolbarButtonBucket,
		ImageToolbarVisibleBucket: dto.ImageToolbarVisibleBucket,
	}
	if probe := dto.DeclarationProbe; probe != nil {
		out.DeclarationProbe = &platform.PublishToutiaoDeclarationProbe{
			VisibleMatches: probe.VisibleMatches, Owners: probe.Owners,
			Attached: probe.Attached, Visible: probe.Visible, Enabled: probe.Enabled,
			Occlusion: probe.Occlusion, CheckedBefore: probe.CheckedBefore,
			CheckedAfter: probe.CheckedAfter,
		}
	}
	if probe := dto.BaijiaServerProbe; probe != nil {
		out.BaijiaServerProbe = &platform.PublishBaijiaServerProbe{
			WritePayloadMatch:   probe.WritePayloadMatch,
			WriteHTTP2xx:        probe.WriteHTTP2xx,
			ReloadReadBodyMatch: probe.ReloadReadBodyMatch,
			Contract:            probe.Contract,
		}
	}
	if shape := dto.BaijiaEditorShape; shape != nil {
		out.BaijiaEditorShape = &platform.PublishBaijiaEditorShape{
			RouteQuery:        shape.RouteQuery,
			EduiCount:         shape.EduiCount,
			IframeCount:       shape.IframeCount,
			BodyCount:         shape.BodyCount,
			BodyWritable:      shape.BodyWritable,
			TopOtherEditables: shape.TopOtherEditables,
			ParentUE:          shape.ParentUE,
			ParentV2:          shape.ParentV2,
			ChildUE:           shape.ChildUE,
			ChildV2:           shape.ChildV2,
			BoundInstances:    shape.BoundInstances,
			PageErrors:        shape.PageErrors,
		}
	}
	if nav := dto.SohuNavigation; nav != nil {
		out.SohuNavigation = &platform.PublishSohuNavigationDiagnostic{
			DirectRoute: nav.DirectRoute, DirectStatus: nav.DirectStatus,
			ManagementRoute: nav.ManagementRoute, ManagementStatus: nav.ManagementStatus,
			MatrixState: nav.MatrixState, AccountBinding: nav.AccountBinding,
			EntryCandidates: nav.EntryCandidates, AfterClickRoute: nav.AfterClickRoute,
			NewEditorTabs: nav.NewEditorTabs, TitleCandidates: nav.TitleCandidates, BodyEditors: nav.BodyEditors,
			DirectRootState:           nav.DirectRootState,
			DirectFrameCount:          nav.DirectFrameCount,
			DirectTitleCandidates:     nav.DirectTitleCandidates,
			DirectEntryCandidates:     nav.DirectEntryCandidates,
			ManagementRootState:       nav.ManagementRootState,
			ManagementFrameCount:      nav.ManagementFrameCount,
			ManagementTitleCandidates: nav.ManagementTitleCandidates,
			ManagementEntryCandidates: nav.ManagementEntryCandidates,
		}
	}
	for _, attempt := range dto.Attempts {
		out.Attempts = append(out.Attempts, platform.PublishBodyAttemptDiagnostic{
			Strategy: attempt.Strategy, TerminalStage: attempt.TerminalStage,
			ErrorType: attempt.ErrorType, ExpectedStructure: attempt.ExpectedStructure,
			ActualStructure: attempt.ActualStructure, SaveReceipt: attempt.SaveReceipt,
			DraftReloaded: attempt.DraftReloaded,
		})
	}
	return out
}

// executorFormatEvidenceError carries only reviewed structure counts and a
// fixed failure stage from the executor; it is not user-facing.
type executorFormatEvidenceError struct {
	err        error
	validation *pybrowser.FormatValidationDTO
}

func (e *executorFormatEvidenceError) Error() string { return e.err.Error() }
func (e *executorFormatEvidenceError) Unwrap() error { return e.err }

type preSubmitDiagnosticError struct {
	err        error
	diagnostic *platform.PublishPreSubmitDiagnostic
}

func (e *preSubmitDiagnosticError) Error() string { return e.err.Error() }
func (e *preSubmitDiagnosticError) Unwrap() error { return e.err }

func preSubmitDiagnosticOf(err error) *platform.PublishPreSubmitDiagnostic {
	var diagnosed *preSubmitDiagnosticError
	if errors.As(err, &diagnosed) {
		return diagnosed.diagnostic
	}
	return nil
}

func toPostSubmitDiagnostic(dto *pybrowser.PostSubmitDiagnosticDTO) *platform.PublishPostSubmitDiagnostic {
	if dto == nil {
		return nil
	}
	return &platform.PublishPostSubmitDiagnostic{
		RequestState: dto.RequestState, BusinessState: dto.BusinessState,
		Route: dto.Route, ListSurface: dto.ListSurface,
		SubmitPhase: dto.SubmitPhase, ConfirmationState: dto.ConfirmationState,
		ReceiptPostID: dto.ReceiptPostID, SohuResult: dto.SohuResult,
		BaijiaRoute:         dto.BaijiaRoute,
		BaijiaRequestState:  dto.BaijiaRequestState,
		BaijiaBusinessState: dto.BaijiaBusinessState,
		BaijiaArticleLink:   dto.BaijiaArticleLink,
		BaijiaStatusMarker:  dto.BaijiaStatusMarker,
	}
}

type postSubmitDiagnosticError struct {
	err        error
	diagnostic *platform.PublishPostSubmitDiagnostic
}

func (e *postSubmitDiagnosticError) Error() string { return e.err.Error() }
func (e *postSubmitDiagnosticError) Unwrap() error { return e.err }

func postSubmitDiagnosticOf(err error) *platform.PublishPostSubmitDiagnostic {
	var diagnosed *postSubmitDiagnosticError
	if errors.As(err, &diagnosed) {
		return diagnosed.diagnostic
	}
	return nil
}

func (p *pyPublisher) CheckHealth(ctx context.Context, acc *platform.Account) (platform.HealthReport, error) {
	r, err := p.cli.HealthAccountWithProxy(ctx, toAccountDTO(acc), p.proxyURL)
	if err != nil {
		mapped := mapPlatformErr(err)
		if apiErr, ok := pybrowser.AsAPIError(err); ok && apiErr.TransportAmbiguous {
			mapped = &transportAmbiguousPlatformError{err: mapped}
		}
		return platform.HealthReport{Status: "unknown", Note: err.Error()}, mapped
	}
	return platform.HealthReport{OK: r.OK, Status: r.Status, Note: r.Note, QuotaLeft: r.QuotaLeft, AccountName: r.AccountName, AuthorProbeState: r.AuthorProbeState}, nil
}

// transportAmbiguousPlatformError preserves the platform sentinel error while
// telling the account-lease owner that the remote browser may still be alive.
// It deliberately remains internal so ordinary callers cannot opt into an
// unsafe release policy.
type transportAmbiguousPlatformError struct{ err error }

func (e *transportAmbiguousPlatformError) Error() string { return e.err.Error() }
func (e *transportAmbiguousPlatformError) Unwrap() error { return e.err }

func isTransportAmbiguousPlatformError(err error) bool {
	var ambiguous *transportAmbiguousPlatformError
	return errors.As(err, &ambiguous)
}

// Login / FetchStats:Python 不承接(Login 强绑 viewer 的 rod.Page;体系 A 的 Stats 已废)。
func (p *pyPublisher) Login(context.Context, *platform.Account, platform.LoginOpts) (platform.CookieBundle, error) {
	return platform.CookieBundle{}, fmt.Errorf("%w: pybrowser 不支持 login", platform.ErrUnsupported)
}

func (p *pyPublisher) FetchStats(context.Context, *platform.Account, string) (platform.PostStats, error) {
	return platform.PostStats{}, platform.ErrUnsupported
}

// debugBundleError 在保留 platform 哨兵错误语义(Unwrap → errors.Is 仍命中)的同时,
// 携带 pybrowser 失败现场调试包的相对路径,供 failRecord 落到 publish_records.extra。
type debugBundleError struct {
	err    error  // 包了 platform 哨兵链(fmt.Errorf("%w: ...", sentinel))
	bundle string // 相对 storage 根的调试包路径
}

func (e *debugBundleError) Error() string { return e.err.Error() }
func (e *debugBundleError) Unwrap() error { return e.err }

// debugBundleOf 从错误链里取调试包路径(无则空串)。
func debugBundleOf(err error) string {
	var de *debugBundleError
	if errors.As(err, &de) {
		return de.bundle
	}
	return ""
}

var errFormatRepairExhausted = errors.New("format repair exhausted")

// mapPlatformErr 把 pybrowser 中立错误码映射成领域错误。
func mapPlatformErr(err error) error {
	ae, ok := pybrowser.AsAPIError(err)
	if !ok {
		return fmt.Errorf("%w: %v", platform.ErrUnknown, err)
	}
	var sentinel error
	switch ae.Code {
	case pybrowser.CodeLoginRequired:
		sentinel = platform.ErrLoginRequired
	case pybrowser.CodeCaptcha:
		sentinel = platform.ErrCaptcha
	case pybrowser.CodeRateLimit:
		sentinel = platform.ErrRateLimit
	case pybrowser.CodeContentRejected:
		sentinel = platform.ErrContentRejected
	case pybrowser.CodeAccountBanned:
		sentinel = platform.ErrAccountBanned
	case pybrowser.CodePlatformDown:
		sentinel = platform.ErrPlatformDown
	case pybrowser.CodeFormatRepairExhausted:
		sentinel = errFormatRepairExhausted
	case pybrowser.CodeUnsupported:
		sentinel = platform.ErrUnsupported
	default:
		sentinel = platform.ErrUnknown
	}
	wrapped := fmt.Errorf("%w: %s", sentinel, ae.Message)
	if ae.DebugBundle != "" {
		return &debugBundleError{err: wrapped, bundle: ae.DebugBundle}
	}
	return wrapped
}

// toAccountDTO 把 platform.Account 拷成 pybrowser.AccountDTO(含 cookies/storage)。
func toAccountDTO(a *platform.Account) pybrowser.AccountDTO {
	if a == nil {
		return pybrowser.AccountDTO{}
	}
	return pybrowser.AccountDTO{
		ID:                  a.ID,
		TenantID:            a.TenantID,
		PlatformCode:        a.PlatformCode,
		AccountName:         a.AccountName,
		LoginName:           a.LoginName,
		PlatformSubjectHash: a.PlatformSubjectHash,
		Cookies:             toCookieBundle(a.Cookies),
		ExtraConfig:         a.ExtraConfig,
		SensitiveConfig:     a.SensitiveConfig,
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
		out.ExpiresAt = b.ExpiresAt.Format(time.RFC3339)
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

func toArticleDTO(a *platform.Article) pybrowser.ArticleDTO {
	if a == nil {
		return pybrowser.ArticleDTO{}
	}
	dto := pybrowser.ArticleDTO{
		ID:             a.ID,
		Title:          a.Title,
		Content:        a.Content,
		Summary:        a.Summary,
		CoverURL:       a.CoverURL,
		Keywords:       a.Keywords,
		CoverLocalPath: a.CoverLocalPath,
		InlineImages:   a.InlineImages,
	}
	// 把已本地化的封面/插图字节内联(base64)随请求送达执行器(见 ArticleDTO 字段注释:跨进程无共享盘)。
	// 键沿用 InlineImages 的键(原始 URL/ref),Python 端据此重落容器临时文件并回填 cover_local_path/inline_images。
	if b64 := fileToBase64(a.CoverLocalPath); b64 != "" {
		dto.CoverImageB64 = b64
	}
	if len(a.InlineImages) > 0 {
		m := make(map[string]string, len(a.InlineImages))
		for ref, p := range a.InlineImages {
			if b64 := fileToBase64(p); b64 != "" {
				m[ref] = b64
			}
		}
		if len(m) > 0 {
			dto.InlineImagesB64 = m
		}
	}
	return dto
}

// fileToBase64 读本地图片为 base64;空路径/读失败/目录/空文件/超过 maxInlineImageBytes → 返回空串(由 caller 跳过内联)。
func fileToBase64(path string) string {
	if path == "" {
		return ""
	}
	fi, err := os.Stat(path)
	if err != nil || fi.IsDir() || fi.Size() == 0 || fi.Size() > maxInlineImageBytes {
		return ""
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return base64.StdEncoding.EncodeToString(data)
}
