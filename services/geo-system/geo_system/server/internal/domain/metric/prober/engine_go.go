package prober

import (
	"context"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/infra/browser"
)

// goEngine 用现有 Prober + *browser.Manager 实现 Engine。
// Ask/CheckHealth 原样转调旧方法 —— 行为与改造前逐字节一致(零行为变更的护栏)。
type goEngine struct {
	p   Prober
	mgr *browser.Manager
}

// NewGoEngine 包装现有 Prober(来自 Factory.Get)+ 共享 *browser.Manager。
func NewGoEngine(p Prober, mgr *browser.Manager) Engine { return &goEngine{p: p, mgr: mgr} }

func (e *goEngine) Code() string { return e.p.Code() }

func (e *goEngine) Ask(ctx context.Context, in AskInput) (AskResult, error) {
	return e.p.Ask(ctx, e.mgr, in) // 旧调用,原封不动
}

func (e *goEngine) CheckHealth(ctx context.Context, account *platform.Account, proxyURL string) (platform.HealthReport, error) {
	return e.p.CheckHealth(ctx, e.mgr, account, proxyURL)
}
