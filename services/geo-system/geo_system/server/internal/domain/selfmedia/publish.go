package selfmedia

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/go-rod/rod"
	"go.uber.org/zap"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/yuanxujie/geo-system/internal/domain/article"
	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/platform/browserkit"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	pybrowserinfra "github.com/yuanxujie/geo-system/internal/infra/pybrowser"
)

// recordExtra publish_records.extra 的自媒体发文形态(实时步骤 + 展示名)。
type recordExtra struct {
	Kind               string   `json:"kind,omitempty"`               // 固定 "selfmedia"
	SohuChildIDHash    string   `json:"sohu_child_id_hash,omitempty"` // 认领时固化的矩阵子号数字 ID 摘要
	ToutiaoSubjectHash string   `json:"toutiao_subject_hash,omitempty"`
	BaijiaSubjectHash  string   `json:"baijia_subject_hash,omitempty"`
	AccountName        string   `json:"account_name,omitempty"`  // 账号显示名
	PlatformName       string   `json:"platform_name,omitempty"` // 平台中文名
	CurrentStep        string   `json:"current_step,omitempty"`  // 当前步骤(实时状态)
	StepHistory        []string `json:"step_history,omitempty"`  // 步骤流水(最近 N 条)
	Reasons            []string `json:"reasons,omitempty"`       // 失败/跳过原因
	// PreviewURL 审核中文章的登录态预览链(目前仅网易号填):账号登录的浏览器里可立即查看;
	// published_url(公开直链)在审核通过前打不开,前端据此额外展示一个「审核中预览」入口。
	PreviewURL           string `json:"preview_url,omitempty"`
	SubmissionReceipt    string `json:"submission_receipt,omitempty"`
	NavigationTargetKind string `json:"navigation_target_kind,omitempty"`
	NavigationPageSource string `json:"navigation_page_source,omitempty"`
	// VerificationMethod distinguishes direct platform receipts from later
	// read-only confirmation, including the weaker legacy-title inference.
	VerificationMethod      string                       `json:"verification_method,omitempty"`
	VerificationConfirmedAt *time.Time                   `json:"verification_confirmed_at,omitempty"`
	Verification            *unknownVerificationProgress `json:"verification,omitempty"`
	ManualReview            *manualRecordReview          `json:"manual_review,omitempty"`
	ReceiptSupplement       *desktopReceiptSupplement    `json:"receipt_supplement,omitempty"`
	PreSubmitReview         *desktopPreSubmitReview      `json:"pre_submit_review,omitempty"`
	// DebugBundlePath 发文失败时 Python 落盘的现场调试包相对路径(相对 storage 根,如
	// selfmedia_debug/2026-06-29/…)。仅失败记录有;经 super_admin 端点打包下载排障。绝不外露给租户。
	DebugBundlePath string `json:"debug_bundle_path,omitempty"`
	// Acceptance 表示待开放平台的一次性真站验收记录。即使失败/未知也不可重试或删除。
	Acceptance              bool `json:"acceptance,omitempty"`
	AllowManualIntervention bool `json:"allow_manual_intervention,omitempty"`
	// SubmitState 记录内部最终提交检查点，供发布流程和平台冷却计算使用。
	// 普通发布失败后允许用户显式重试；一次性真站验收由独立凭证表锁定。
	SubmitState string `json:"submit_state,omitempty"`
	// FailurePhase/FailureFingerprint/RetrySafety 是内部失败诊断信息。它们只由
	// 稳定枚举、平台代码和持久化检查点推导，绝不包含正文、Cookie、凭据或原始错误文本。
	FailurePhase       string `json:"failure_phase,omitempty"`
	FailureFingerprint string `json:"failure_fingerprint,omitempty"`
	RetrySafety        string `json:"retry_safety,omitempty"`
	// RateLimitRecoverAt 是平台未提供精确 Retry-After 时采用的保守人工恢复时间；
	// 仅用于展示，系统不会据此自动重发。
	RateLimitRecoverAt *time.Time `json:"rate_limit_recover_at,omitempty"`
	// FormatValidation 承载富文本写入的结构校验摘要。发布器未回传校验结果时保持为空，
	// 避免把“没有证据”误写为格式已保留。
	FormatValidation *formatValidation `json:"format_validation,omitempty"`
	// PreSubmitDiagnostic is internal only; handlers strip it from tenant DTOs.
	PreSubmitDiagnostic *preSubmitDiagnostic `json:"pre_submit_diagnostic,omitempty"`
	// PostSubmitDiagnostic contains fixed labels for a checkpointed unknown result.
	PostSubmitDiagnostic *postSubmitDiagnostic `json:"post_submit_diagnostic,omitempty"`
	// DesktopAttemptID/DesktopAssets bind every asset download to the exact
	// article snapshot used when a desktop attempt was claimed. They are
	// internal-only and stripped from portal DTOs.
	DesktopAttemptID string             `json:"desktop_attempt_id,omitempty"`
	DesktopAssets    []DesktopTaskAsset `json:"desktop_assets,omitempty"`
	// DesktopSnapshotDigest is the server-computed identity of the exact task
	// snapshot handed to a desktop executor. It intentionally describes the
	// claimed task, not the final editor contents: users may edit the draft
	// before submitting, while the final checkpoint must still prove it belongs
	// to this record/attempt.
	DesktopSnapshotDigest string `json:"desktop_snapshot_digest,omitempty"`
	// SubmittedTitle and CheckpointSnapshotDigest bind the final checkpoint to
	// the task input. Desktop publishing does not reread editor content; when a
	// human intervened, SubmittedTitle cannot be used to reconcile an unknown
	// outcome. Neither value is emitted to logs or remote verifier diagnostics.
	SubmittedTitle           string `json:"submitted_title,omitempty"`
	CheckpointSnapshotDigest string `json:"checkpoint_snapshot_digest,omitempty"`
	// OnlineGlobalGrant binds final submission to the live online-only switch.
	// A midflight revocation stops this attempt before the final click.
	OnlineGlobalGrant bool `json:"online_global_grant,omitempty"`
}

// formatValidation 是 publish_records.extra 内部使用的格式校验摘要。计数项使用
// 稳定结构名（如 headings/bold/list_items），不保存正文或渲染后的 HTML。
type formatValidation struct {
	Strategy          string         `json:"strategy,omitempty"`
	Capability        string         `json:"capability,omitempty"`
	FailureStage      string         `json:"failure_stage,omitempty"`
	ExpectedStructure map[string]int `json:"expected_structure,omitempty"`
	ActualStructure   map[string]int `json:"actual_structure,omitempty"`
	TextCoverage      float64        `json:"text_coverage"`
	FormatPreserved   bool           `json:"format_preserved"`
	DraftReloaded     bool           `json:"draft_reloaded"`
	Reason            string         `json:"reason,omitempty"`
}

type postSubmitDiagnostic struct {
	RequestState        string `json:"request_state,omitempty"`
	BusinessState       string `json:"business_state,omitempty"`
	Route               string `json:"route,omitempty"`
	ListSurface         string `json:"list_surface,omitempty"`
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

type bodyAttemptDiagnostic struct {
	Strategy          string         `json:"strategy"`
	TerminalStage     string         `json:"terminal_stage"`
	ErrorType         string         `json:"error_type,omitempty"`
	ExpectedStructure map[string]int `json:"expected_structure,omitempty"`
	ActualStructure   map[string]int `json:"actual_structure,omitempty"`
	SaveReceipt       *bool          `json:"save_receipt,omitempty"`
	DraftReloaded     *bool          `json:"draft_reloaded,omitempty"`
}

type toutiaoDeclarationProbe struct {
	VisibleMatches string `json:"visible_matches"`
	Owners         string `json:"owners"`
	Attached       string `json:"attached"`
	Visible        string `json:"visible"`
	Enabled        string `json:"enabled"`
	Occlusion      string `json:"occlusion"`
	CheckedBefore  string `json:"checked_before"`
	CheckedAfter   string `json:"checked_after"`
}

type preSubmitDiagnostic struct {
	Stage                     string                       `json:"stage"`
	FailureSubstage           string                       `json:"failure_substage,omitempty"`
	FinalRequestStatus        string                       `json:"final_request_status,omitempty"`
	FinalReceiptStatus        string                       `json:"final_receipt_status,omitempty"`
	Attempts                  []bodyAttemptDiagnostic      `json:"attempts,omitempty"`
	NavigatedAfterSave        *bool                        `json:"navigated_after_save,omitempty"`
	EditorReacquired          *bool                        `json:"editor_reacquired,omitempty"`
	EditorNavigationResult    string                       `json:"editor_navigation_result,omitempty"`
	WordSyncState             string                       `json:"word_sync_state,omitempty"`
	FrameCountBucket          string                       `json:"frame_count_bucket,omitempty"`
	ImageToolbarResult        string                       `json:"image_toolbar_result,omitempty"`
	ImageToolbarReason        string                       `json:"image_toolbar_reason,omitempty"`
	ImageToolbarEditorBucket  string                       `json:"image_toolbar_editor_bucket,omitempty"`
	ImageToolbarButtonBucket  string                       `json:"image_toolbar_button_bucket,omitempty"`
	ImageToolbarVisibleBucket string                       `json:"image_toolbar_visible_bucket,omitempty"`
	DeclarationProbe          *toutiaoDeclarationProbe     `json:"declaration_probe,omitempty"`
	SohuNavigation            *sohuNavigationDiagnostic    `json:"sohu_navigation,omitempty"`
	BaijiaEditorShape         *baijiaEditorShapeDiagnostic `json:"baijia_editor_shape,omitempty"`
	BaijiaServerProbe         *baijiaServerProbeDiagnostic `json:"baijia_server_probe,omitempty"`
}

type baijiaServerProbeDiagnostic struct {
	WritePayloadMatch   string `json:"write_payload_match"`
	WriteHTTP2xx        string `json:"write_http_2xx"`
	ReloadReadBodyMatch string `json:"reload_read_body_match"`
	Contract            string `json:"contract"`
}

type baijiaEditorShapeDiagnostic struct {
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

type sohuNavigationDiagnostic struct {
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

const (
	retrySafetySafeBeforeSubmit     = "safe_before_submit"
	retrySafetyManualActionRequired = "manual_action_required"
	retrySafetyOutcomeUnknown       = "outcome_unknown"
)

const (
	submitStateFinalStarted         = "final_submit_started"
	submitStateFinalContinuation    = "final_submit_continuation"
	submitStateFinalContinuationEnd = "final_submit_continuation_end"
	maxFinalSubmitContinuations     = 4
)

type finalSubmitLatch struct {
	mu            sync.Mutex
	started       bool
	continuations map[string]bool
	refusalErr    error
}

func (l *finalSubmitLatch) continuation(action, state string, persist func() error) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.started {
		return fmt.Errorf("%w: 最终确认不能早于最终提交检查点", platform.ErrUnknown)
	}
	if state != submitStateFinalContinuation && state != submitStateFinalContinuationEnd {
		return fmt.Errorf("%w: 非法最终提交状态 %q", platform.ErrUnknown, state)
	}
	action = strings.TrimSpace(action)
	if action == "" {
		return fmt.Errorf("%w: 最终确认动作名称为空", platform.ErrUnknown)
	}
	if l.continuations == nil {
		l.continuations = make(map[string]bool)
	}
	if state == submitStateFinalContinuationEnd {
		hasContinuation := false
		for existing := range l.continuations {
			if strings.HasPrefix(existing, submitStateFinalContinuation+"\x00") {
				hasContinuation = true
				break
			}
		}
		if !hasContinuation {
			return fmt.Errorf("%w: 最终确认阶段状态无效", platform.ErrUnknown)
		}
	}
	key := state + "\x00" + action
	if l.continuations[key] {
		return fmt.Errorf("%w: 最终确认动作已经开始，禁止再次触发", platform.ErrUnknown)
	}
	if state == submitStateFinalContinuation {
		count := 0
		for existing := range l.continuations {
			if strings.HasPrefix(existing, submitStateFinalContinuation+"\x00") {
				count++
			}
		}
		if count >= maxFinalSubmitContinuations {
			return fmt.Errorf("%w: 最终确认动作数量超出安全上限", platform.ErrUnknown)
		}
	}
	if err := persist(); err != nil {
		return err
	}
	l.continuations[key] = true
	return nil
}

func isPreSubmitCheckpointRefusal(err error) bool {
	return errors.Is(err, ErrOnlinePublishNotAllowed) ||
		errors.Is(err, errCompetingSubmit) ||
		errors.Is(err, errFinalSubmitCircuitOpen) ||
		errors.Is(err, errFinalSubmitAuthorizationExpired)
}

func (l *finalSubmitLatch) checkpoint(persist func() error) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.started {
		return fmt.Errorf("%w: 最终提交动作已经开始，禁止再次触发", platform.ErrUnknown)
	}
	if err := persist(); err != nil {
		if isPreSubmitCheckpointRefusal(err) {
			l.refusalErr = err
		}
		return err
	}
	l.started = true
	l.refusalErr = nil
	return nil
}

func (l *finalSubmitLatch) checkpointRefusal() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.started {
		return nil
	}
	return l.refusalErr
}

func (l *finalSubmitLatch) checkpointed() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.started
}

func requireFinalSubmitCheckpoint(latch *finalSubmitLatch) error {
	if latch == nil || !latch.checkpointed() {
		return fmt.Errorf("%w: 发布器返回成功但缺少持久化最终提交检查点，结果不可确认", platform.ErrUnknown)
	}
	return nil
}

func resolvePublishFailure(latch *finalSubmitLatch, err error) error {
	if err == nil || latch == nil {
		return err
	}
	if refusal := latch.checkpointRefusal(); refusal != nil && (errors.Is(refusal, ErrOnlinePublishNotAllowed) || classifyErr(err) == "unknown") {
		return refusal
	}
	return err
}

// runPublish 执行单条发布记录:装配文章 + 账号 → 跑对应 platform.Publisher。返回非 nil 即失败。
func (s *Service) runPublish(ctx context.Context, rec *publish.Record, onlineGlobalGrant bool) error {
	return s.runPublishWithPolicyAndGrant(ctx, rec, false, onlineGlobalGrant)
}

// runPublishWithPolicy 的 allowDisabled 仅供待开放平台的一次性真实验收使用。普通队列始终
// 传 false；验收入口在创建不可重复的 running 记录并限制具体平台后才允许绕过 Enabled。
func (s *Service) runPublishWithPolicy(ctx context.Context, rec *publish.Record, allowDisabled bool) error {
	return s.runPublishWithPolicyAndGrant(ctx, rec, allowDisabled, false)
}

func (s *Service) runPublishWithPolicyAndGrant(ctx context.Context, rec *publish.Record, allowDisabled, onlineGlobalGrant bool) error {
	defer s.setRecordViewerInteractive(rec.ID, false)
	if err := s.requireOnline(rec.TenantID); err != nil {
		return err
	}
	allowManualIntervention := onlineInterventionAllowed(*rec)
	if rec.PageRulesVersion != "" &&
		(rec.ExecutorRevision == "" || rec.ExecutorRevision != s.onlineExecutorRevision()) {
		return fmt.Errorf("%w: 执行器版本与认领时不一致", platform.ErrPlatformDown)
	}
	// 认证域二次门禁:浏览器发文动作前复查(堵「派发后认证被驳回」的窗口;Dispatch 已查过一次)。
	if err := s.tenants.EnsureCertVerified(rec.TenantID); err != nil {
		return err
	}
	acc, bundle, err := s.accounts.GetWithCookiesForPublish(rec.TenantID, rec.AccountID)
	if err != nil {
		return fmt.Errorf("账号不可用: %w", err)
	}
	spec, ok := Get(rec.PlatformCode)
	if !ok || (!spec.Enabled && !allowDisabled) {
		return fmt.Errorf("%w: %s", ErrPlatformDisabled, rec.PlatformCode)
	}
	publicConfig, sensitiveConfig, err := s.accountPublishConfig(acc)
	if err != nil {
		return err
	}
	publishConfig := mergeAccountPublishConfig(publicConfig, sensitiveConfig)
	if reasons := spec.ValidateAccountConfig(publishConfig); len(reasons) > 0 {
		return fmt.Errorf("%w: %s", platform.ErrContentRejected, strings.Join(reasons, ";"))
	}
	art, err := s.articles.Get(rec.TenantID, rec.ArticleID)
	if err != nil {
		return fmt.Errorf("文章不可用: %w", err)
	}
	title := strings.TrimSpace(art.Title)
	content := articleContent(art)
	cover := strings.TrimSpace(art.CoverURL)

	// 发布前再校验一次(防 dispatch 后文章被改)。
	if reasons := spec.ValidateForAccount(title, content, cover, len(extractImageURLs(content)) > 0, publishConfig); len(reasons) > 0 {
		return fmt.Errorf("%w: %s", platform.ErrContentRejected, strings.Join(reasons, ";"))
	}
	content, tableCount := prepareTablesForPlatform(content, spec.TableMode)
	checkpointSnapshotDigest, err := publishEvidenceDigest(
		spec, acc, art, content, publicConfig, sensitiveConfig, rec.DeclareAIGenerated,
	)
	if err != nil {
		return fmt.Errorf("生成发布证据快照失败: %w", err)
	}

	li, err := s.localizeArticleImages(ctx, rec.AccountID, content, cover)
	if err != nil {
		return fmt.Errorf("图片本地化失败: %w", err)
	}
	defer li.cleanup()

	pacc := toPlatformAccount(acc, bundle)
	sohuChildIDHash := ""
	if rec.PlatformCode == "sohu" && sohuUsesChildBindingVersion(rec.PageRulesVersion) {
		sohuChildIDHash = sohuHistoricalChildHash(rec.Extra)
		if sohuChildIDHash != "" {
			current, err := sohuChildHashFromBundle(bundle, acc.PlatformSubjectHash)
			if err != nil || (current != "" && current != sohuChildIDHash) {
				return fmt.Errorf("%w: 搜狐子账号身份与认领时不一致", platform.ErrPlatformDown)
			}
		}
	}
	if rec.PageRulesVersion != "" {
		if !onlinePageRulesExecutable(rec.PlatformCode, rec.PageRulesVersion) ||
			acc.PlatformSubjectHash != rec.AccountSubjectHash {
			return fmt.Errorf("%w: 页面规则或认领时账号主体不一致", platform.ErrPlatformDown)
		}
		pacc.PlatformSubjectHash = rec.AccountSubjectHash
	}
	pacc.ExtraConfig = publicConfig
	pacc.SensitiveConfig = sensitiveConfig
	art2 := &platform.Article{
		ID:             art.ID,
		Title:          title,
		Content:        content,
		Summary:        strings.TrimSpace(art.Summary),
		CoverURL:       cover,
		Keywords:       keywordsOf(art),
		CoverLocalPath: li.CoverLocalPath,
		InlineImages:   li.Inline,
	}

	// 防御性兜底:无论发布器是否 defer Release(),函数返回时都从 recordPages 摘除本记录页面引用,
	// 避免发布器异常路径漏调 Release 导致 map 泄漏(与 recordingSession.Release 的 delete 幂等)。
	defer func() {
		s.recordPagesMu.Lock()
		delete(s.recordPages, rec.ID)
		s.recordPagesMu.Unlock()
	}()

	// 企业当前代理策略(固定或普通共享,按 organizations.proxy_dedicated)决定本次出口。
	// 共享模式按 (平台, 真实账号id) 优先复用健康绑定，失效时自动换绑；分配不到时
	// 按 require_proxy 设置决定降级直连还是明确失败。
	proxyURL, proxyID, routeErr := s.proxyRouteForAccount(rec.TenantID, rec.AccountID, spec.Code)
	if routeErr != nil {
		return routeErr
	}
	if proxyURL == "" && s.proxyRequiredForTenant(rec.TenantID) {
		return errors.New(errNoProxy)
	}
	s.log.Info("selfmedia publish start", zap.Int64("record", rec.ID),
		zap.String("platform", spec.Code), zap.Bool("with_proxy", proxyURL != ""),
		zap.String("table_mode", string(spec.TableMode)), zap.Int("table_count", tableCount))

	// 步骤进度实时写回 extra(前端轮询展示;真发界面另有 viewer 实时画面)。
	base := newPublishStepBase(acc.AccountName, spec.Name, title,
		checkpointSnapshotDigest, sohuChildIDHash, allowDisabled, onlineGlobalGrant)
	base.AllowManualIntervention = allowManualIntervention
	var stepMu sync.Mutex
	var submitLatch finalSubmitLatch
	persistStep := func(step, submitState string) error {
		if submitState == submitStateFinalStarted {
			s.setRecordViewerInteractive(rec.ID, false)
		}
		step = strings.TrimSpace(step)
		if step == "" {
			return errors.New("发布步骤不能为空")
		}
		if submitState != "" && submitState != submitStateFinalStarted &&
			submitState != submitStateFinalContinuation && submitState != submitStateFinalContinuationEnd {
			return fmt.Errorf("非法提交状态: %s", submitState)
		}
		stepMu.Lock()
		defer stepMu.Unlock()
		base.CurrentStep = step
		base.StepHistory = append(base.StepHistory, step)
		if len(base.StepHistory) > maxStepHistory {
			base.StepHistory = base.StepHistory[len(base.StepHistory)-maxStepHistory:]
		}
		if submitState == submitStateFinalStarted {
			base.SubmitState = submitState
		}
		snap := base
		snap.StepHistory = append([]string(nil), base.StepHistory...)
		// 数据库写入也在同一锁内串行：否则早先拍下的普通步骤快照可能
		// 晚于 final_submit_started 落库，反向覆盖掉不可逆检查点。
		if submitState == submitStateFinalStarted && rec.PlatformCode == taojianghuCode {
			return s.persistTaojianghuFinalCheckpointWithProxy(rec, snap, proxyID)
		}
		if submitState == submitStateFinalStarted {
			return s.writeExtraWithCheckpointWithProxy(rec.ID, snap, proxyID, rec.AttemptID)
		}
		return s.writeExtra(rec.ID, snap, rec.AttemptID)
	}
	opts := platform.PublishOpts{
		AllowManualIntervention: allowManualIntervention,
		PageRulesVersion:        rec.PageRulesVersion,
		AttemptID:               rec.AttemptID,
		// 「AI 生成声明」开关由企业客户发文时自选(存于 publish_records.declare_ai_generated),
		// 这里透传给平台 publisher;搜狐因创作声明必选,false 映射为「无需声明」。
		DeclareAIGenerated: rec.DeclareAIGenerated,
		OnStep: func(step, _ string) {
			if err := persistStep(step, ""); err != nil {
				s.log.Warn("selfmedia 写入发布步骤失败", zap.Int64("record", rec.ID), zap.Error(err))
			}
		},
		BeforeFinalSubmit: func(step, submitState string) error {
			switch submitState {
			case submitStateFinalStarted:
				return submitLatch.checkpoint(func() error {
					if err := s.checkOnlineRoute(rec.TenantID, &proxyID); err != nil {
						return err
					}
					return persistStep(step, submitState)
				})
			case submitStateFinalContinuation, submitStateFinalContinuationEnd:
				return submitLatch.continuation(step, submitState, func() error { return persistStep(step, submitState) })
			default:
				return fmt.Errorf("%w: 非法最终提交状态 %q", platform.ErrUnknown, submitState)
			}
		},
	}

	bindSohuChildFull := func(childHash, parentHash string) error {
		stepMu.Lock()
		defer stepMu.Unlock()
		if rec.PlatformCode != "sohu" || !sohuUsesChildBindingVersion(rec.PageRulesVersion) {
			return errors.New("搜狐运行时绑定版本无效")
		}
		if err := s.persistSohuRuntimeChildHash(*rec, childHash, parentHash); err != nil {
			return err
		}
		if rec.AccountSubjectHash == "" && parentHash != "" {
			rec.AccountSubjectHash = strings.TrimSpace(parentHash)
		}
		base.SohuChildIDHash = childHash
		return nil
	}
	bindSohuChild := func(childHash string) error {
		return bindSohuChildFull(childHash, "")
	}

	bindToutiaoSubject := func(subjectHash string) error {
		stepMu.Lock()
		defer stepMu.Unlock()
		if rec.PlatformCode != "toutiao" || !toutiaoUsesRuntimeSubjectBinding(rec.PageRulesVersion) {
			return errors.New("头条运行时绑定版本无效")
		}
		if err := s.persistToutiaoRuntimeSubject(*rec, subjectHash); err != nil {
			return err
		}
		base.ToutiaoSubjectHash = subjectHash
		return nil
	}

	bindBaijiaSubject := func(subjectHash string) error {
		stepMu.Lock()
		defer stepMu.Unlock()
		if rec.PlatformCode != "baijiahao" || !baijiahaoUsesStableSubjectBinding(rec.PageRulesVersion) {
			return errors.New("百家号运行时绑定版本无效")
		}
		if err := s.persistBaijiaRuntimeSubject(*rec, acc.CredentialVersion, subjectHash); err != nil {
			return err
		}
		if acc.PlatformSubjectHash == "" {
			acc.PlatformSubjectHash = subjectHash
			digest, err := publishEvidenceDigest(
				spec, acc, art, content, publicConfig, sensitiveConfig, rec.DeclareAIGenerated,
			)
			if err != nil {
				return err
			}
			base.CheckpointSnapshotDigest = digest
		}
		if rec.AccountSubjectHash == "" {
			rec.AccountSubjectHash = subjectHash
		}
		base.BaijiaSubjectHash = subjectHash
		return nil
	}

	// 注册 step-sink:engine=python 时 Python 经 HTTP callback 回流的步骤复用此闭包(=opts.OnStep),
	// 与 go 路径同一 base/stepMu/writeExtra,故最终 successExtra 自带完整 step_history。终态前
	// defer 注销 → 迟到回调经 OnRecordStep 找不到 sink 自然 no-op,绝不把「发布成功」覆写回某步骤。
	// Python 执行器通过 HTTP callback 回传最终检查点，不会直接调用 opts.BeforeFinalSubmit；
	// 必须复用同一个 latch，才能让后续成功门禁确认该检查点确已持久化。
	s.registerStepSink(rec.ID, rec.AttemptID, func(step, submitState string) error {
		if submitState == submitStateFinalStarted {
			return submitLatch.checkpoint(func() error { return persistStep(step, submitState) })
		}
		if submitState == submitStateFinalContinuation || submitState == submitStateFinalContinuationEnd {
			return submitLatch.continuation(step, submitState, func() error { return persistStep(step, submitState) })
		}
		return persistStep(step, submitState)
	}, bindSohuChild, bindToutiaoSubject, bindBaijiaSubject)
	s.setSohuFullSink(rec.ID, rec.AttemptID, bindSohuChildFull)
	defer s.unregisterStepSink(rec.ID, rec.AttemptID)

	// 全部19种线上发布模式统一走 Python 格式契约。旧 Go 发布器没有完整的
	// BodyWriteResult、三策略修复和保存重载证明，不能作为 Python 不健康时的静默
	// 回退路径；否则同一记录会因路由状态不同绕过格式门禁。
	if s.engineRouter == nil || s.pyClient == nil || !s.engineRouter.PythonHealthy() {
		return fmt.Errorf("%w: 平台 %s 需 Python 格式校验引擎，当前不可用，请稍后重试", platform.ErrPlatformDown, spec.Code)
	}
	callbackURL := s.publishCallbackURL()
	if callbackURL == "" {
		return fmt.Errorf("%w: Python 发布缺少最终提交检查点回调，已阻止真实发布", platform.ErrPlatformDown)
	}
	var pub platform.Publisher = &pyPublisher{
		cli: s.pyClient, code: spec.Code, name: spec.Name, proxyURL: proxyURL,
		recordID:        rec.ID, // = viewer_session_id,供 Python 注册发文 page 旁观
		callbackURL:     callbackURL,
		captchaSolveURL: s.captchaSolveURL(), // 空=未配回环 base,遇码回落人工
	}
	result, err := pub.Publish(ctx, pacc, art2, opts)
	if err != nil {
		return resolvePublishFailure(&submitLatch, err)
	}
	// A publisher may ignore cancellation and return a late success after the
	// outer hard watchdog has abandoned it. Cancellation is not proof that the
	// third party did nothing, so never let that late return rewrite the durable
	// conservative state to success.
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("%w: 发布执行器已取消，迟到结果不可用于确认成功", platform.ErrUnknown)
	}
	// 正式队列不存在 dry-run 分支。发布器只有先通过 BeforeFinalSubmit 将检查点
	// 持久化，才允许把成功结果写入数据库；否则即使它返回 success 也必须 fail closed，
	// 防止绕过单次提交锁并让后续恢复产生重复文章。
	if err := requireFinalSubmitCheckpoint(&submitLatch); err != nil {
		return err
	}
	if !validatedOnlinePublishSuccessReceipt(result) {
		return fmt.Errorf("%w: 未获得最终发布点击完成回执，禁止自动重试", platform.ErrUnknown)
	}
	formatProof, _ := validatedFormatEvidence(spec.Code, result.FormatValidation)
	stablePostID, canonicalArticleURL, _ := validatedPublishSuccessEvidence(spec.Code, result)

	stepMu.Lock()
	base.CurrentStep = "发布成功"
	base.SubmissionReceipt = strings.TrimSpace(result.SubmissionReceipt)
	if base.SubmissionReceipt == "post_submit_navigation" {
		base.NavigationTargetKind = strings.TrimSpace(result.NavigationTargetKind)
		base.NavigationPageSource = strings.TrimSpace(result.NavigationPageSource)
	}
	base.FormatValidation = formatProof
	base.PreSubmitDiagnostic = validatedPreSubmitDiagnostic(spec.Code, result.PreSubmitDiagnostic)
	// 审核中文章的登录态预览链(目前仅网易号):公开 published_url 审核通过前打不开,
	// 前端据此额外给一个「审核中预览」入口(账号登录的浏览器可立即查看)。
	base.PreviewURL = strings.TrimSpace(result.PreviewURL)
	successExtra := base
	stepMu.Unlock()
	extraJSON, _ := json.Marshal(successExtra)
	now := time.Now()
	upd := map[string]any{
		"status":       publish.StatusSuccess,
		"control_mode": "agent",
		"current_step": successExtra.CurrentStep,
		// Success evidence was already validated against the exact VARCHAR
		// bounds. Never truncate it: a shortened article URL is no longer the
		// evidence that was verified and must not be persisted as success.
		"published_url":    canonicalArticleURL,
		"platform_post_id": stablePostID,
		"error_code":       "",
		"error_message":    "",
		"extra":            extraJSON,
		"published_at":     now,
		"updated_at":       now,
	}
	if !result.PublishedAt.IsZero() {
		upd["published_at"] = result.PublishedAt
	}
	// WHERE status='running' 守卫:若 recoverStaleRunning 已把本条判超时改 failed,
	// 不把它复活成 success(避免「先按僵尸回收、晚到的发布器又翻回成功」的数据错乱)。
	res := s.db.Model(&publish.Record{}).
		Where("id = ? AND status = ? AND attempt_id = ?", rec.ID, publish.StatusRunning, rec.AttemptID).
		Updates(upd)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return fmt.Errorf("%w: 发布结果未能写入唯一终态", platform.ErrUnknown)
	}
	// 仅当本次确实把记录 running→success(RowsAffected==1)才把文章翻 published;
	// 若僵尸回收已抢先把本条改 failed(影响 0 行),绝不复活成「已发布」文章。
	// MarkPublished 是 approved→published 的幂等操作(多平台多次成功只首次生效),
	// 失败仅告警不阻断 —— 发文确已成功,文章状态滞后可由后续发布/对账兜底。
	if res.RowsAffected == 1 {
		if merr := s.articles.MarkPublished(rec.TenantID, rec.ArticleID); merr != nil {
			s.log.Warn("selfmedia 发布成功但文章状态翻 published 失败",
				zap.Int64("record_id", rec.ID), zap.Int64("article_id", rec.ArticleID), zap.Error(merr))
		}
		// 自媒体单平台发布成功 → 微信推送绑定关注者(仅真正 running→success 触发)。best-effort 异步。
		if s.wechat != nil {
			plat, ttl, tid := spec.Name, title, rec.TenantID
			go func() {
				defer func() {
					if r := recover(); r != nil {
						s.log.Error("selfmedia result notify panic recovered",
							zap.String("event", recoveredPanicEvent),
							zap.String("panic_type", recoveredPanicType(r)))
					}
				}()
				nctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				s.wechat.NotifySelfMediaResult(nctx, tid, plat, ttl, true, "/selfmedia")
			}()
		}
	}
	_ = s.accounts.MarkHealthForPublish(rec.TenantID, rec.AccountID, platformaccount.StatusHealthy, "发布成功")
	return nil
}

// newPublishStepBase carries the runtime Sohu child binding through every
// normal step and the durable final-submit checkpoint snapshot.
func newPublishStepBase(accountName, platformName, title, snapshotDigest,
	sohuChildIDHash string, acceptance, onlineGlobalGrant bool) recordExtra {
	return recordExtra{
		Kind: "selfmedia", AccountName: accountName, PlatformName: platformName,
		Acceptance: acceptance, SubmittedTitle: title,
		CheckpointSnapshotDigest: snapshotDigest, OnlineGlobalGrant: onlineGlobalGrant,
		SohuChildIDHash: sohuChildIDHash,
	}
}

// writeExtra 把 recordExtra 写回记录(步骤进度更新)。
func (s *Service) writeExtra(recordID int64, e recordExtra, attemptID ...string) error {
	b, err := json.Marshal(e)
	if err != nil {
		s.log.Warn("selfmedia writeExtra marshal failed", zap.Int64("record", recordID), zap.Error(err))
		return err
	}
	res := scopeOnlineAttempt(s.db.Model(&publish.Record{}).
		Where("id = ? AND status = ?", recordID, publish.StatusRunning), attemptID).Updates(map[string]any{
		"extra":      b,
		"updated_at": time.Now(),
	})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return fmt.Errorf("发布记录已不在 running 状态")
	}
	return nil
}

func (s *Service) writeExtraWithCheckpoint(recordID int64, e recordExtra, attemptID ...string) error {
	return s.writeExtraWithCheckpointWithProxy(recordID, e, 0, attemptID...)
}

func (s *Service) writeExtraWithCheckpointWithProxy(recordID int64, e recordExtra, lockedProxyID int64, attemptID ...string) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		// Read only enough identity to lock the current authorization inputs. The
		// authoritative record is locked again below before the checkpoint write.
		var rec publish.Record
		if err := checkpointIdentityQuery(tx, recordID, attemptID...).First(&rec).Error; err != nil {
			return fmt.Errorf("最终提交检查点未能唯一持久化: %w", err)
		}
		now := time.Now()
		if err := s.verifyFinalSubmitProxyTx(tx, rec.TenantID, lockedProxyID, now); err != nil {
			return err
		}
		if err := s.revalidateFinalSubmitAuthorizationTx(tx, rec, e.CheckpointSnapshotDigest, e.OnlineGlobalGrant, now); err != nil {
			return err
		}
		var locked publish.Record
		if err := scopeOnlineAttempt(tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND tenant_id = ? AND account_id = ? AND article_id = ? AND platform_code = ? AND declare_ai_generated = ? AND status = ? AND final_submit_started_at IS NULL",
				rec.ID, rec.TenantID, rec.AccountID, rec.ArticleID, rec.PlatformCode, rec.DeclareAIGenerated, publish.StatusRunning), attemptID).
			First(&locked).Error; err != nil {
			return fmt.Errorf("最终提交检查点未能唯一持久化: %w", err)
		}
		if locked.PlatformCode == "sohu" && sohuUsesChildBindingVersion(locked.PageRulesVersion) {
			var account platformaccount.Account
			if err := tx.Select("id, platform_subject_hash").Where("id = ?", locked.AccountID).First(&account).Error; err != nil ||
				!sohuCheckpointBindingMatches(locked, e, account.PlatformSubjectHash) {
				return errors.New("搜狐最终提交前账号绑定缺失或已变化")
			}
		}
		if locked.PlatformCode == "toutiao" && toutiaoUsesRuntimeSubjectBinding(locked.PageRulesVersion) {
			var account platformaccount.Account
			if err := tx.Select("id, platform_subject_hash").Where("id = ?", locked.AccountID).First(&account).Error; err != nil ||
				!toutiaoCheckpointBindingMatches(locked, e.ToutiaoSubjectHash, account.PlatformSubjectHash) {
				return errors.New("头条最终提交前账号绑定缺失或已变化")
			}
		}
		if locked.PlatformCode == "baijiahao" && baijiahaoUsesStableSubjectBinding(locked.PageRulesVersion) {
			var account platformaccount.Account
			if err := tx.Select("id, tenant_id, platform_code, platform_subject_hash").
				Where("id = ? AND tenant_id = ? AND platform_code = ?", locked.AccountID, locked.TenantID, "baijiahao").
				First(&account).Error; err != nil ||
				!baijiaCheckpointBindingMatches(locked, e.BaijiaSubjectHash, account.PlatformSubjectHash) {
				return errors.New("百家号最终提交前账号绑定缺失或已变化")
			}
		}
		if err := s.lockArticleAndRejectCompetingSubmit(tx, locked); err != nil {
			return err
		}
		if err := s.requireNoActivePlatformCircuitTx(tx, locked.PlatformCode, now); err != nil {
			return err
		}
		b, err := json.Marshal(e)
		if err != nil {
			return err
		}
		res := scopeOnlineAttempt(tx.Model(&publish.Record{}).
			Where("id = ? AND status = ? AND final_submit_started_at IS NULL", recordID, publish.StatusRunning), attemptID).
			Updates(map[string]any{"extra": b, "current_step": e.CurrentStep,
				"final_submit_started_at": now, "control_mode": "agent", "updated_at": now})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return fmt.Errorf("最终提交检查点未能唯一持久化")
		}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
}

func checkpointIdentityQuery(tx *gorm.DB, recordID int64, attemptID ...string) *gorm.DB {
	// Rollout admission at the final checkpoint depends on ExecutionChannel.
	// Omitting it silently turns every manual_open online record into a denial.
	return scopeOnlineAttempt(tx.Select("id, tenant_id, account_id, article_id, platform_code, execution_channel, declare_ai_generated, attempt_id").
		Where("id = ? AND status = ? AND final_submit_started_at IS NULL", recordID, publish.StatusRunning), attemptID)
}

// The variadic form preserves older direct test/desktop callers. Online workers
// always pass their claim attempt, including the empty value of an in-flight
// record claimed before this version was deployed.
func scopeOnlineAttempt(q *gorm.DB, attemptID []string) *gorm.DB {
	if len(attemptID) > 0 {
		return q.Where("attempt_id = ?", attemptID[0])
	}
	return q
}

// failRecord 把记录标失败 + 映射错误码;登录失效/封号顺带标账号健康度。
//
// 返回值 flipped:本次调用是否真把该记录 running→failed(RowsAffected==1)。
// 调用方(processOne)据此决定是否触发账号失败转投 —— 只有"本 worker 干净地拥有这次失败翻转"
// 才转投;记录已被用户删除、或已被看门狗硬超时抢先翻 failed(翻 0 行)时返回 false,绝不转投,
// 杜绝"用户已点停止却又自动转投""被放弃的 goroutine 醒来后再转投"两类重复发布。
func (s *Service) failRecord(recordID int64, cause error, attemptID ...string) (flipped bool) {
	if isTransportAmbiguousPlatformError(cause) {
		var rec publish.Record
		if err := scopeOnlineAttempt(s.db.Select("id, tenant_id, account_id, article_id, platform_code, status, extra, final_submit_started_at, attempt_id"), attemptID).
			First(&rec, recordID).Error; err != nil || rec.Status != publish.StatusRunning {
			return false
		}
		if err := s.markTransportAmbiguous(rec, time.Now()); err != nil {
			if s.log != nil {
				s.log.Error("persist ambiguous selfmedia transport state failed",
					zap.Int64("record", recordID), zap.Int64("account", rec.AccountID))
			}
		}
		return false
	}
	code := classifyErr(cause)
	originalCode := code
	_, validation := formatValidationOf(cause)
	msg := safeOnlineFailureMessage(code)
	var reason onlineDisabledError
	if errors.As(cause, &reason) {
		msg = reason.Error()
	}
	failedAt := time.Now()

	// 全部更新都带 WHERE status='running' 守卫:只把「正在发」的记录翻 failed。
	// 防御「runPublish 已写成功、随后 MarkHealth panic 被 recover 调到本函数」这类把成功记录冲成失败的数据错乱。
	var rec publish.Record
	status := publish.StatusFailed
	flipped = false
	updated := false
	circuitPlatform := ""
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := scopeOnlineAttempt(tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Select("id, tenant_id, account_id, platform_code, execution_channel, status, extra, final_submit_started_at, attempt_id"), attemptID).
			First(&rec, recordID).Error; err != nil {
			return err
		}
		if rec.Status != publish.StatusRunning {
			return nil
		}
		var ex recordExtra
		_ = json.Unmarshal(rec.Extra, &ex)
		failureStep := ex.CurrentStep
		step := "发布失败"
		submitStarted := rec.FinalSubmitStartedAt != nil || ex.SubmitState == submitStateFinalStarted
		// 执行器的旧版提交前校验也可能返回 content_rejected。没有本次最终提交
		// 检查点时不能声称平台已拒稿；保留人工处理级别的重试保护。
		if normalized := failureCodeForSubmitState(code, submitStarted); normalized != code {
			code = normalized
			msg = safeOnlineFailureMessage(code)
		}
		authoritativeRejection := code == "content_rejected" || code == "rate_limit" || code == "account_banned"
		if rec.ExecutionChannel == publish.ExecutionOnline {
			ex.Verification = nil
			if code == "unknown" || (submitStarted && !authoritativeRejection) {
				code = "submit_not_completed"
				msg = "未获得最终发布点击完成回执，禁止自动重试"
			}
		} else if submitStarted && !authoritativeRejection {
			status = publish.StatusUnknown
			step = "最终提交结果未知，请人工核验"
			code = "submit_result_unknown"
			msg = "最终提交已开始但结果无法确认，请登录平台人工核验，禁止自动重试"
		}
		if submitStarted && authoritativeRejection {
			step = "平台已明确拒绝，禁止自动重试"
		}
		ex.CurrentStep = step
		if rateLimitStep := applyRateLimitRecovery(&ex, code, failedAt); rateLimitStep != "" {
			ex.CurrentStep = rateLimitStep
		}
		ex.FailurePhase, ex.FailureFingerprint, ex.RetrySafety = deriveFailureDiagnostics(
			rec.PlatformCode, failureStep, code, submitStarted,
		)
		if validation = validatedFailureFormatEvidence(rec.PlatformCode, validation); validation != nil {
			ex.FormatValidation = validation
		}
		ex.PreSubmitDiagnostic = validatedFailurePreSubmitDiagnostic(rec.PlatformCode, preSubmitDiagnosticOf(cause))
		ex.PostSubmitDiagnostic = nil
		if len(attemptID) > 0 && attemptID[0] != "" && rec.AttemptID == attemptID[0] &&
			(rec.PlatformCode == "toutiao" || rec.PlatformCode == "bilibili" || rec.PlatformCode == "sohu") &&
			rec.ExecutionChannel == publish.ExecutionOnline &&
			rec.FinalSubmitStartedAt != nil && !authoritativeRejection {
			ex.PostSubmitDiagnostic = validatedPostSubmitDiagnostic(rec.PlatformCode, postSubmitDiagnosticOf(cause))
		}
		// Python 落盘的失败现场调试包路径(仅 pybrowser 引擎、且成功留存时非空)→ 落进 extra,供超管端点取用。
		if bundle := debugBundleOf(cause); bundle != "" {
			ex.DebugBundlePath = bundle
		}
		extraJSON, _ := json.Marshal(ex)
		updates := map[string]any{
			"status":        status,
			"error_code":    code,
			"error_message": msg,
			"extra":         extraJSON,
			"updated_at":    failedAt,
		}
		if rec.ExecutionChannel == publish.ExecutionOnline {
			updates["current_step"] = ex.CurrentStep
			updates["control_mode"] = "agent"
		}
		res := scopeOnlineAttempt(tx.Model(&publish.Record{}).
			Where("id = ? AND status = ?", recordID, publish.StatusRunning), attemptID).Updates(updates)
		if res.Error != nil {
			return res.Error
		}
		// 检查点后的失败即使保持 failed，也绝不能触发账号转投。
		updated = res.RowsAffected == 1
		flipped = updated && status == publish.StatusFailed && !submitStarted
		if flipped && ex.RetrySafety == retrySafetySafeBeforeSubmit && ex.FailureFingerprint != "" {
			// Persist the circuit sample independently from the mutable publish
			// row. Retrying or deleting that row must not erase an active
			// platform outage and resume batch consumption early.
			circuitPlatform = rec.PlatformCode
			if err := recordPlatformFailureEventTx(
				tx, rec.PlatformCode, ex.FailureFingerprint, failedAt,
			); err != nil {
				return err
			}
		}
		return nil
	})
	if circuitPlatform != "" {
		if err != nil {
			s.setPlatformCircuitFailureOverride(circuitPlatform)
		}
	}
	if err != nil {
		// If the checkpoint column could not be read, fail closed: leaving the
		// row running lets stale recovery classify it safely from durable state.
		return false
	}
	if updated {
		switch originalCode {
		case "login_required":
			_ = s.accounts.MarkHealthForPublish(rec.TenantID, rec.AccountID, platformaccount.StatusExpired, msg)
		case "account_banned":
			_ = s.accounts.MarkHealthForPublish(rec.TenantID, rec.AccountID, platformaccount.StatusBanned, msg)
		}
	}
	return flipped
}

func failureCodeForSubmitState(code string, submitStarted bool) string {
	if code == "content_rejected" && !submitStarted {
		return "pre_submit_validation_failed"
	}
	return code
}

// safeOnlineFailureMessage deliberately ignores cause.Error(). Browser,
// validation and transport errors may echo article text, cookies or response
// bodies. Detailed diagnostics belong in the schema-checked debug bundle.
func safeOnlineFailureMessage(code string) string {
	switch stableFailureCode(code) {
	case "online_publish_disabled":
		return ErrOnlinePublishNotAllowed.Error()
	case "cert_unverified":
		return "租户认证状态不允许发布"
	case "login_required":
		return "平台登录已失效，请重新登录"
	case "captcha":
		return "平台要求完成人机验证"
	case "rate_limit":
		return "平台触发频率限制"
	case "content_rejected":
		return "平台明确拒绝本次内容"
	case "pre_submit_validation_failed":
		return "发布前校验未通过，未取得平台拒稿证据"
	case "account_banned":
		return "平台账号已被限制"
	case "platform_down":
		return "平台发布页面暂时不可用"
	case "task_prepare_failed":
		return "发布任务准备失败，未点击发布"
	case "platform_circuit_open":
		return "平台故障保护暂停发文，未点击发布"
	case "duplicate":
		return "该文章已存在其他发布记录，系统已按去重策略拦截，未点击发布"
	case "format_repair_exhausted":
		return "正文写入未完成，未点击发布"
	case "unsupported":
		return "当前平台发布模式暂不支持"
	default:
		return "发布发生未识别错误，详细内容已隐藏"
	}
}

// applyRateLimitRecovery records a conservative display-only recovery time.
// Reaching this time never authorizes an automatic retry or a new record.
func applyRateLimitRecovery(ex *recordExtra, code string, failedAt time.Time) string {
	if ex == nil || code != "rate_limit" {
		return ""
	}
	recoverAt := failedAt.Add(30 * time.Minute)
	ex.RateLimitRecoverAt = &recoverAt
	step := "平台限流，请于 " + recoverAt.In(beijingZone).Format("01-02 15:04") + " 后人工处理"
	ex.CurrentStep = step
	return step
}

// deriveFailureDiagnostics 只接收稳定错误码和步骤名；不接收 cause.Error()，因此生成的
// extra 诊断字段不会意外携带文章正文、Cookie、令牌或账号凭据。
func deriveFailureDiagnostics(platformCode, currentStep, errorCode string, finalSubmitStarted bool) (phase, fingerprint, retrySafety string) {
	errorCode = stableFailureCode(errorCode)
	if finalSubmitStarted {
		phase = "result_verification"
		if errorCode == "content_rejected" || errorCode == "rate_limit" || errorCode == "account_banned" {
			retrySafety = retrySafetyManualActionRequired
		} else {
			errorCode = "submit_result_unknown"
			retrySafety = retrySafetyOutcomeUnknown
		}
	} else if errorCode == "format_repair_exhausted" {
		phase = "body_write"
		retrySafety = retrySafetySafeBeforeSubmit
	} else if errorCode == "submit_result_unknown" {
		phase = "result_verification"
		retrySafety = retrySafetyOutcomeUnknown
	} else {
		phase = inferFailurePhase(currentStep, errorCode)
		switch errorCode {
		case "platform_down", "task_prepare_failed":
			retrySafety = retrySafetySafeBeforeSubmit
		case "online_publish_disabled", "login_required", "captcha", "rate_limit", "content_rejected", "pre_submit_validation_failed", "account_banned", "cert_unverified", "unsupported", "platform_circuit_open", "duplicate":
			retrySafety = retrySafetyManualActionRequired
		default:
			// 未识别错误必须保守处理。即使数据库尚无最终提交检查点，也不能据此证明
			// 第三方平台没有收到动作。
			retrySafety = retrySafetyOutcomeUnknown
		}
	}
	platformCode = strings.ToLower(strings.TrimSpace(platformCode))
	if platformCode == "" {
		platformCode = "unknown_platform"
	}
	fingerprint = platformCode + ":" + phase + ":" + errorCode + ":" + failureControlCategory(currentStep, errorCode)
	return phase, fingerprint, retrySafety
}

// stableFailureCode ensures fingerprints are made only from server-owned
// enumerations. Desktop clients and third-party responses are untrusted.
func stableFailureCode(code string) string {
	code = strings.ToLower(strings.TrimSpace(code))
	switch code {
	case "online_publish_disabled", "cert_unverified", "login_required", "captcha", "rate_limit", "content_rejected", "pre_submit_validation_failed",
		"account_banned", "platform_down", "platform_circuit_open", "duplicate", "format_repair_exhausted", "unsupported",
		"task_prepare_failed", "submit_result_unknown", "unknown",
		"desktop_publish_failed", "desktop_guard_install_failed", "desktop_unexpected_tab",
		"desktop_baseline_not_ready", "manual_submit_target_missing",
		"manual_submit_target_unreadable", "manual_submit_target_changed",
		"desktop_storage_baseline_failed", "desktop_account_validation_failed",
		"desktop_pre_submit_validation_failed", "desktop_draft_save_failed":
		return code
	default:
		return "unknown"
	}
}

// failureControlCategory maps a human-readable step to a stable control class.
// Never include the raw step in a fingerprint: it may contain article text,
// token-bearing URLs or a third-party response.
func failureControlCategory(step, errorCode string) string {
	value := strings.ToLower(strings.TrimSpace(step + " " + errorCode))
	switch {
	case strings.Contains(value, "正文"), strings.Contains(value, "编辑器"), strings.Contains(value, "editor"),
		strings.Contains(value, "prosemirror"), strings.Contains(value, "tinymce"), strings.Contains(value, "ckeditor"),
		strings.Contains(value, "draft.js"), strings.Contains(value, "contenteditable"), strings.Contains(value, "iframe"):
		return "body_editor"
	case strings.Contains(value, "标题"), strings.Contains(value, "title"):
		return "title_control"
	case strings.Contains(value, "封面"), strings.Contains(value, "图片"), strings.Contains(value, "image"), strings.Contains(value, "upload"):
		return "media_control"
	case strings.Contains(value, "标签"), strings.Contains(value, "话题"), strings.Contains(value, "tag"):
		return "tag_control"
	case strings.Contains(value, "声明"), strings.Contains(value, "declare"):
		return "declaration_control"
	case strings.Contains(value, "提交"), strings.Contains(value, "发布"), strings.Contains(value, "submit"):
		return "submit_control"
	case strings.Contains(value, "登录"), strings.Contains(value, "cookie"), strings.Contains(value, "captcha"), strings.Contains(value, "验证码"):
		return "authentication"
	default:
		return "generic_control"
	}
}

func inferFailurePhase(currentStep, errorCode string) string {
	switch errorCode {
	case "platform_circuit_open", "duplicate":
		return "pre_submit"
	case "cert_unverified", "content_rejected", "unsupported":
		return "validation"
	case "login_required", "captcha", "account_banned":
		return "authentication"
	case "rate_limit":
		return "rate_limit"
	}

	step := strings.ToLower(strings.TrimSpace(currentStep))
	switch {
	case strings.Contains(step, "标题"), strings.Contains(step, "title"):
		return "title"
	case strings.Contains(step, "正文"), strings.Contains(step, "编辑器"), strings.Contains(step, "content"), strings.Contains(step, "editor"):
		return "body"
	case strings.Contains(step, "封面"), strings.Contains(step, "图片"), strings.Contains(step, "cover"), strings.Contains(step, "image"):
		return "media"
	case strings.Contains(step, "声明"), strings.Contains(step, "declaration"):
		return "declaration"
	case strings.Contains(step, "提交"), strings.Contains(step, "发布"), strings.Contains(step, "submit"), strings.Contains(step, "publish"):
		// 没有持久化检查点时只能标记“提交前准备”，不能据步骤文案推断最终提交已开始。
		return "pre_submit"
	default:
		return "navigation"
	}
}

// classifyErr 把 publisher 内部错误归类成稳定错误码(写 publish_records.error_code)。
func classifyErr(err error) string {
	if _, validation := formatValidationOf(err); validation != nil {
		return "format_repair_exhausted"
	}
	switch {
	case err == nil:
		return ""
	case errors.Is(err, ErrOnlinePublishNotAllowed):
		return "online_publish_disabled"
	case errors.Is(err, tenant.ErrCertUnverified):
		return "cert_unverified"
	case errors.Is(err, platform.ErrLoginRequired):
		return "login_required"
	case errors.Is(err, platform.ErrCaptcha):
		return "captcha"
	case errors.Is(err, platform.ErrRateLimit):
		return "rate_limit"
	case errors.Is(err, platform.ErrContentRejected):
		return "content_rejected"
	case errors.Is(err, platform.ErrAccountBanned):
		return "account_banned"
	case errors.Is(err, platform.ErrPlatformDown):
		return "platform_down"
	case errors.Is(err, errFinalSubmitCircuitOpen):
		return "platform_circuit_open"
	case errors.Is(err, errCompetingSubmit):
		return "duplicate"
	case errors.Is(err, errFormatRepairExhausted):
		return "format_repair_exhausted"
	case errors.Is(err, platform.ErrUnsupported):
		return "unsupported"
	default:
		return "unknown"
	}
}

// formatValidationOf extracts the structure-only executor diagnostic from the
// internal error marker and removes that marker from the user-facing message.
// A malformed or semantically inconsistent payload is ignored fail-closed.
func formatValidationOf(err error) (string, *formatValidation) {
	if err == nil {
		return "", nil
	}
	var typed *executorFormatEvidenceError
	if errors.As(err, &typed) && typed.validation != nil {
		dto := typed.validation
		proof := validatedFailureFormatEvidenceForAnyPlatform(&formatValidation{
			Strategy: dto.Strategy, Capability: dto.Capability,
			FailureStage:      dto.FailureStage,
			ExpectedStructure: dto.ExpectedStructure,
			ActualStructure:   dto.ActualStructure,
			TextCoverage:      dto.TextCoverage,
			FormatPreserved:   dto.FormatPreserved,
			DraftReloaded:     dto.DraftReloaded,
			Reason:            dto.Reason,
		})
		clean, _ := pybrowserinfra.DecodeFormatValidationMarker(err.Error())
		return clean, proof
	}
	clean, dto := pybrowserinfra.DecodeFormatValidationMarker(err.Error())
	if dto == nil {
		return err.Error(), nil
	}
	if (dto.Reason != "format_repair_exhausted" && dto.Reason != "body_readback_failed") || dto.FormatPreserved {
		return clean, nil
	}
	return clean, validatedFailureFormatEvidenceForAnyPlatform(&formatValidation{
		Strategy:          dto.Strategy,
		Capability:        dto.Capability,
		FailureStage:      dto.FailureStage,
		ExpectedStructure: dto.ExpectedStructure,
		ActualStructure:   dto.ActualStructure,
		TextCoverage:      dto.TextCoverage,
		FormatPreserved:   dto.FormatPreserved,
		DraftReloaded:     dto.DraftReloaded,
		Reason:            dto.Reason,
	})
}

// ─────────────────────────── 实时观看用的页面包装 ───────────────────────────

// recordingProvider 包装基础 BrowserProvider,在发布器取页面时把 *rod.Page 注册给 viewer,
// 释放时移除。这样无需改任何 publisher 即可实时观看发文画面。
type recordingProvider struct {
	base      platform.BrowserProvider
	onPage    func(*rod.Page)
	onRelease func()
}

func (r *recordingProvider) Available() bool { return r.base.Available() }

func (r *recordingProvider) NewPageForAccount(accountID int64, proxyURL string) (platform.PageSession, error) {
	sess, err := r.base.NewPageForAccount(accountID, proxyURL)
	if err != nil {
		return nil, err
	}
	if r.onPage != nil {
		r.onPage(sess.Page())
	}
	return &recordingSession{PageSession: sess, onRelease: r.onRelease}, nil
}

type recordingSession struct {
	platform.PageSession
	once      sync.Once
	onRelease func()
}

func (s *recordingSession) Release() {
	s.once.Do(func() {
		if s.onRelease != nil {
			s.onRelease()
		}
	})
	s.PageSession.Release()
}

// ─────────────────────────── 转换 helpers ───────────────────────────

// articleContent 取发文用正文:优先 markdown 源(ContentMD),回落渲染态 Content。
// 发布器内部会把 markdown 渲染成各平台编辑器需要的格式,故喂 markdown 源最稳。
func articleContent(a *article.Article) string {
	if s := strings.TrimSpace(a.ContentMD); s != "" {
		return a.ContentMD
	}
	return a.Content
}

// keywordsOf 解析文章关键词(json 数组 → []string),失败返回 nil。
func keywordsOf(a *article.Article) []string {
	if len(a.Keywords) == 0 {
		return nil
	}
	var ks []string
	_ = json.Unmarshal(a.Keywords, &ks)
	return ks
}

// extractImageURLs 包级封装,便于 service 调用与统一来源。
// 用 ExtractImageRefs(含 /uploads 相对路径):「正文有图」判定与 localizeArticleImages
// 的图源口径必须一致,否则相对路径插图的文章会被 spec.Validate 误判成无图。
func extractImageURLs(content string) []string {
	return browserkit.ExtractImageRefs(content)
}

// hasUnresolvedInlinePlaceholder 判断文章是否仍含尚未被图片任务替换的 inline://N。
// dry-run 和一次性真实验收都必须在打开第三方编辑器前拦截，避免把占位符当成有效图片。
func hasUnresolvedInlinePlaceholder(contents ...string) bool {
	for _, content := range contents {
		if strings.Contains(content, "inline://") {
			return true
		}
	}
	return false
}

// toPlatformAccount platformaccount.Account(+解密 bundle)→ platform.Account。
func toPlatformAccount(acc *platformaccount.Account, bundle *platform.CookieBundle) *platform.Account {
	pa := &platform.Account{
		ID:                  acc.ID,
		TenantID:            acc.TenantID,
		PlatformCode:        acc.PlatformCode,
		AccountName:         acc.AccountName,
		LoginName:           acc.LoginName,
		PlatformSubjectHash: acc.PlatformSubjectHash,
		ExtraConfig:         parseExtraConfig(acc.ExtraConfig),
	}
	if bundle != nil {
		pa.Cookies = *bundle
	}
	return pa
}

// parseExtraConfig 把账号 extra_config(json 对象)解析成 map[string]string(平台特有参数)。
func parseExtraConfig(raw json.RawMessage) map[string]string {
	return DecodeAccountConfig(raw)
}
