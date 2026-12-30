// Package mock 是一个不依赖浏览器的虚拟平台适配器,用于:
//   - Phase 2 期间测试 publish 全链路(账号 → 发布 → 链接)
//   - 集成测试/单测里替代真实平台
//
// 行为:
//   - Login: 不实际访问任何外部,直接返回一个伪 CookieBundle
//   - CheckHealth: 永远 healthy
//   - Publish: 返回一个伪 URL = https://mock.geo.local/p/<timestamp>
//   - FetchStats: 返回一组随机数字
//
// 注册 code = "mock"。
package mock

import (
	"context"
	"fmt"
	"math/rand"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
)

const Code = "mock"

func init() {
	platform.Register(Code, func(_ platform.Deps) (platform.Publisher, error) {
		return &Publisher{}, nil
	})
}

// Publisher mock 实现。
type Publisher struct{}

func (p *Publisher) Code() string { return Code }
func (p *Publisher) Name() string { return "Mock 测试平台" }

func (p *Publisher) Login(_ context.Context, _ *platform.Account, _ platform.LoginOpts) (platform.CookieBundle, error) {
	return platform.CookieBundle{
		Domain: "mock.geo.local",
		Cookies: []platform.Cookie{
			{Name: "session", Value: "mock-session-token", Domain: "mock.geo.local", Path: "/"},
		},
		ExpiresAt: time.Now().Add(30 * 24 * time.Hour),
	}, nil
}

func (p *Publisher) CheckHealth(_ context.Context, _ *platform.Account) (platform.HealthReport, error) {
	return platform.HealthReport{
		OK:        true,
		Status:    "healthy",
		Note:      "mock 适配器永远健康",
		QuotaLeft: -1,
	}, nil
}

func (p *Publisher) Publish(ctx context.Context, _ *platform.Account, article *platform.Article, _ platform.PublishOpts) (platform.PublishResult, error) {
	// 模拟 1~2s 的发布耗时,让前端能看到 pending → success 的状态切换
	select {
	case <-ctx.Done():
		return platform.PublishResult{}, ctx.Err()
	case <-time.After(time.Duration(800+rand.Intn(800)) * time.Millisecond):
	}
	now := time.Now()
	return platform.PublishResult{
		URL:            fmt.Sprintf("https://mock.geo.local/p/%d/%d", article.ID, now.Unix()),
		PlatformPostID: fmt.Sprintf("mock-%d-%d", article.ID, now.UnixNano()%1000000),
		PublishedAt:    now,
	}, nil
}

func (p *Publisher) FetchStats(_ context.Context, _ *platform.Account, _ string) (platform.PostStats, error) {
	return platform.PostStats{
		Views:    int64(100 + rand.Intn(900)),
		Likes:    int64(rand.Intn(50)),
		Comments: int64(rand.Intn(20)),
		Shares:   int64(rand.Intn(10)),
		UpdateAt: time.Now(),
	}, nil
}
