package nginx

import (
	"strings"
	"testing"
)

func TestRenderCustomerDomainsSite(t *testing.T) {
	out := RenderCustomerDomainsSite(SiteParams{
		BackendAddr: "127.0.0.1:8300",
		CertDir:     "/www/wwwroot/geo-node/certs",
		DomainsConf: "/www/wwwroot/geo-node/geo-customer-domains.conf",
		AcmeWebroot: "/www/wwwroot/geo-node/acme",
		Var:         "node",
	})
	if strings.Contains(out, "{{") || strings.Contains(out, "}}") {
		t.Errorf("模板占位未全部替换:\n%s", out)
	}
	for _, want := range []string{
		"proxy_pass http://127.0.0.1:8300;",
		"include /www/wwwroot/geo-node/geo-customer-domains.conf;",
		"/www/wwwroot/geo-node/certs/$sni_c/fullchain.pem",
		"root /www/wwwroot/geo-node/acme;",
		"$geo_node_cust_cert",
		"proxy_set_header Host $host;",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("渲染结果缺少 %q", want)
		}
	}
}

func TestRenderTrimsTrailingSlash(t *testing.T) {
	out := RenderCustomerDomainsSite(SiteParams{
		BackendAddr: "127.0.0.1:8200",
		CertDir:     "/certs/", // 带尾斜杠
		DomainsConf: "/x/conf",
		AcmeWebroot: "/acme/",
		Var:         "center",
	})
	if strings.Contains(out, "/certs//") || strings.Contains(out, "/acme//") {
		t.Errorf("尾斜杠未规整,出现双斜杠:\n%s", out)
	}
}

func TestSanitizeVar(t *testing.T) {
	cases := map[string]string{"node": "node", "geo-node": "geo_node", "": "cust", "a.b": "a_b"}
	for in, want := range cases {
		if got := sanitizeVar(in); got != want {
			t.Errorf("sanitizeVar(%q)=%q want %q", in, got, want)
		}
	}
}

func TestDomainsListPlaceholder(t *testing.T) {
	if !strings.Contains(DomainsListPlaceholder(), noCustomerPlaceholder) {
		t.Error("占位清单应含 noCustomerPlaceholder")
	}
}
