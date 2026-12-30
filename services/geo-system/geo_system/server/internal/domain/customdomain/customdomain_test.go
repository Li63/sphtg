package customdomain

import (
	"runtime"
	"strings"
	"testing"

	"github.com/yuanxujie/geo-system/internal/infra/nginx"
)

// TestMarkerMatchesRenderedSite 是本特性的关键不变量:WriteSite 写完站点后用 `nginx -T` 找 Marker(var)
// 确认站点真被加载,失败则回滚。若 Marker 与模板实际产出的 map 变量名不一致,provision 会永远"未加载"
// 而误回滚 —— 故必须锁死两者一致。
func TestMarkerMatchesRenderedSite(t *testing.T) {
	for _, v := range []string{"center", "node", "weird var!", ""} {
		site := nginx.RenderCustomerDomainsSite(nginx.SiteParams{
			BackendAddr: "127.0.0.1:8200",
			CertDir:     "/www/wwwroot/geo/certs",
			DomainsConf: "/www/wwwroot/geo/geo-customer-domains.conf",
			AcmeWebroot: "/www/wwwroot/java_node_ssl",
			Var:         v,
		})
		m := Marker(v)
		if !strings.Contains(site, m) {
			t.Errorf("Var=%q: 渲染站点不含 Marker %q —— WriteSite 的 nginx -T 校验会永远失败并回滚", v, m)
		}
	}
}

// TestRunPreflightWindowsSafe 开发环境(Windows)体检只返回不可用占位,不触碰系统命令。
func TestRunPreflightWindowsSafe(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("仅 Windows 校验占位分支")
	}
	pf := RunPreflight(PreflightInput{VarName: "center"})
	if pf.AllReady {
		t.Error("Windows 下不应 AllReady")
	}
	if len(pf.Checks) == 0 {
		t.Error("应返回至少一条 platform 占位检测")
	}
}
