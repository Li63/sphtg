// client.go geo-pybrowser HTTP 客户端。
//
// 设计:本文件**只依赖标准库 + 同包 Supervisor**,绝不 import 任何 domain 包。
// 跨进程 JSON 契约(DTO 的 json tag)逐字对齐 Python app/schemas.py —— 改字段须 Go/Python 双改。
//
// 错误模型对齐 Python 实际实现:
//   - /v1/metric/ask、/v1/publish 失败时返回 **HTTP 200 + 结果体里 error_code 非空**(in-band),
//     不是用 HTTP 状态码表达业务错误;client 解析体内 error_code 归一成中立 *APIError。
//   - FastAPI HTTPException(如鉴权失败 401 / 未实现 501)走非 200,按状态码兜底成 *APIError。
//   - 传输层失败(子进程崩/网络错/超时)→ platform_down。对只读请求由上层按普通故障处理；
//     对发布请求额外标记 TransportAmbiguous，使状态机进入 unknown 并保留账号保护，禁止重试。
//
// 各 domain 适配器(metric/prober.mapProberErr、selfmedia.mapPlatformErr)据 APIError.Code
// 把稳定错误码映射成本域错误,保持 infra 纯净、无循环依赖。
package pybrowser

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// ── 稳定错误码(与 Python app/errors.py 的 ErrorCode 一一对应,出口归一)──
const (
	CodeLoginRequired          = "login_required"
	CodeCaptcha                = "captcha"
	CodeRateLimit              = "rate_limit"
	CodeContentRejected        = "content_rejected"
	CodeAccountBanned          = "account_banned"
	CodePlatformDown           = "platform_down"
	CodeUnsupported            = "unsupported"
	CodeUnknown                = "unknown"
	CodeFormatRepairExhausted  = "format_repair_exhausted"
	CodePublishSessionNotFound = "publish_session_not_found"
	CodeInterventionNotAllowed = "intervention_not_allowed"
	CodeFinalSubmitLocked      = "final_submit_locked"
	CodeAttemptMismatch        = "attempt_mismatch"
	CodeInterventionTimeout    = "intervention_timeout"
)

const (
	formatValidationMarkerStart = "__FORMAT_VALIDATION_V1__"
	formatValidationMarkerEnd   = "__END_FORMAT_VALIDATION_V1__"
	httpFailureMessage          = "HTTP request failed"
)

// APIError 中立错误(domain 适配器据 .Code 映射成 prober.Err* / platform.Err*)。
type APIError struct {
	Code          string
	Message       string
	Status        int // HTTP 状态码;in-band 业务错误为 200
	FailureStage  string
	FailureReason string
	DispatchState string
	// DebugBundle:发文失败时 Python 落盘的现场调试包相对路径(相对 storage 根),
	// 仅 /v1/publish in-band 失败时非空。domain 适配器据此把路径落到 publish_records.extra。
	DebugBundle string
	// FormatValidation 是正文修复耗尽时的无正文结构摘要。
	FormatValidation     *FormatValidationDTO
	PreSubmitDiagnostic  *PreSubmitDiagnosticDTO
	PostSubmitDiagnostic *PostSubmitDiagnosticDTO
	// DebugBundleZipB64:测评失败现场调试包(内存 zip 的 base64),/v1/metric/ask 任意 in-band 失败
	// 均可非空(验证码/登录失效/平台不可用等)。engine_py 据此解码落本机 storage 供超管代入下载离线排障。
	DebugBundleZipB64 string
	// TransportAmbiguous means an HTTP request was handed to the transport but
	// no response was received. The remote browser handler may still be running;
	// account-operation callers must preserve their durable lease fail-closed.
	TransportAmbiguous bool
}

func (e *APIError) Error() string {
	if e.Status != 0 && e.Status != http.StatusOK {
		// This status belongs to the local browser executor, not the AI
		// platform. In particular, HTTP 401 does not prove platform cookies
		// expired. Never include its response body in the persisted error.
		return "pybrowser executor HTTP " + strconv.Itoa(e.Status) + ": " + e.Message
	}
	return "pybrowser: " + e.Code + ": " + e.Message
}

// AsAPIError 供适配器解包(errors.As 兼容)。
func AsAPIError(err error) (*APIError, bool) {
	var ae *APIError
	if errors.As(err, &ae) {
		return ae, true
	}
	return nil, false
}

// ── 线上契约 DTO(字段名 = Python app/schemas.py 的 JSON key,逐字对齐)──
//
// ⚠ Cookie/CookieBundle 的 storage 字段是 **camelCase**(httpOnly/localStorage/sessionStorage/
// expiresAt),与 Go platform 包的 snake_case tag 不同——以 Python schemas.py 为唯一真相。
// 这些类型导出,供 domain 适配器装填(domain→pybrowser 单向依赖,pybrowser 不反向依赖 domain)。

// Cookie 单条 cookie(对齐 schemas.Cookie)。
type Cookie struct {
	Name         string  `json:"name"`
	Value        string  `json:"value"`
	Domain       string  `json:"domain"`
	Path         string  `json:"path"`
	Secure       bool    `json:"secure"`
	HttpOnly     bool    `json:"httpOnly"` // 对齐 Python httpOnly(CDP/前端字段名),非 http_only
	Expires      float64 `json:"expires,omitempty"`
	SameSite     string  `json:"sameSite,omitempty"`
	PartitionKey any     `json:"partitionKey,omitempty"`
}

type OriginStorage struct {
	Origin         string            `json:"origin"`
	LocalStorage   map[string]string `json:"localStorage,omitempty"`
	SessionStorage map[string]string `json:"sessionStorage,omitempty"`
}

// CookieBundle 登录态(对齐 schemas.CookieBundle)。
type CookieBundle struct {
	SchemaVersion  int               `json:"schemaVersion,omitempty"`
	Domain         string            `json:"domain"`
	PrimaryOrigin  string            `json:"primaryOrigin,omitempty"`
	Cookies        []Cookie          `json:"cookies"`
	Extra          map[string]string `json:"extra,omitempty"`
	ExpiresAt      string            `json:"expiresAt,omitempty"`      // Python expiresAt(字符串)
	LocalStorage   map[string]string `json:"localStorage,omitempty"`   // Python localStorage(camelCase)
	SessionStorage map[string]string `json:"sessionStorage,omitempty"` // Python sessionStorage(camelCase)
	Origins        []OriginStorage   `json:"origins,omitempty"`
	CapturedAt     string            `json:"capturedAt,omitempty"`
	BrowserVersion string            `json:"browserVersion,omitempty"`
	RuleVersion    string            `json:"ruleVersion,omitempty"`
}

// AccountDTO 账号(对齐 schemas.Account)。
type AccountDTO struct {
	ID                  int64             `json:"id"`
	TenantID            int64             `json:"tenant_id"`
	PlatformCode        string            `json:"platform_code"`
	AccountName         string            `json:"account_name"`
	LoginName           string            `json:"login_name"`
	PlatformSubjectHash string            `json:"platform_subject_hash,omitempty"`
	CredentialVersion   uint64            `json:"credential_version,omitempty"`
	Cookies             CookieBundle      `json:"cookies"`
	ExtraConfig         map[string]string `json:"extra_config,omitempty"`
	// SensitiveConfig 只在 geo-server → pybrowser 的内部发布请求中传输，禁止写日志/调试包。
	SensitiveConfig map[string]string `json:"sensitive_config,omitempty"`
}

// ArticleDTO 文章(对齐 schemas.Article)。
type ArticleDTO struct {
	ID             int64             `json:"id"`
	Title          string            `json:"title"`
	Content        string            `json:"content"`
	Summary        string            `json:"summary"`
	CoverURL       string            `json:"cover_url"`
	Keywords       []string          `json:"keywords"`
	CoverLocalPath string            `json:"cover_local_path"`
	InlineImages   map[string]string `json:"inline_images"`
	// CoverImageB64 / InlineImagesB64:封面与正文插图的字节(base64),随请求内联。
	// ⭐命门:pybrowser 执行器与 geo-server 进程**不共享文件系统**(容器无挂载/可跨主机),
	// CoverLocalPath/InlineImages 里的本地路径在执行器内不存在 → Python 端 set_input_files 必失败
	// (实测百家号封面/抖音/小红书 "图片 SetFiles 失败" 即此根因)。故把已本地化的图片字节内联,
	// Python 端在容器内重落临时文件后再喂 <input type=file>;键与 InlineImages 同(原始 URL/ref)。
	CoverImageB64   string            `json:"cover_image_b64,omitempty"`
	InlineImagesB64 map[string]string `json:"inline_images_b64,omitempty"`
}

// Citation 信源(对齐 schemas.Citation = {title,url};注意 Go prober.Citation 是 {link,title})。
type Citation struct {
	Title string `json:"title"`
	URL   string `json:"url"`
}

// ── /v1/metric/ask ──

// AskRequestDTO 对齐 schemas.AskRequest。rule 是整条 metric_rules DSL(Go 经请求传入,Python 不读 DB)。
type AskRequestDTO struct {
	PlatformCode               string          `json:"platform_code"`
	Question                   string          `json:"question"`
	ProxyURL                   string          `json:"proxy_url,omitempty"`
	Account                    AccountDTO      `json:"account"`
	BrandNames                 []string        `json:"brand_names,omitempty"`
	TimeoutMs                  int64           `json:"timeout_ms,omitempty"`
	Debug                      bool            `json:"debug,omitempty"`
	ScreenshotDir              string          `json:"screenshot_dir,omitempty"`
	QueryID                    int64           `json:"query_id,omitempty"`
	ExpectedExecutorInstanceID string          `json:"expected_executor_instance_id,omitempty"`
	DispatchOwner              string          `json:"dispatch_owner,omitempty"`
	EvalKind                   string          `json:"eval_kind,omitempty"`
	Rule                       json.RawMessage `json:"rule,omitempty"`
	// CaptchaVisionURL:Python 撞到「按描述多选」九宫格时同步 POST 九宫格图+描述到此(geo-server
	// /internal/captcha/vision-solve)拿匹配格子。空=未配,遇码回落人工。须与 Python schemas.AskRequest 逐字对齐。
	CaptchaVisionURL string `json:"captcha_vision_url,omitempty"`
	// CaptchaSolveURL:测评滑块/旋转/点选验证码复用系统设置里的打码服务。
	CaptchaSolveURL string            `json:"captcha_solve_url,omitempty"`
	GuidedFollowUp  GuidedFollowUpDTO `json:"guided_follow_up,omitempty"`
}

type GuidedFollowUpDTO struct {
	Enabled bool   `json:"enabled"`
	Prompt  string `json:"prompt,omitempty"`
}

type AskRoundDTO struct {
	Question       string     `json:"question"`
	ResponseText   string     `json:"response_text"`
	DurationMs     int        `json:"duration_ms"`
	MentionedBrand bool       `json:"mentioned_brand"`
	MentionRank    int        `json:"mention_rank"`
	Citations      []Citation `json:"citations"`
}

// AskResultDTO 对齐 schemas.AskResult。
//   - ScreenshotB64:截图 PNG 字节的 base64(主转移路径)。geo-server 跑宿主、pybrowser 跑容器时二者
//     无共享文件系统,改由响应体回传字节,Go 解码后写本机 storage(见 prober/engine_py.go)。
//   - ScreenshotPath:共享存储部署下 Python 落盘后回传的路径(无共享 FS 时为空)。
//   - error_code/error_detail 为 in-band 业务错误(成功时为空)。
type AskResultDTO struct {
	ScreenshotPath     string        `json:"screenshot_path"`
	ScreenshotB64      string        `json:"screenshot_b64"`
	ShareURL           string        `json:"share_url"`
	ResponseText       string        `json:"response_text"`
	DurationMs         int           `json:"duration_ms"`
	CaptchaPassedCount int           `json:"captcha_passed_count"`
	MentionedBrand     bool          `json:"mentioned_brand"`
	MentionRank        int           `json:"mention_rank"`
	Citations          []Citation    `json:"citations"`
	FirstRound         *AskRoundDTO  `json:"first_round"`
	GuidedRound        *AskRoundDTO  `json:"guided_round"`
	GuidedStatus       string        `json:"guided_status"`
	GuidedErrorCode    string        `json:"guided_error_code"`
	GuidedErrorDetail  string        `json:"guided_error_detail"`
	ResultMode         string        `json:"result_mode"`
	ErrorCode          string        `json:"error_code"`
	ErrorDetail        string        `json:"error_detail"`
	FailureStage       string        `json:"failure_stage"`
	FailureReason      string        `json:"failure_reason"`
	DispatchState      string        `json:"dispatch_state"`
	RefreshedBundle    *CookieBundle `json:"refreshed_bundle,omitempty"`
	// DebugBundleZipB64:失败现场调试包(内存 zip 的 base64)。任意 error_code 失败均可非空。
	// in-band 失败时 DTO 会被丢弃,故 MetricAsk 把它转挂到 *APIError.DebugBundleZipB64 流到上层落盘。
	DebugBundleZipB64 string `json:"debug_bundle_zip_b64"`
}

// ── /v1/publish ──

// PublishOptsDTO 对齐 schemas.PublishOpts。
type PublishOptsDTO struct {
	AllowManualIntervention bool   `json:"allow_manual_intervention,omitempty"`
	DryRun                  bool   `json:"dry_run"`
	PageRulesVersion        string `json:"page_rules_version,omitempty"`
	InspectionID            string `json:"inspection_id,omitempty"`
	ScheduleAt              string `json:"schedule_at,omitempty"`
	Category                string `json:"category"`
	SnapshotDir             string `json:"snapshot_dir"`
	CallbackURL             string `json:"callback_url"`
	// ViewerSessionID = Go 侧 publish_records 行 id 的字符串化:Python 据此把本次发文的 chromium page
	// 注册到 /internal/viewer/{id},供 Go 边缘只读反代实时画面。⚠ 必须嵌在 opts —— Python 的
	// schemas.PublishOpts.viewer_session_id 在 opts 内(schemas.py:63);若放 PublishRequest 顶层,会被
	// Pydantic(默认 extra=ignore)静默丢弃 → page 永不注册 → 发布实时画面恒黑屏(对齐 login 的 session_id)。
	ViewerSessionID string `json:"viewer_session_id,omitempty"`
	// CaptchaSolveURL:Python 执行器遇验证码时同步 POST 验证码图到此(geo-server /internal/selfmedia/captcha/solve),
	// 读回坐标/角度再自行点击/拖拽;空=未配打码,Python 遇码回落人工。与 callback_url 同源(回环 base 换路径)。
	// 须与 Python schemas.PublishOpts.captcha_solve_url 逐字对齐。
	CaptchaSolveURL string `json:"captcha_solve_url,omitempty"`
	// RecordID = publish_records 行 id(数值,对齐 schemas.py:66);契约完整,当前 Python 仅留作扩展。
	RecordID int64 `json:"record_id,omitempty"`
	// AttemptID binds internal progress callbacks to the current online claim.
	AttemptID string `json:"attempt_id,omitempty"`
	// DeclareAIGenerated 对齐 schemas.PublishOpts.declare_ai_generated:发文勾选平台「AI 生成」声明。
	// 此前 Go DTO 缺此字段 → Pydantic extra=ignore 静默取默认 False → 声明恒不生效;补齐以打通契约。
	DeclareAIGenerated bool `json:"declare_ai_generated"`
}

// PublishRequestDTO 对齐 schemas.PublishRequest(proxy_url 顶层;dry_run/category/viewer_session_id 等均嵌在 opts)。
type PublishRequestDTO struct {
	PlatformCode string         `json:"platform_code"`
	ProxyURL     string         `json:"proxy_url,omitempty"`
	Account      AccountDTO     `json:"account"`
	Article      ArticleDTO     `json:"article"`
	Opts         PublishOptsDTO `json:"opts"` // viewer_session_id / callback_url 等都在此 DTO 内,与 Python schemas 逐字对齐
}

// PublishResultDTO 对齐 schemas.PublishResult。published_at 是字符串;error_code/detail 为 in-band。
type PublishResultDTO struct {
	URL                  string `json:"url"`
	PreviewURL           string `json:"preview_url"`
	PlatformPostID       string `json:"platform_post_id"`
	InspectionID         string `json:"inspection_id"`
	SubmissionReceipt    string `json:"submission_receipt"`
	NavigationTargetKind string `json:"navigation_target_kind"`
	NavigationPageSource string `json:"navigation_page_source"`
	PublishedAt          string `json:"published_at"`
	ErrorCode            string `json:"error_code"`
	ErrorDetail          string `json:"error_detail"`
	// DebugBundle:失败时落盘的现场调试包相对路径(相对 storage 根),成功为空。对齐 schemas.PublishResult.debug_bundle。
	DebugBundle          string                   `json:"debug_bundle"`
	FormatValidation     *FormatValidationDTO     `json:"format_validation,omitempty"`
	PreSubmitDiagnostic  *PreSubmitDiagnosticDTO  `json:"pre_submit_diagnostic,omitempty"`
	PostSubmitDiagnostic *PostSubmitDiagnosticDTO `json:"post_submit_diagnostic,omitempty"`
}

// PostSubmitDiagnosticDTO contains only fixed labels, never page content or URLs.
type PostSubmitDiagnosticDTO struct {
	RequestState        string `json:"request_state"`
	BusinessState       string `json:"business_state"`
	Route               string `json:"route"`
	ListSurface         string `json:"list_surface"`
	SubmitPhase         string `json:"submit_phase,omitempty"`
	ConfirmationState   string `json:"confirmation_state,omitempty"`
	ReceiptPostID       string `json:"receipt_post_id,omitempty"`
	SohuResult          string `json:"sohu_result,omitempty"`
	BaijiaRoute         string `json:"baijia_route,omitempty"`
	BaijiaRequestState  string `json:"baijia_request_state,omitempty"`
	BaijiaBusinessState string `json:"baijia_business_state,omitempty"`
	BaijiaArticleLink   string `json:"baijia_article_link,omitempty"`
	BaijiaStatusMarker  string `json:"baijia_status_marker,omitempty"`
}

type BodyAttemptDiagnosticDTO struct {
	Strategy          string         `json:"strategy"`
	TerminalStage     string         `json:"terminal_stage"`
	ErrorType         string         `json:"error_type"`
	ExpectedStructure map[string]int `json:"expected_structure"`
	ActualStructure   map[string]int `json:"actual_structure"`
	SaveReceipt       *bool          `json:"save_receipt"`
	DraftReloaded     *bool          `json:"draft_reloaded"`
}

type ToutiaoDeclarationProbeDTO struct {
	VisibleMatches string `json:"visible_matches"`
	Owners         string `json:"owners"`
	Attached       string `json:"attached"`
	Visible        string `json:"visible"`
	Enabled        string `json:"enabled"`
	Occlusion      string `json:"occlusion"`
	CheckedBefore  string `json:"checked_before"`
	CheckedAfter   string `json:"checked_after"`
}

type PreSubmitDiagnosticDTO struct {
	Stage                     string                       `json:"stage"`
	FailureSubstage           string                       `json:"failure_substage,omitempty"`
	FinalRequestStatus        string                       `json:"final_request_status,omitempty"`
	FinalReceiptStatus        string                       `json:"final_receipt_status,omitempty"`
	Attempts                  []BodyAttemptDiagnosticDTO   `json:"attempts"`
	NavigatedAfterSave        *bool                        `json:"navigated_after_save"`
	EditorReacquired          *bool                        `json:"editor_reacquired"`
	EditorNavigationResult    string                       `json:"editor_navigation_result,omitempty"`
	WordSyncState             string                       `json:"word_sync_state,omitempty"`
	FrameCountBucket          string                       `json:"frame_count_bucket,omitempty"`
	ImageToolbarResult        string                       `json:"image_toolbar_result,omitempty"`
	ImageToolbarReason        string                       `json:"image_toolbar_reason,omitempty"`
	ImageToolbarEditorBucket  string                       `json:"image_toolbar_editor_bucket,omitempty"`
	ImageToolbarButtonBucket  string                       `json:"image_toolbar_button_bucket,omitempty"`
	ImageToolbarVisibleBucket string                       `json:"image_toolbar_visible_bucket,omitempty"`
	DeclarationProbe          *ToutiaoDeclarationProbeDTO  `json:"declaration_probe,omitempty"`
	SohuNavigation            *SohuNavigationDiagnosticDTO `json:"sohu_navigation,omitempty"`
	BaijiaEditorShape         *BaijiaEditorShapeDTO        `json:"baijia_editor_shape,omitempty"`
	BaijiaServerProbe         *BaijiaServerProbeDTO        `json:"baijia_server_probe,omitempty"`
}

type BaijiaServerProbeDTO struct {
	WritePayloadMatch   string `json:"write_payload_match"`
	WriteHTTP2xx        string `json:"write_http_2xx"`
	ReloadReadBodyMatch string `json:"reload_read_body_match"`
	Contract            string `json:"contract"`
}

type BaijiaEditorShapeDTO struct {
	RouteQuery        string `json:"route_query"`
	EduiCount         string `json:"edui_count"`
	IframeCount       string `json:"iframe_count"`
	BodyCount         string `json:"body_count"`
	BodyWritable      string `json:"body_writable"`
	TopOtherEditables string `json:"top_other_editables"`
	ParentUE          string `json:"parent_ue"`
	ParentV2          string `json:"parent_v2"`
	ChildUE           string `json:"child_ue"`
	ChildV2           string `json:"child_v2"`
	BoundInstances    string `json:"bound_instances"`
	PageErrors        string `json:"page_errors"`
}

type SohuNavigationDiagnosticDTO struct {
	DirectRoute               string `json:"direct_route"`
	DirectStatus              string `json:"direct_status"`
	ManagementRoute           string `json:"management_route"`
	ManagementStatus          string `json:"management_status"`
	MatrixState               string `json:"matrix_state"`
	AccountBinding            string `json:"account_binding"`
	EntryCandidates           string `json:"entry_candidates"`
	AfterClickRoute           string `json:"after_click_route"`
	NewEditorTabs             string `json:"new_editor_tabs"`
	TitleCandidates           string `json:"title_candidates"`
	BodyEditors               string `json:"body_editors"`
	DirectRootState           string `json:"direct_root_state"`
	DirectFrameCount          string `json:"direct_frame_count"`
	DirectTitleCandidates     string `json:"direct_title_candidates"`
	DirectEntryCandidates     string `json:"direct_entry_candidates"`
	ManagementRootState       string `json:"management_root_state"`
	ManagementFrameCount      string `json:"management_frame_count"`
	ManagementTitleCandidates string `json:"management_title_candidates"`
	ManagementEntryCandidates string `json:"management_entry_candidates"`
}

type FormatValidationDTO struct {
	Strategy          string         `json:"strategy"`
	Capability        string         `json:"capability"`
	FailureStage      string         `json:"failure_stage,omitempty"`
	ExpectedStructure map[string]int `json:"expected_structure"`
	ActualStructure   map[string]int `json:"actual_structure"`
	TextCoverage      float64        `json:"text_coverage"`
	FormatPreserved   bool           `json:"format_preserved"`
	DraftReloaded     bool           `json:"draft_reloaded"`
	Reason            string         `json:"reason"`
}

// EncodeFormatValidationMarker preserves the structured diagnostic through the
// legacy platform.Publisher error adapter without adding body/HTML to the error.
// The selfmedia domain strips this internal marker before persisting a user-facing
// message. Base64 keeps delimiters and punctuation unambiguous.
func EncodeFormatValidationMarker(validation *FormatValidationDTO) string {
	if validation == nil {
		return ""
	}
	payload, err := json.Marshal(validation)
	if err != nil {
		return ""
	}
	return formatValidationMarkerStart + base64.RawURLEncoding.EncodeToString(payload) + formatValidationMarkerEnd
}

// DecodeFormatValidationMarker returns the message without the internal marker
// and the validated structure-only payload. Malformed markers are ignored.
func DecodeFormatValidationMarker(message string) (string, *FormatValidationDTO) {
	start := strings.Index(message, formatValidationMarkerStart)
	if start < 0 {
		return message, nil
	}
	payloadStart := start + len(formatValidationMarkerStart)
	relEnd := strings.Index(message[payloadStart:], formatValidationMarkerEnd)
	if relEnd < 0 {
		return message, nil
	}
	end := payloadStart + relEnd
	encoded := message[payloadStart:end]
	data, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return message, nil
	}
	var validation FormatValidationDTO
	if err := json.Unmarshal(data, &validation); err != nil {
		return message, nil
	}
	clean := message[:start] + message[end+len(formatValidationMarkerEnd):]
	return clean, &validation
}

// ── /v1/health/account ──
//
// HealthAccountRequestDTO 对齐 schemas.HealthAccountRequest。健康检测与登录、发文复用同一代理出口。
type HealthAccountRequestDTO struct {
	ProxyURL string     `json:"proxy_url,omitempty"`
	Account  AccountDTO `json:"account"`
}

// 返回按与 Go platform.HealthReport 一致的 json tag 解码(前向契约)。

// HealthReportDTO 账号活性(对齐 platform.HealthReport 的 json tag)。
type HealthReportDTO struct {
	OK               bool   `json:"ok"`
	Status           string `json:"status"`
	Note             string `json:"note"`
	QuotaLeft        int    `json:"quota_left"`
	AccountName      string `json:"account_name"` // 健康检测顺带抓到的平台真实昵称(best-effort,空=没抓到)
	AuthorProbeState string `json:"author_probe_state,omitempty"`
}

// ── /v1/selfmedia/config-options ──

// SelfMediaConfigOptionsRequestDTO 对齐 Python 的账号级动态配置选项请求。
// Account 含登录 Cookie/Storage，仅经内部 Bearer 通道传输；SensitiveConfig 必须为空。
type SelfMediaConfigOptionsRequestDTO struct {
	PlatformCode string     `json:"platform_code"`
	ProxyURL     string     `json:"proxy_url,omitempty"`
	Account      AccountDTO `json:"account"`
	Field        string     `json:"field"`
	CityCode     string     `json:"city_code,omitempty"`
	CategoryCode string     `json:"category_code,omitempty"`
	ZoneID       string     `json:"zone_id,omitempty"`
	TopicID      string     `json:"topic_id,omitempty"`
}

type ConfigOptionDTO struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

type SelfMediaConfigOptionsResultDTO struct {
	Field       string            `json:"field"`
	Options     []ConfigOptionDTO `json:"options"`
	Applicable  bool              `json:"applicable"`
	Required    bool              `json:"required"`
	ErrorCode   string            `json:"error_code"`
	ErrorDetail string            `json:"error_detail"`
}

// ── /v1/selfmedia/verify-unknown ──

// VerifyUnknownRequestDTO is the deliberately narrow request for a read-only
// management-list lookup.  The expected account-subject hash stays in
// geo-server: sending it to the browser would allow an adapter to echo the
// expected value instead of independently observing the logged-in account.
// Likewise, there is intentionally no ArticleDTO/body field on this contract.
type VerifyUnknownRequestDTO struct {
	PlatformCode string     `json:"platform_code"`
	ProxyURL     string     `json:"proxy_url,omitempty"`
	Account      AccountDTO `json:"account"`
	Title        string     `json:"title"`
	WindowStart  time.Time  `json:"window_start"`
	WindowEnd    time.Time  `json:"window_end"`
	CheckpointAt time.Time  `json:"checkpoint_at"`
}

// VerifyUnknownCandidateDTO is one row independently observed in a platform's
// content-management listing. AccountSubjectHash is an observed, one-way
// binding; the raw account subject must never be returned.
type VerifyUnknownCandidateDTO struct {
	PlatformCode        string    `json:"platform_code"`
	AccountID           int64     `json:"account_id"`
	AccountSubjectHash  string    `json:"account_subject_hash"`
	Title               string    `json:"title"`
	PlatformPostID      string    `json:"platform_post_id"`
	PublishedURL        string    `json:"published_url"`
	PlatformPublishedAt time.Time `json:"platform_published_at"`
	ListingState        string    `json:"listing_state"`
}

// VerifyUnknownResultDTO reports both the rows and proof that pagination
// covered the complete requested window. Unsupported and in-band failures are
// explicit, stable outcomes; callers must leave the record unknown.
type VerifyUnknownResultDTO struct {
	Supported              bool                        `json:"supported"`
	Complete               bool                        `json:"complete"`
	ListingExhaustive      bool                        `json:"listing_exhaustive"`
	CurrentAccountVerified bool                        `json:"current_account_verified"`
	CoveredStart           time.Time                   `json:"covered_start"`
	CoveredEnd             time.Time                   `json:"covered_end"`
	PagesScanned           int                         `json:"pages_scanned"`
	RowCountObserved       int                         `json:"row_count_observed"`
	RowCountExpected       int                         `json:"row_count_expected"`
	Candidates             []VerifyUnknownCandidateDTO `json:"candidates"`
	ErrorCode              string                      `json:"error_code"`
	ErrorDetail            string                      `json:"error_detail"`
	FailureSubstage        string                      `json:"failure_substage"`
}

// Client geo-pybrowser HTTP 客户端。复用 supervisor 本次启动的 token 做 Bearer。
type Client struct {
	sup  *Supervisor
	http *http.Client
}

// NewClient 构造。超时由各方法的 ctx/budget 控制,故 http.Client 不设全局 Timeout。
func NewClient(sup *Supervisor) *Client {
	return &Client{sup: sup, http: &http.Client{}}
}

// Healthy 透传 supervisor 健康(给 resolver 熔断 / scheduler 选路用)。
func (c *Client) Healthy() bool { return c != nil && c.sup != nil && c.sup.Healthy() }

// Enabled 透传 supervisor 配置开关(给 admin 面区分"未启用"与"启用但不健康")。
func (c *Client) Enabled() bool { return c != nil && c.sup != nil && c.sup.Enabled() }

// RunningExecutableSHA256 is the actual Python executable used by this
// supervised process, not the archive or package version string.
func (c *Client) RunningExecutableSHA256() string {
	if c == nil || c.sup == nil {
		return ""
	}
	return c.sup.RunningExecutableSHA256()
}

// DistStatus 透传 geo-pybrowser 二进制「运行期获取/更新」状态(运维面展示拉取进度/版本/失败原因)。
func (c *Client) DistStatus() DistStatus {
	if c == nil || c.sup == nil {
		return DistStatus{State: DistIdle}
	}
	return c.sup.DistStatus()
}

// CanRefresh 同步判定是否支持「检查更新 / 重拉」(供 handler 即时反馈;不支持返回原因)。
func (c *Client) CanRefresh() (bool, string) {
	if c == nil || c.sup == nil {
		return false, "geo-pybrowser 未就绪"
	}
	return c.sup.CanRefresh()
}

// Refresh 人工触发:主动检查中心是否有新版 geo-pybrowser 并按需重拉 + 热重启(requireIdle=false:立即换)。
func (c *Client) Refresh(ctx context.Context) (bool, error) {
	if c == nil || c.sup == nil {
		return false, &APIError{Code: CodePlatformDown, Message: "pybrowser supervisor nil"}
	}
	return c.sup.Refresh(ctx, false)
}

// GetJSON 透传 GET 子进程只读端点(如 /v1/pool/stats、/v1/chromium/status),
// 原样回传 JSON 字节给上层 admin handler。子进程未启用/不健康/网络错 → *APIError(platform_down)。
// 与 do() 分离:这些是运维只读探针,无 in-band error_code 语义,不复用 POST 业务通道。
func (c *Client) GetJSON(ctx context.Context, path string) (json.RawMessage, error) {
	if c == nil || c.sup == nil {
		return nil, &APIError{Code: CodePlatformDown, Message: "pybrowser supervisor nil"}
	}
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, c.sup.BaseURL()+path, nil)
	if err != nil {
		return nil, &APIError{Code: CodeUnknown, Message: err.Error()}
	}
	req.Header.Set("Authorization", "Bearer "+c.sup.Token())
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, &APIError{Code: CodePlatformDown, Message: err.Error()}
	}
	defer func() { _, _ = io.Copy(io.Discard, resp.Body); _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, &APIError{Status: resp.StatusCode, Code: httpStatusToCode(resp.StatusCode),
			Message: httpFailureMessage}
	}
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return json.RawMessage(data), nil
}

// MetricAsk 调 /v1/metric/ask。成功返回 AskResultDTO;in-band error_code 或传输错误 → *APIError。
func (c *Client) MetricAsk(ctx context.Context, req AskRequestDTO) (AskResultDTO, error) {
	var out AskResultDTO
	if err := c.do(ctx, "/v1/metric/ask", req, &out, deadlineForAsk(req)); err != nil {
		return AskResultDTO{}, err
	}
	if out.ErrorCode != "" {
		// 返回部分 DTO 让上层保留已完成轮次的审计字段；错误仍通过 APIError 分类。
		return out, &APIError{Code: out.ErrorCode, Message: out.ErrorDetail, Status: http.StatusOK,
			FailureStage: out.FailureStage, FailureReason: out.FailureReason, DispatchState: out.DispatchState,
			DebugBundleZipB64: out.DebugBundleZipB64}
	}
	return out, nil
}

// MetricQueryQuiesceDTO is an executor-fenced, atomic tombstone result. It
// prevents an Ask already handed to the network from entering after recovery.
type MetricQueryQuiesceDTO struct {
	QueryID       int64  `json:"query_id"`
	DispatchOwner string `json:"dispatch_owner"`
	InstanceID    string `json:"instance_id"`
	Matched       bool   `json:"matched"`
	Active        bool   `json:"active"`
}

func (c *Client) QuiesceMetricQuery(ctx context.Context, queryID int64, owner, instanceID string) (MetricQueryQuiesceDTO, error) {
	var out MetricQueryQuiesceDTO
	if queryID <= 0 || owner == "" || instanceID == "" {
		return out, errors.New("missing metric query executor identity")
	}
	path := "/v1/metric/queries/" + strconv.FormatInt(queryID, 10) + "/quiesce"
	err := c.do(ctx, path, map[string]string{
		"dispatch_owner": owner, "expected_instance_id": instanceID,
	}, &out, 5*time.Second)
	return out, err
}

type PublishInterventionResult struct {
	OK                           bool   `json:"ok"`
	ControlMode                  string `json:"control_mode"`
	Readonly                     bool   `json:"readonly"`
	RemainingInterventionSeconds int    `json:"remaining_intervention_seconds"`
}

func (c *Client) SetPublishIntervention(ctx context.Context, sessionID, attemptID, action string) (PublishInterventionResult, error) {
	var out PublishInterventionResult
	path := "/v1/publish/" + url.PathEscape(sessionID) + "/intervention"
	body := map[string]string{"action": action, "attempt_id": attemptID}
	err := c.do(ctx, path, body, &out, 10*time.Second)
	return out, err
}

func interventionErrorCode(body io.Reader) string {
	var envelope struct {
		Detail any `json:"detail"`
	}
	if json.NewDecoder(io.LimitReader(body, 8192)).Decode(&envelope) != nil {
		return CodeUnknown
	}
	code, _ := envelope.Detail.(string)
	if detail, ok := envelope.Detail.(map[string]any); ok {
		code, _ = detail["code"].(string)
		if code == "" {
			code, _ = detail["detail"].(string)
		}
	}
	switch code {
	case CodePublishSessionNotFound, CodeInterventionNotAllowed, CodeFinalSubmitLocked, CodeAttemptMismatch, CodeInterventionTimeout:
		return code
	default:
		return CodeUnknown
	}
}

// Publish 调 /v1/publish。成功返回 PublishResultDTO;in-band error_code 或传输错误 → *APIError。
// 一旦请求已交给远端发布端点，除能够证明在处理器执行前拒绝的 HTTP 状态外，
// 非契约响应都必须标为结果不确定。不能用“没有收到合法 JSON”推断最终提交未发生。
func (c *Client) Publish(ctx context.Context, req PublishRequestDTO) (PublishResultDTO, error) {
	var out PublishResultDTO
	budget := 6*time.Minute + 30*time.Second
	if req.Opts.AllowManualIntervention {
		budget += 10 * time.Minute
	}
	if err := c.do(ctx, "/v1/publish", req, &out, budget); err != nil {
		markPublishResponseAmbiguous(err)
		return PublishResultDTO{}, err
	}
	if out.ErrorCode != "" {
		// 带上调试包路径:in-band 失败时 DTO 被丢弃,只有 APIError 流到上层,故把 debug_bundle 挂到 APIError。
		message := out.ErrorDetail
		if marker := EncodeFormatValidationMarker(out.FormatValidation); marker != "" {
			message += marker
		}
		return PublishResultDTO{}, &APIError{Code: out.ErrorCode, Message: message, Status: http.StatusOK,
			DebugBundle: out.DebugBundle, FormatValidation: out.FormatValidation,
			PreSubmitDiagnostic: out.PreSubmitDiagnostic, PostSubmitDiagnostic: out.PostSubmitDiagnostic}
	}
	return out, nil
}

// CloseDryRunInspection asks the local executor to close the retained editor.
// The caller must keep its durable account lease until closed=true is returned.
func (c *Client) CloseDryRunInspection(ctx context.Context, inspectionID string) (bool, error) {
	var out struct {
		Closed bool `json:"closed"`
	}
	err := c.do(ctx, "/v1/dry-run-inspections/"+inspectionID+"/close", struct{}{}, &out, 10*time.Second)
	return out.Closed, err
}

// markPublishResponseAmbiguous mutates only the freshly-created APIError from
// Client.do. 401/403 are rejected by the internal bearer boundary, 404/405 by
// routing, and 422 by FastAPI request validation, all before the publish
// handler can operate the browser. Every other non-contract response is
// fail-closed because the remote handler may already have clicked submit.
func markPublishResponseAmbiguous(err error) {
	ae, ok := AsAPIError(err)
	if !ok || ae.TransportAmbiguous {
		return
	}
	switch ae.Status {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound,
		http.StatusMethodNotAllowed, http.StatusUnprocessableEntity:
		return
	case 0:
		// Status zero is used for local request construction/marshal failures and
		// therefore does not prove that the request crossed the transport boundary.
		return
	default:
		ae.TransportAmbiguous = true
	}
}

// HealthAccount 调 /v1/health/account；保留无代理调用兼容入口。
func (c *Client) HealthAccount(ctx context.Context, acc AccountDTO) (HealthReportDTO, error) {
	return c.HealthAccountWithProxy(ctx, acc, "")
}

// HealthAccountWithProxy 调 /v1/health/account，并确保检测与该账号登录/发文使用相同出口。
func (c *Client) HealthAccountWithProxy(ctx context.Context, acc AccountDTO, proxyURL string) (HealthReportDTO, error) {
	var out HealthReportDTO
	req := HealthAccountRequestDTO{ProxyURL: proxyURL, Account: acc}
	if err := c.do(ctx, "/v1/health/account", req, &out, 60*time.Second); err != nil {
		return HealthReportDTO{}, err
	}
	return out, nil
}

// SelfMediaConfigOptions 读取平台真站动态选项。失败沿用发布器 in-band
// error_code 契约，但不保留调试包，避免配置探测产生含登录态的可下载产物。
func (c *Client) SelfMediaConfigOptions(ctx context.Context, req SelfMediaConfigOptionsRequestDTO) (SelfMediaConfigOptionsResultDTO, error) {
	// 配置发现不需要联系人信息；在 infra 边界再做一次防御性清理，
	// 避免上层误传或历史 extra_config 污染将电话/地址送到浏览器。
	req.Account.SensitiveConfig = nil
	if req.Account.ExtraConfig != nil {
		public := make(map[string]string, len(req.Account.ExtraConfig))
		for key, value := range req.Account.ExtraConfig {
			if key != "contact_phone" && key != "business_address" {
				public[key] = value
			}
		}
		req.Account.ExtraConfig = public
	}
	var out SelfMediaConfigOptionsResultDTO
	if err := c.do(ctx, "/v1/selfmedia/config-options", req, &out, 60*time.Second); err != nil {
		return SelfMediaConfigOptionsResultDTO{}, err
	}
	if out.ErrorCode != "" {
		return SelfMediaConfigOptionsResultDTO{}, &APIError{
			Code: out.ErrorCode, Message: out.ErrorDetail, Status: http.StatusOK,
		}
	}
	return out, nil
}

// VerifyUnknown performs one bounded, read-only management-list lookup. The
// 150-second hard ceiling matches the domain reconciler and prevents a stalled
// browser from holding the account verification lease indefinitely.
func (c *Client) VerifyUnknown(ctx context.Context, req VerifyUnknownRequestDTO) (VerifyUnknownResultDTO, error) {
	req.Account = accountForUnknownVerification(req.Account)

	var out VerifyUnknownResultDTO
	if err := c.do(ctx, "/v1/selfmedia/verify-unknown", req, &out, 150*time.Second); err != nil {
		return VerifyUnknownResultDTO{}, err
	}
	if out.ErrorCode != "" {
		// Keep only the typed in-band response for the read-only diagnosis.
		// The domain applies a fixed allowlist before persisting this field.
		return out, &APIError{
			Code: out.ErrorCode, Message: out.ErrorDetail, Status: http.StatusOK,
		}
	}
	return out, nil
}

// accountForUnknownVerification makes a defensive copy so the caller's DTO is
// not mutated while removing values that cannot be required by a read-only
// listing. In particular, the expected identity hash and article content must
// never cross this trust boundary.
func accountForUnknownVerification(account AccountDTO) AccountDTO {
	account.AccountName = ""
	account.LoginName = ""
	account.SensitiveConfig = nil
	// ExtraConfig is an extension map, so a blacklist cannot prove that future
	// or historical identity aliases are absent. Verification adapters need no
	// publishing config; drop the map at the last HTTP boundary as well.
	account.ExtraConfig = nil
	return account
}

// ── 传输层 ──

func deadlineFor(timeoutMs int64) time.Duration {
	if timeoutMs <= 0 {
		return 300 * time.Second // metric ask 单次默认硬上界
	}
	return time.Duration(timeoutMs)*time.Millisecond + 30*time.Second // 留 Python 收尾余量
}

// deadlineForAsk 对齐 Python metric endpoint 的整体看门狗：guided 模式最多两轮，
// Python 预算为 2*perRound+150s；Go 再留 30s 给 JSON/截图传输与进程收尾。
// 单轮继续沿用历史 deadlineFor，避免扩大既有请求占槽时间。
func deadlineForAsk(req AskRequestDTO) time.Duration {
	if !req.GuidedFollowUp.Enabled {
		return deadlineFor(req.TimeoutMs)
	}
	perRound := 240 * time.Second
	if req.TimeoutMs > 0 {
		perRound = time.Duration(req.TimeoutMs) * time.Millisecond
	}
	return 2*perRound + 150*time.Second + 30*time.Second
}

func (c *Client) do(ctx context.Context, path string, body, out any, budget time.Duration) error {
	if c.sup == nil {
		return &APIError{Code: CodePlatformDown, Message: "pybrowser supervisor nil"}
	}
	cctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()

	buf, err := json.Marshal(body)
	if err != nil {
		return &APIError{Code: CodeUnknown, Message: "marshal: " + err.Error()}
	}
	req, err := http.NewRequestWithContext(cctx, http.MethodPost, c.sup.BaseURL()+path, bytes.NewReader(buf))
	if err != nil {
		return &APIError{Code: CodeUnknown, Message: err.Error()}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.sup.Token())

	resp, err := c.http.Do(req)
	if err != nil {
		// 请求已经交给传输层但没有收到响应。发布调用必须按结果不确定处理；
		// 只读调用可以继续把稳定错误码映射为 platform_down。
		return &APIError{Code: CodePlatformDown, Message: err.Error(),
			FailureStage: "transport", FailureReason: "executor_transport_unknown",
			DispatchState: "unknown", TransportAmbiguous: true}
	}
	defer func() { _, _ = io.Copy(io.Discard, resp.Body); _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		code := httpStatusToCode(resp.StatusCode)
		if _, ok := out.(*PublishInterventionResult); ok && (resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusConflict) {
			code = interventionErrorCode(resp.Body)
		}
		return &APIError{
			Status:        resp.StatusCode,
			Code:          code,
			Message:       httpFailureMessage,
			FailureStage:  "transport",
			FailureReason: "executor_http_error",
			DispatchState: "unknown",
		}
	}

	// 48MB 上限:metric ask 现把截图 PNG 以 base64 随响应回传(无共享 FS 部署的主转移路径),
	// tall_element/long_expand 长图(高度封顶 20000px)base64 后偶可达十几 MB;留足头寸,
	// 避免响应被 LimitReader 截断致 JSON 解析失败、整次 ask 误判失败(仅丢截图也比丢答案严重)。
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 48<<20))
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		// Status 200 proves the request reached a handler. Publish applies its
		// endpoint-specific ambiguity policy; read-only callers simply ignore the flag.
		return &APIError{Status: http.StatusOK, Code: CodeUnknown, Message: "decode 200 body: " + err.Error()}
	}
	return nil
}

func httpStatusToCode(status int) string {
	switch {
	case status == http.StatusUnauthorized, status == http.StatusForbidden:
		return CodeLoginRequired
	case status == http.StatusTooManyRequests:
		return CodeRateLimit
	case status == http.StatusNotImplemented:
		return CodeUnsupported
	case status >= 500:
		return CodePlatformDown
	default:
		return CodeUnknown
	}
}
