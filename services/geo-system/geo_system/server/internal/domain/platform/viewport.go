package platform

import (
	"time"

	"github.com/go-rod/rod"
)

// 交互式登录页面的"登录友好"视口尺寸。
//
// 背景:infra/browser 的指纹池里有 {2560,1440} 这种 2K 视口,由 hash(accountID) 稳定派生。
// 命中它的账号在登录 viewer(CDP screencast,按 MaxWidth=1280 压缩成图回传)里看到的是一张
// 被缩到一半的页面 —— 扫码二维码、验证码输入框小到没法操作。
//
// 1280 宽正好等于 viewer 的 screencast MaxWidth:页面以 1280 布局、1:1 回传,二维码/输入框清晰。
// 高度给 800(常见笔记本逻辑分辨率),登录表单纵向留足空间。
const (
	LoginViewportWidth  = 1280
	LoginViewportHeight = 800
)

// CapLoginViewport 把"人来操作"的交互式登录页面视口收窄到登录友好尺寸。
//
// 只用于登录 viewer 这类人脸面对的页面;自动发文/探测的页面保留指纹原始视口
// (反检测需要视口多样性,且无人观看,2K 视口无碍)。
//
// 与指纹其它维度(UA / WebGL / platform / plugins …)不冲突:OverrideJS 从不伪造
// window.screen 尺寸,故 innerWidth(1280) < screen.width 是任何窗口化浏览器的正常状态。
//
// 用 rod.Try 兜底:页面处于"导航黑洞挂起"态时 SetViewport 也可能阻塞,失败不致命
// (退回指纹原始视口,登录仍可进行),与 infra/browser NewPage 的"单次 CDP 调用带超时盒"同款防线。
func CapLoginViewport(page *rod.Page) {
	if page == nil {
		return
	}
	_ = rod.Try(func() {
		page.Timeout(10*time.Second).MustSetViewport(LoginViewportWidth, LoginViewportHeight, 1, false)
	})
}
