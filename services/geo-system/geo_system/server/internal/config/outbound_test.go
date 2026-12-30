package config

import "testing"

func TestOutboundDevelopmentAllowlistOnlyInDebugMode(t *testing.T) {
	releaseCfg := Default()
	releaseCfg.Server.Mode = "release"
	releaseCfg.Server.OutboundDevAllowedHosts = []string{"127.0.0.1"}
	if err := releaseCfg.normalize(); err != nil {
		t.Fatal(err)
	}
	if len(releaseCfg.Server.OutboundDevAllowedHosts) != 0 {
		t.Fatalf("release 模式必须忽略开发白名单: %v", releaseCfg.Server.OutboundDevAllowedHosts)
	}

	debugCfg := Default()
	debugCfg.Server.Mode = "debug"
	debugCfg.Server.OutboundDevAllowedHosts = []string{" 127.0.0.1 ", " web-group.local "}
	if err := debugCfg.normalize(); err != nil {
		t.Fatal(err)
	}
	if got := debugCfg.Server.OutboundDevAllowedHosts; len(got) != 2 || got[0] != "127.0.0.1" || got[1] != "web-group.local" {
		t.Fatalf("debug 模式应保留并清理开发白名单: %v", got)
	}
}
