package desktoplogin

import "github.com/yuanxujie/geo-system/internal/domain/systemsettings"

const (
	SettingsCategory          = "desktop_login"
	KeyPlatformAllowedOrigins = "platform_allowed_origins"
	KeyMinimumClientVersion   = "minimum_client_version"
	DefaultMinimumClient      = "0.2.101"
)

// BuiltinPlatformAllowedOrigins returns the first-party login and authenticated
// API origins that the session-local, allowlisted loopback proxy may reach with
// the platform origin. Keep this list narrow: the desktop proxy matches
// subdomains, so a broad https://taobao.com entry would allow unrelated Taobao
// traffic as well.
func BuiltinPlatformAllowedOrigins(kind, code string) []string {
	if kind == KindSelfMedia && code == "tonghuashun" {
		return []string{"https://upass.10jqka.com.cn"}
	}
	if kind != KindSelfMedia || code != "taojianghu" {
		return nil
	}
	return []string{
		"https://login.taobao.com",
		"https://passport.taobao.com",
		// The PC forum's MTop library calls h5api.m.taobao.com, while the
		// login page uses main.m.taobao.com for its first-party cookie bridge.
		// The proxy treats this host as a suffix boundary, covering those two
		// exact mobile Taobao service subdomains without allowing taobao.com.
		"https://m.taobao.com",
	}
}

// Settings only exposes protocol-safety configuration. Desktop login is
// available to every active enterprise tenant by default; platform/account
// discovery is driven by the same server APIs used by the enterprise portal.
// Legacy enabled/allowlist/compatibility database rows are deliberately ignored.
func Settings() []systemsettings.Spec {
	return []systemsettings.Spec{
		{Category: SettingsCategory, Key: KeyPlatformAllowedOrigins, Label: "桌面登录平台允许域", Type: "string", Default: "{}",
			Description: `JSON 映射，键为 "selfmedia:平台码" 或 "metric:平台码"，值为额外 HTTPS origin 数组；用于平台登录跳转域`},
		{Category: SettingsCategory, Key: KeyMinimumClientVersion, Label: "桌面端最低版本", Type: "string", Default: DefaultMinimumClient,
			Description: "低于该版本的客户端不再允许创建登录会话"},
	}
}
