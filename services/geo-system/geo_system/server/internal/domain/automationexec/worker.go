// worker.go 渠道发布意图后台 worker。
//
// Run 只负责「文章批准后原子写意图」;真正的渠道副作用(媒体广场 Place / 自媒体 Dispatch /
// 自定义站点 Dispatch)全部在这里异步执行:
//   - 不再占用生成 context(旧版在 8 分钟父超时里同步等配图最长 30 分钟,等图中被取消=永久漏投);
//   - 建记录前的瞬时失败(DB 抖动/超时)按退避重试,不再只记一行日志就永久漏发;
//   - 明确的终态语义:done(已派发)/ skipped(按产品规则不发,原因留痕)/ failed(重试耗尽)。
//
// 并发:worker 单 goroutine 顺序消费 + 认领租约(ClaimDueIntents 推 next_retry_at),
// 多实例部署下同一意图只会被一方租到;媒体 rotate 游标因此回到单写者,不再竞争。
package automationexec

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"go.uber.org/zap"

	"github.com/yuanxujie/geo-system/internal/domain/automation"
	"github.com/yuanxujie/geo-system/internal/domain/customsite"
	"github.com/yuanxujie/geo-system/internal/domain/meiti"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
	"github.com/yuanxujie/geo-system/internal/domain/selfmedia"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
)

const (
	// intentTickInterval worker 扫描间隔。
	intentTickInterval = 30 * time.Second
	// intentClaimBatch 每 tick 认领的意图数上限。
	intentClaimBatch = 10
	// intentLease 认领租约:处理中把 next_retry_at 推后这么久,崩溃后租约到期自动回池。
	intentLease = 5 * time.Minute
	// intentTickBudget 单 tick 的处理预算(小于租约,保证处理中的行不会被并发重租)。
	intentTickBudget = 4 * time.Minute
	// maxIntentAttempts 重试(计尝试)上限,超过标 failed。等待配图类回推不计尝试。
	maxIntentAttempts = 8
	// zombieRunMaxAge running 状态运行记录的收尸阈值(生成上限 30min + 派发余量,给足)。
	zombieRunMaxAge = 2 * time.Hour
)

// intentBackoff 第 attempts 次失败后的重试间隔(1m/5m/15m/30m/1h/2h/4h/8h)。
func intentBackoff(attempts int) time.Duration {
	steps := []time.Duration{
		time.Minute, 5 * time.Minute, 15 * time.Minute, 30 * time.Minute,
		time.Hour, 2 * time.Hour, 4 * time.Hour, 8 * time.Hour,
	}
	if attempts < 0 {
		attempts = 0
	}
	if attempts >= len(steps) {
		return steps[len(steps)-1]
	}
	return steps[attempts]
}

// Start 启动发布意图后台 worker(app 启动时调用一次,与其它对账 loop 同 house style)。
func (s *Service) Start() {
	if s.intentStop != nil {
		return // 幂等:已启动
	}
	s.intentStop = make(chan struct{})
	stop := s.intentStop
	go func() {
		defer func() {
			if r := recover(); r != nil {
				// 常驻循环最外层 panic 隔离:worker 死了不能掀翻多租户进程。
				s.log.Error("automationexec: intent worker goroutine panicked (worker stopped)", zap.Any("panic", r))
			}
		}()
		t := time.NewTicker(intentTickInterval)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				s.tickIntents()
			}
		}
	}()
	s.log.Info("automationexec: publish intent worker started")
}

// Stop 停止发布意图 worker(幂等;未启动时 no-op)。
func (s *Service) Stop() {
	if s.intentStop != nil {
		close(s.intentStop)
		s.intentStop = nil
	}
}

// tickIntents 单轮:收尸僵尸 run + 认领一批到期意图顺序执行。每 tick 独立 recover,
// 单轮 panic 不终止 worker。
func (s *Service) tickIntents() {
	defer func() {
		if r := recover(); r != nil {
			s.log.Error("automationexec: intent tick panicked (recovered)", zap.Any("panic", r))
		}
	}()
	if n := s.autos.SweepZombieRuns(zombieRunMaxAge); n > 0 {
		s.log.Warn("automationexec: swept zombie runs", zap.Int64("count", n))
	}
	claimed, err := s.autos.ClaimDueIntents(intentClaimBatch, intentLease)
	if err != nil {
		s.log.Warn("automationexec: claim publish intents failed", zap.Error(err))
		return
	}
	if len(claimed) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), intentTickBudget)
	defer cancel()
	for _, in := range claimed {
		if ctx.Err() != nil {
			return // 预算用尽:剩余意图等租约到期自动回池
		}
		s.processIntent(ctx, in)
	}
}

// processIntent 按渠道分发处理一条意图(各自终结/回推)。
func (s *Service) processIntent(ctx context.Context, in automation.PublishIntent) {
	switch in.Channel {
	case automation.ChannelMediaSquare:
		s.processMediaSquareIntent(ctx, in)
	case automation.ChannelSelfmedia:
		s.processSelfmediaIntent(in)
	case automation.ChannelCustomSites:
		s.processCustomSitesIntent(in)
	default:
		s.settleIntent(in, automation.IntentFailed, "未知渠道:"+in.Channel, 0, false)
	}
}

// settleIntent SettleIntent 的带日志包装(终结/回推失败只影响可观测性,不 panic)。
func (s *Service) settleIntent(in automation.PublishIntent, status, msg string, retryAfter time.Duration, countAttempt bool) {
	if err := s.autos.SettleIntent(in.ID, status, msg, retryAfter, countAttempt); err != nil {
		s.log.Warn("automationexec: settle intent failed",
			zap.Int64("intent_id", in.ID), zap.String("to_status", status), zap.Error(err))
	}
}

// retryOrFail 可重试错误的统一收敛:未达尝试上限按退避回推,达上限标 failed。
func (s *Service) retryOrFail(in automation.PublishIntent, err error) {
	if in.Attempts+1 >= maxIntentAttempts {
		s.settleIntent(in, automation.IntentFailed,
			fmt.Sprintf("重试 %d 次仍失败:%v", in.Attempts+1, err), 0, false)
		return
	}
	s.settleIntent(in, automation.IntentPending, err.Error(), intentBackoff(in.Attempts), true)
}

// processMediaSquareIntent 媒体广场投放:计费且对外不可撤回,配图就绪门禁最严 ——
// 仍在生成 → 回推 2min 等(不计尝试);超时/插图失败残留占位符 → 按企业「未就绪强发」开关,
// 默认跳过绝不发半成品(宁可漏投也不发坏稿扣钱,原语义保留,但现在 skipped 有留痕可查)。
func (s *Service) processMediaSquareIntent(ctx context.Context, in automation.PublishIntent) {
	if s.mediaSquare == nil {
		s.settleIntent(in, automation.IntentSkipped, "媒体广场服务未装配", 0, false)
		return
	}
	var cfg meiti.AutomationExtra
	if err := json.Unmarshal(in.Payload, &cfg); err != nil || !cfg.Enabled {
		s.settleIntent(in, automation.IntentSkipped, "渠道配置无效或未启用", 0, false)
		return
	}
	art, err := s.articles.Get(in.TenantID, in.ArticleID)
	if err != nil || art == nil {
		s.settleIntent(in, automation.IntentFailed, "文章不存在或已删除", 0, false)
		return
	}
	// 配图就绪门禁(非阻塞轮询)。
	if s.imageJob != nil {
		ready, _, rerr := s.imageJob.ArticleImagesReady(ctx, in.TenantID, in.ArticleID)
		switch {
		case rerr != nil || !ready:
			if time.Since(in.CreatedAt) > mediaImageWaitCap {
				s.settleIntent(in, automation.IntentSkipped, "配图超时未就绪,按约不发半成品(已扣费投放不可撤回)", 0, false)
				return
			}
			s.settleIntent(in, automation.IntentPending, "等待配图生成", 2*time.Minute, false)
			return
		case s.articleHasUnresolvedInline(in.TenantID, in.ArticleID) && !s.autoPublishWhenUnready(in.TenantID):
			s.settleIntent(in, automation.IntentSkipped, "正文存在未生成的插图占位符,按约不发半成品", 0, false)
			return
		}
	}
	resourceIDs := append([]int64(nil), cfg.ResourceIDs...)
	if len(resourceIDs) == 0 && cfg.Filter != nil {
		resourceIDs = s.resolveMediaSquareByFilter(cfg)
	}
	if len(resourceIDs) == 0 {
		s.settleIntent(in, automation.IntentSkipped, "未解析到可投放的媒体资源", 0, false)
		return
	}
	// rotate 游标:worker 单写者(意图租约保证),读改写不再有旧版并发 Run 的竞争窗口。
	cursor := 0
	if tpl, terr := s.autos.Get(in.TenantID, in.TemplateID); terr == nil && tpl != nil {
		cursor = tpl.MediaRotateCursor
	}
	resourceIDs, newCursor := pickMediaResources(resourceIDs, cfg.Strategy, cfg.PickCount, cursor)
	if strings.TrimSpace(cfg.Strategy) == "rotate" && newCursor != cursor {
		if err := s.autos.SetMediaRotateCursor(in.TenantID, in.TemplateID, newCursor); err != nil {
			s.log.Warn("automationexec: advance media rotate cursor failed",
				zap.Int64("template_id", in.TemplateID), zap.Error(err))
		}
	}
	modelID := cfg.ModelID
	if !meiti.IsSupportedModel(modelID) {
		modelID = meiti.ModelNews
	}
	res, perr := s.mediaSquare.Place(ctx, meiti.PlaceOrderInput{
		TenantID:    in.TenantID,
		ArticleID:   in.ArticleID,
		ProviderID:  cfg.ProviderID,
		UserID:      art.CreatedBy,
		ModelID:     modelID,
		ResourceIDs: resourceIDs,
		PriceType:   cfg.PriceType,
		Remark:      fmt.Sprintf("由自动任务模板 #%d 自动创建", in.TemplateID),
		// 模板已经过超管审核,产物投放豁免逐条审核:Place 内部立即调外部 API 下单。
		AutoApprove: true,
	})
	switch {
	case perr == nil:
		s.settleIntent(in, automation.IntentDone,
			fmt.Sprintf("created=%d skipped=%d", len(res.Created), len(res.Skipped)), 0, false)
	case errors.Is(perr, tenant.ErrCertUnverified):
		// 未认证企业:文章照常生成,自动对外投放被认证守卫拦下(预期稳定态,不重试)。
		s.settleIntent(in, automation.IntentSkipped, "企业未认证,自动投放已拦截(文章已生成)", 0, false)
	default:
		s.retryOrFail(in, perr)
	}
}

// processSelfmediaIntent 自媒体派发:只建 pending 发布记录(免审免费),实际浏览器发文由
// selfmedia 对账循环执行(其配图门禁会等图齐再发),故这里无需等配图。
func (s *Service) processSelfmediaIntent(in automation.PublishIntent) {
	if s.selfmedia == nil {
		s.settleIntent(in, automation.IntentSkipped, "自媒体服务未装配", 0, false)
		return
	}
	var cfg selfmedia.ChannelConfig
	if err := json.Unmarshal(in.Payload, &cfg); err != nil || !cfg.Active() {
		s.settleIntent(in, automation.IntentSkipped, "渠道配置无效或未启用", 0, false)
		return
	}
	channel, valid := selfmediaExecutionChannel(cfg.ExecutionChannel)
	if !valid {
		s.settleIntent(in, automation.IntentSkipped, "自媒体执行通道无效:"+strings.TrimSpace(cfg.ExecutionChannel), 0, false)
		return
	}
	art, err := s.articles.Get(in.TenantID, in.ArticleID)
	if err != nil || art == nil {
		s.settleIntent(in, automation.IntentFailed, "文章不存在或已删除", 0, false)
		return
	}
	// SkipContentCheck 语义与旧版一致:仅当模板开了异步补图(封面/插图)时跳过派发期内容校验,
	// 交给 runPublish 用最终内容权威复核。模板已删除时按 false(严格校验)处理。
	skipCheck := false
	if tpl, terr := s.autos.Get(in.TenantID, in.TemplateID); terr == nil && tpl != nil {
		skipCheck = tpl.AutoCover == 1 || tpl.AutoInlineImages == 1
	}
	res, derr := s.selfmedia.Dispatch(selfmedia.DispatchInput{
		TenantID:           in.TenantID,
		UserID:             art.CreatedBy,
		ArticleID:          in.ArticleID,
		AccountIDs:         cfg.AccountIDs,
		DeclareAIGenerated: cfg.DeclareAIGenerated,
		SkipContentCheck:   skipCheck,
		ExecutionChannel:   channel,
	})
	switch {
	case derr == nil:
		if len(res.Created) == 0 {
			s.settleIntent(in, automation.IntentSkipped, selfmediaSkipReason(res.Skipped), 0, false)
			return
		}
		s.settleIntent(in, automation.IntentDone,
			fmt.Sprintf("created=%d skipped=%d", len(res.Created), len(res.Skipped)), 0, false)
	case errors.Is(derr, selfmedia.ErrOnlinePublishNotAllowed):
		s.settleIntent(in, automation.IntentSkipped, derr.Error(), 0, false)
	case errors.Is(derr, selfmedia.ErrFeatureDisabled):
		s.settleIntent(in, automation.IntentSkipped, "企业未开通自媒体发文,跳过自动发布(文章已生成)", 0, false)
	case errors.Is(derr, tenant.ErrCertUnverified):
		s.settleIntent(in, automation.IntentSkipped, "企业未认证,自动发布已拦截(文章已生成)", 0, false)
	default:
		s.retryOrFail(in, derr)
	}
}

func selfmediaExecutionChannel(raw string) (string, bool) {
	channel := strings.TrimSpace(raw)
	if channel == "" {
		return publish.ExecutionOnline, true
	}
	return channel, channel == publish.ExecutionOnline || channel == publish.ExecutionDesktop
}

func selfmediaSkipReason(skipped []selfmedia.DispatchSkip) string {
	if len(skipped) == 0 {
		return "未创建发布记录，且没有账号跳过明细"
	}
	parts := make([]string, 0, len(skipped))
	for _, item := range skipped {
		name := strings.TrimSpace(item.AccountName)
		if name == "" {
			name = fmt.Sprintf("账号 #%d", item.AccountID)
		}
		parts = append(parts, name+":"+strings.Join(item.Reasons, "、"))
	}
	return "全部账号跳过：" + strings.Join(parts, "；")
}

// processCustomSitesIntent 自定义站点派发:只建 pending 发布记录,实际 HTTP 直发由
// customsite 对账循环执行(重试退避给了补图时间窗)。
func (s *Service) processCustomSitesIntent(in automation.PublishIntent) {
	if s.customsite == nil {
		s.settleIntent(in, automation.IntentSkipped, "自定义站点服务未装配", 0, false)
		return
	}
	var cfg customsite.ChannelConfig
	if err := json.Unmarshal(in.Payload, &cfg); err != nil || !cfg.Active() {
		s.settleIntent(in, automation.IntentSkipped, "渠道配置无效或未启用", 0, false)
		return
	}
	art, err := s.articles.Get(in.TenantID, in.ArticleID)
	if err != nil || art == nil {
		s.settleIntent(in, automation.IntentFailed, "文章不存在或已删除", 0, false)
		return
	}
	res, derr := s.customsite.Dispatch(customsite.DispatchInput{
		TenantID:  in.TenantID,
		UserID:    art.CreatedBy,
		ArticleID: in.ArticleID,
		SiteIDs:   cfg.SiteIDs,
	})
	switch {
	case derr == nil:
		s.settleIntent(in, automation.IntentDone,
			fmt.Sprintf("created=%d skipped=%d", len(res.Created), len(res.Skipped)), 0, false)
	case errors.Is(derr, customsite.ErrFeatureDisabled):
		s.settleIntent(in, automation.IntentSkipped, "企业未开通自定义站点,跳过自动发布(文章已生成)", 0, false)
	case errors.Is(derr, tenant.ErrCertUnverified):
		s.settleIntent(in, automation.IntentSkipped, "企业未认证,自动发布已拦截(文章已生成)", 0, false)
	default:
		s.retryOrFail(in, derr)
	}
}
