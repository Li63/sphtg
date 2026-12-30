package sohu

import (
	"testing"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
)

// TestTargetSubAccount 锁定"发文取目标子账号名"的来源优先级与回落(纯单元,无浏览器):
// Extra 优先 → 回落解析 LocalStorage["currentAccount"].name/nickName → 都没有则空(随机)。
// 这是生产关键:交互式登录通用抓的 localStorage.currentAccount 能直接喂出绑定子账号名,捕获侧零改。
func TestTargetSubAccount(t *testing.T) {
	cases := []struct {
		name string
		acc  *platform.Account
		want string
	}{
		{"nil 账号", nil, ""},
		{"Extra 显式绑定优先", &platform.Account{Cookies: platform.CookieBundle{
			Extra:        map[string]string{subAccountExtraKey: "财源广进客满满"},
			LocalStorage: map[string]string{"currentAccount": `{"name":"阿水啊多多"}`},
		}}, "财源广进客满满"},
		{"回落 localStorage.currentAccount.name", &platform.Account{Cookies: platform.CookieBundle{
			LocalStorage: map[string]string{"currentAccount": `{"id":122724384,"avatar":"//q9.itc.cn/x.png","name":"阿水啊多多"}`},
		}}, "阿水啊多多"},
		{"nickName 兜底", &platform.Account{Cookies: platform.CookieBundle{
			LocalStorage: map[string]string{"currentAccount": `{"nickName":"测试号"}`},
		}}, "测试号"},
		{"Extra 空白被忽略,走回落", &platform.Account{Cookies: platform.CookieBundle{
			Extra:        map[string]string{subAccountExtraKey: "   "},
			LocalStorage: map[string]string{"currentAccount": `{"name":"阿水啊多多"}`},
		}}, "阿水啊多多"},
		{"currentAccount 坏 JSON → 空(随机)", &platform.Account{Cookies: platform.CookieBundle{
			LocalStorage: map[string]string{"currentAccount": "not-json"},
		}}, ""},
		{"个人号/无任何来源 → 空", &platform.Account{Cookies: platform.CookieBundle{}}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := targetSubAccount(c.acc); got != c.want {
				t.Fatalf("targetSubAccount = %q, want %q", got, c.want)
			}
		})
	}
}
