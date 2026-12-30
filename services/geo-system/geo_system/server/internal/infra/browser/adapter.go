package browser

import (
	"errors"
	"sync"
	"time"

	"github.com/go-rod/rod"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
)

// providerAdapter 把 *Manager 适配成 platform.BrowserProvider,供自媒体发布器(platform.Publisher)
// 通过 Deps.Browser 取按账号隔离的浏览器页面。
//
// 解耦说明:platform 包只定义 BrowserProvider/PageSession 接口(仅依赖 go-rod 叶子库),
// 不反向 import 本包;由本包(infra/browser)单向 import platform 实现适配,无循环依赖。
type providerAdapter struct {
	mgr *Manager
}

// NewProvider 返回一个把 Manager 暴露成 platform.BrowserProvider 的适配器。
func NewProvider(mgr *Manager) platform.BrowserProvider {
	return &providerAdapter{mgr: mgr}
}

func (a *providerAdapter) Available() bool {
	return a.mgr != nil && a.mgr.Available()
}

// NewPageForAccount 取一个按 accountID 隔离(稳定指纹 + 独立 cookie jar)的页面。
// proxyURL 为空表示不走代理。调用方用完必须 Release。
//
// 自愈:若建 tab 超时(ErrBrowserUnresponsive,共享 chromium 被前一个卡死 worker 毒化),丢弃该
// 浏览器、重建全新 chromium 后**重试一次**。这是「一个平台卡死 → 看门狗强杀 → 共享浏览器被毒化 →
// 后续每个发布建 tab 各挂 8min」级联堵队列的根因自愈:第一个撞上毒化浏览器的发布即触发重建,自己也
// 能在新浏览器上成功(无牺牲),无需等任何看门狗。
func (a *providerAdapter) NewPageForAccount(accountID int64, proxyURL string) (platform.PageSession, error) {
	sess, err := a.newPageOnce(accountID, proxyURL)
	if err != nil && errors.Is(err, ErrBrowserUnresponsive) {
		a.mgr.RecreateBrowser(proxyURL)
		sess, err = a.newPageOnce(accountID, proxyURL)
	}
	return sess, err
}

func (a *providerAdapter) newPageOnce(accountID int64, proxyURL string) (platform.PageSession, error) {
	ictx, err := a.mgr.IsolatedContextForWithProxy(accountID, proxyURL)
	if err != nil {
		return nil, err
	}
	page, err := ictx.NewPage()
	if err != nil {
		return nil, err
	}
	return &pageSession{page: page, mgr: a.mgr, accountID: accountID, proxyURL: proxyURL}, nil
}

type pageSession struct {
	page      *rod.Page
	mgr       *Manager
	accountID int64
	proxyURL  string
	once      sync.Once
}

func (p *pageSession) Page() *rod.Page { return p.page }

// Release 关页面释放 chromium tab。once 保证多次 Release 安全(发布器 defer + 异常路径可能重复调)。
func (p *pageSession) Release() {
	p.once.Do(func() {
		if err := ClosePageBounded(p.page, 5*time.Second); err != nil && p.mgr != nil {
			_ = p.mgr.DiscardAccountContext(p.accountID, p.proxyURL)
		}
	})
}

func (a *providerAdapter) DiscardAccountContext(accountID int64, proxyURL string) error {
	if a == nil || a.mgr == nil {
		return nil
	}
	return a.mgr.DiscardAccountContext(accountID, proxyURL)
}

func (a *providerAdapter) DiscardAllAccountContexts(accountID int64) error {
	if a == nil || a.mgr == nil {
		return nil
	}
	return a.mgr.DiscardAllAccountContexts(accountID)
}
