package install

import (
	"testing"

	"github.com/yuanxujie/geo-system/internal/config"
	"github.com/yuanxujie/geo-system/internal/domain/node"
)

func TestApplyCustomDomainDefaultsPaths(t *testing.T) {
	// 中心形态:沿用既有约定路径。
	c := config.Default()
	applyCustomDomainDefaults(c)
	if c.Site.CustomCertsDir != centerCustomCertsDir {
		t.Errorf("center certs dir = %q want %q", c.Site.CustomCertsDir, centerCustomCertsDir)
	}
	if c.Site.CustomDomainsConf != centerCustomDomainsConf {
		t.Errorf("center domains conf = %q want %q", c.Site.CustomDomainsConf, centerCustomDomainsConf)
	}

	// 节点形态(用 config 显式 node,不依赖编译期 compiledMode):走 geo-node 目录。
	n := config.Default()
	n.Node.Mode = "node"
	applyCustomDomainDefaults(n)
	if n.Site.CustomCertsDir != node.NodeCustomCertsDir {
		t.Errorf("node certs dir = %q want %q", n.Site.CustomCertsDir, node.NodeCustomCertsDir)
	}
	if n.Site.CustomDomainsConf != node.NodeCustomDomainsConf {
		t.Errorf("node domains conf = %q want %q", n.Site.CustomDomainsConf, node.NodeCustomDomainsConf)
	}

	// nginx 命令两形态都应非空(具体是否带 sudo 取决于运行 OS/权限,这里只校验非空)。
	if c.Site.NginxTestCmd == "" || c.Site.NginxReloadCmd == "" {
		t.Error("nginx 命令不应为空")
	}
}

func TestLocalBackend(t *testing.T) {
	cases := []struct {
		addr   string
		isNode bool
		want   string
	}{
		{":8300", true, "127.0.0.1:8300"},
		{"0.0.0.0:8200", false, "127.0.0.1:8200"},
		{"", true, "127.0.0.1:8300"},
		{"", false, "127.0.0.1:8200"},
		{"127.0.0.1:9000", false, "127.0.0.1:9000"},
		{" :8400 ", true, "127.0.0.1:8400"},
	}
	for _, c := range cases {
		if got := localBackend(c.addr, c.isNode); got != c.want {
			t.Errorf("localBackend(%q,%v)=%q want %q", c.addr, c.isNode, got, c.want)
		}
	}
}
