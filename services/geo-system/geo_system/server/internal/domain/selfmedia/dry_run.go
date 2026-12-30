package selfmedia

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/article"
	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/infra/pybrowser"
)

// DryRunInput 描述一次账号真站填表验收。Dry-run 只允许
// 在平台规则中显式开启 SafeDryRun 的平台，
// 并在服务端强制 dry_run=true；不创建 publish_record，也不改变文章状态。
type DryRunInput struct {
	TenantID           int64
	UserID             int64
	AccountID          int64
	ArticleID          int64
	DeclareAIGenerated bool
	Inspect            bool
}

// DryRunResult 只返回可安全展示的验收摘要，不含 Cookie、Storage、代理或账号发布参数。
type DryRunResult struct {
	PlatformCode     string            `json:"platform_code"`
	PlatformName     string            `json:"platform_name"`
	AccountID        int64             `json:"account_id"`
	ArticleID        int64             `json:"article_id"`
	InspectionID     string            `json:"inspection_id,omitempty"`
	Steps            []string          `json:"steps"`
	Validated        bool              `json:"validated"`
	FormatValidation *formatValidation `json:"format_validation"`
}

// DryRunAccountPublish 使用已保存账号和文章完成一次真站填表验收。
// 此方法不会经过正式发布队列，因此待验收平台可保持 Enabled=false；但仍要求 CanLogin、
// 企业认证、账号配置和文章规则全部通过，并且执行器必须明确支持 dry_run。
func (s *Service) DryRunAccountPublish(ctx context.Context, in DryRunInput) (*DryRunResult, error) {
	if in.TenantID <= 0 || in.AccountID <= 0 || in.ArticleID <= 0 {
		return nil, errors.New("tenant_id、account_id、article_id 必须为正数")
	}
	if in.Inspect && os.Getenv("GEO_LOCAL_DOUYIN_INSPECTION") != "1" {
		return nil, errors.New("本地发布前查看模式未开启")
	}
	if err := s.requireOnline(in.TenantID); err != nil {
		return nil, err
	}
	leaseCtx, finishLease, err := s.acquireAccountBrowserLeaseControlled(ctx, in.TenantID, in.AccountID, "发布 dry-run")
	if err != nil {
		return nil, err
	}
	preserveLease := false
	leaseTransferred := false
	defer func() {
		if !leaseTransferred {
			finishLease(preserveLease)
		}
	}()
	ctx = leaseCtx
	if err := s.tenants.EnsureCertVerified(in.TenantID); err != nil {
		return nil, err
	}

	acc, bundle, err := s.accounts.GetWithCookiesForPublish(in.TenantID, in.AccountID)
	if err != nil {
		return nil, fmt.Errorf("账号不可用: %w", err)
	}
	spec, ok := Get(acc.PlatformCode)
	if !ok || !spec.CanLogin() {
		return nil, fmt.Errorf("%w: %s", ErrPlatformDisabled, acc.PlatformCode)
	}
	if !spec.SafeDryRun {
		return nil, fmt.Errorf("%w: 平台 %s 未接入安全 dry-run", platform.ErrUnsupported, spec.Code)
	}
	if in.Inspect && (!isDouyinPlatform(spec.Code) || in.UserID <= 0) {
		return nil, errors.New("发布前查看只支持本地抖音账号和已登录企业用户")
	}
	in.DeclareAIGenerated = acceptanceDeclareAIGenerated(spec.Code, in.DeclareAIGenerated)
	if s.pyClient == nil || s.engineRouter == nil || !s.engineRouter.PythonHealthy() {
		return nil, fmt.Errorf("%w: Python 浏览器引擎当前不可用", platform.ErrPlatformDown)
	}

	publicConfig, sensitiveConfig, err := s.accountPublishConfig(acc)
	if err != nil {
		return nil, err
	}
	publishConfig := mergeAccountPublishConfig(publicConfig, sensitiveConfig)
	if reasons := spec.ValidateAccountConfig(publishConfig); len(reasons) > 0 {
		return nil, fmt.Errorf("%w: %s", platform.ErrContentRejected, strings.Join(reasons, ";"))
	}

	art, err := s.articles.Get(in.TenantID, in.ArticleID)
	if err != nil {
		return nil, fmt.Errorf("文章不可用: %w", err)
	}
	if art.Status != article.StatusApproved && art.Status != article.StatusPublished {
		return nil, fmt.Errorf("%w: 文章必须为已审核或已发布状态", platform.ErrContentRejected)
	}
	title := strings.TrimSpace(art.Title)
	content := articleContent(art)
	if hasUnresolvedInlinePlaceholder(content, art.ContentMD) {
		return nil, fmt.Errorf("%w: 正文配图仍在生成或生成失败，请更换配图已完成的文章", platform.ErrContentRejected)
	}
	cover := strings.TrimSpace(art.CoverURL)
	if reasons := spec.ValidateForAccount(title, content, cover, len(extractImageURLs(content)) > 0, publishConfig); len(reasons) > 0 {
		return nil, fmt.Errorf("%w: %s", platform.ErrContentRejected, strings.Join(reasons, ";"))
	}
	content, _ = prepareTablesForPlatform(content, spec.TableMode)
	snapshotDigest, err := publishEvidenceDigest(
		spec, acc, art, content, publicConfig, sensitiveConfig, in.DeclareAIGenerated,
	)
	if err != nil {
		return nil, fmt.Errorf("%w: 无法生成安全 dry-run 快照", platform.ErrPlatformDown)
	}

	localized, err := s.localizeArticleImages(ctx, in.AccountID, content, cover)
	if err != nil {
		return nil, fmt.Errorf("图片本地化失败: %w", err)
	}
	defer localized.cleanup()

	proxyURL, routeErr := s.proxyURLForAccount(in.TenantID, in.AccountID, spec.Code)
	if routeErr != nil {
		return nil, routeErr
	}
	if proxyURL == "" && s.proxyRequiredForTenant(in.TenantID) {
		return nil, errors.New(errNoProxy)
	}
	pacc := toPlatformAccount(acc, bundle)
	pacc.ExtraConfig = publicConfig
	pacc.SensitiveConfig = sensitiveConfig
	particle := &platform.Article{
		ID:             art.ID,
		Title:          title,
		Content:        content,
		Summary:        strings.TrimSpace(art.Summary),
		CoverURL:       cover,
		Keywords:       keywordsOf(art),
		CoverLocalPath: localized.CoverLocalPath,
		InlineImages:   localized.Inline,
	}
	inspectionID := ""
	if in.Inspect {
		inspectionID, err = newDryRunInspectionID()
		if err != nil {
			return nil, fmt.Errorf("创建发布前查看会话失败: %w", err)
		}
	}

	result, err := s.pyClient.Publish(ctx, pybrowser.PublishRequestDTO{
		PlatformCode: spec.Code,
		ProxyURL:     proxyURL,
		Account:      toAccountDTO(pacc),
		Article:      toArticleDTO(particle),
		Opts: pybrowser.PublishOptsDTO{
			DryRun:             true,
			InspectionID:       inspectionID,
			ViewerSessionID:    inspectionID,
			DeclareAIGenerated: in.DeclareAIGenerated,
			CaptchaSolveURL:    s.captchaSolveURL(),
		},
	})
	if err != nil {
		if apiErr, ok := pybrowser.AsAPIError(err); ok && apiErr.TransportAmbiguous {
			preserveLease = true
		}
		return nil, mapPlatformErr(err)
	}
	if result.InspectionID != inspectionID {
		preserveLease = inspectionID != "" || result.InspectionID != ""
		return nil, fmt.Errorf("%w: 发布前查看会话标识不一致", platform.ErrUnknown)
	}
	remoteInspectionOpen := inspectionID != ""
	defer func() {
		if !remoteInspectionOpen || leaseTransferred {
			return
		}
		closeCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		closed, closeErr := s.pyClient.CloseDryRunInspection(closeCtx, inspectionID)
		if closeErr != nil || !closed {
			preserveLease = true
		}
	}()
	if strings.TrimSpace(result.PlatformPostID) != "dry-run" {
		return nil, fmt.Errorf("%w: 执行器未返回 dry-run 成功标记", platform.ErrUnknown)
	}
	var platformEvidence *platform.PublishFormatValidation
	if validation := result.FormatValidation; validation != nil {
		platformEvidence = &platform.PublishFormatValidation{
			Strategy: validation.Strategy, Capability: validation.Capability,
			ExpectedStructure: validation.ExpectedStructure,
			ActualStructure:   validation.ActualStructure,
			TextCoverage:      validation.TextCoverage, FormatPreserved: validation.FormatPreserved,
			DraftReloaded: validation.DraftReloaded, Reason: validation.Reason,
		}
	}
	formatProof, formatErr := validatedDryRunFormatEvidence(spec.Code, platformEvidence)
	if formatErr != nil {
		return nil, fmt.Errorf("%w: dry-run %s", platform.ErrPlatformDown, formatErr)
	}
	// A dry-run proves the body write action and publish control were reached.
	// It does not claim that the editor retained the submitted format.
	_ = s.accounts.MarkHealthForPublish(
		in.TenantID,
		in.AccountID,
		"healthy",
		probeSuccessNotePrefix+"表单写入完成，发布按钮可用；正文未回读",
	)
	// A manually requested dry-run remains useful as a validation result, but it
	// must never arm the rollout gate unless it is the exact configured probe
	// tenant/account/article. This also makes a config change during an in-flight
	// run fail closed: the completed run no longer matches the current target.
	probeTarget := safeProbeTarget{
		TenantID: in.TenantID, AccountID: in.AccountID, ArticleID: in.ArticleID,
		DeclareAI: in.DeclareAIGenerated, SnapshotDigest: snapshotDigest,
	}
	if configuredTarget, ok := s.safeProbeTargets()[spec.Code]; ok && safeProbeTargetMatches(probeTarget, configuredTarget) {
		if err := s.recordSafeProbeOutcome(spec.Code, probeTarget, "passed", ""); err != nil {
			return nil, fmt.Errorf("%w: safe dry-run 已通过但健康门禁状态持久化失败", platform.ErrPlatformDown)
		}
	}
	if in.Inspect {
		if err := s.registerDryRunInspection(inspectionID, in.TenantID, in.UserID, finishLease); err != nil {
			return nil, err
		}
		leaseTransferred = true
	}
	return &DryRunResult{
		PlatformCode: spec.Code,
		PlatformName: spec.Name,
		AccountID:    in.AccountID,
		ArticleID:    in.ArticleID,
		InspectionID: inspectionID,
		Steps: []string{
			"账号与发布参数校验通过",
			"文章规则校验通过",
			"真站表单填充完成",
			"最终发布按钮可用",
			"未点击发布按钮",
		},
		Validated:        true,
		FormatValidation: formatProof,
	}, nil
}
