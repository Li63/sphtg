package prober

import (
	"context"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
)

// Engine 是「单次询问执行器」的动作级 seam:把 scheduler 对 *browser.Manager 的直接依赖
// 收口成最小接口。go 实现转发现有 RuleProber(rod 驱动),python 实现转发 geo-pybrowser
// HTTP 服务。两者对 scheduler 完全等价、可热切换。
//
// 为何是动作级而非 platform.BrowserProvider 那样的页面级 seam:页面级 seam 必须回吐
// *rod.Page 供 Go 规则引擎逐步驱动,而 Python 在自己进程里跑完整套选择器/时序——它无法
// 回吐一个 Go 能操作的 rod.Page。能被 go 与 python 同时实现的最小公约数,是「给我 AskInput、
// 还我 AskResult」这一完整动作。
type Engine interface {
	Code() string
	Ask(ctx context.Context, in AskInput) (AskResult, error)
	CheckHealth(ctx context.Context, account *platform.Account, proxyURL string) (platform.HealthReport, error)
}
