package metric

import (
	"context"
	"time"

	"go.uber.org/zap"

	"github.com/yuanxujie/geo-system/internal/domain/browserengine"
	"github.com/yuanxujie/geo-system/internal/domain/metric/prober"
)

// maybeShadow 影子双跑(本轮仅日志版,不建表/不计费/不落 query)。
//
// 主路径(go 或 python)成功落库后调用:若 metric_shadow 开关开且 python 子进程健康,异步用
// 「相反引擎」对同一 query 再跑一次,只把命中/排名/文本长度的差异写进日志,供灰度对账。
// 影子失败仅 Debug 日志,绝不影响主任务。
func (s *Scheduler) maybeShadow(t *Task, q *Query, goProber prober.Prober, primaryEngine string, in prober.AskInput, primary prober.AskResult) {
	if s.engineRouter == nil || s.pyClient == nil {
		return
	}
	if !s.engineRouter.ShadowEnabled() || !s.pyClient.Healthy() {
		return
	}
	go s.shadowCompare(t, q, goProber, primaryEngine, in, primary)
}

// shadowCompare 用相反引擎跑一遍并比对(独立短 ctx + 不写截图,避免污染主截图/主流程)。
func (s *Scheduler) shadowCompare(t *Task, q *Query, goProber prober.Prober, primaryEngine string, in prober.AskInput, primary prober.AskResult) {
	defer func() {
		if r := recover(); r != nil {
			s.log.Warn("metric shadow compare panic", zap.Int64("query", q.ID), zap.Any("panic", r))
		}
	}()

	sctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()

	// 影子入参:不写主截图、不抓 debug 快照、不触发回调。
	shIn := in
	shIn.ScreenshotPath = ""
	shIn.ScreenshotDir = ""
	shIn.Debug = false
	shIn.OnSnapshot = nil

	// 主走 python → 影子走 go;主走 go → 影子走 python。
	shadowEngine := oppositeMetricEngine(primaryEngine)
	primaryIsPy := primaryEngine == browserengine.EnginePython
	var shadow prober.Engine
	if shadowEngine == browserengine.EngineGo {
		shadow = prober.NewGoEngine(goProber, s.browser)
	} else {
		shadow = prober.NewPyEngine(s.pyClient, goProber, t.EvalKind, s.log)
	}

	shRes, shErr := shadow.Ask(sctx, shIn)
	delta := primary.MentionedBrand != shRes.MentionedBrand ||
		primary.MentionRank != shRes.MentionRank ||
		shErr != nil

	s.log.Info("metric shadow compare",
		zap.Int64("query", q.ID),
		zap.String("platform", q.PlatformCode),
		zap.Bool("primary_python", primaryIsPy),
		zap.Bool("delta", delta),
		zap.Bool("primary_mentioned", primary.MentionedBrand),
		zap.Bool("shadow_mentioned", shRes.MentionedBrand),
		zap.Int("primary_rank", primary.MentionRank),
		zap.Int("shadow_rank", shRes.MentionRank),
		zap.Int("primary_len", len(primary.ResponseText)),
		zap.Int("shadow_len", len(shRes.ResponseText)),
		zap.String("shadow_error_class", metricErrorClass(shErr)),
	)
}

func oppositeMetricEngine(primary string) string {
	if primary == browserengine.EnginePython {
		return browserengine.EngineGo
	}
	return browserengine.EnginePython
}
