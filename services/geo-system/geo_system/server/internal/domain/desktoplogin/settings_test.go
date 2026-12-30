package desktoplogin

import "testing"

func TestSettingsDoNotExposeDesktopEnableControls(t *testing.T) {
	for _, spec := range Settings() {
		switch spec.Key {
		case "enabled", "tenant_allowlist", "platform_compatibility":
			t.Fatalf("legacy desktop enable control %q must not be registered", spec.Key)
		}
	}
}

func TestTonghuashunBuiltinOriginsOnlyAllowSelfMediaSSO(t *testing.T) {
	got := BuiltinPlatformAllowedOrigins(KindSelfMedia, "tonghuashun")
	if len(got) != 1 || got[0] != "https://upass.10jqka.com.cn" || len(BuiltinPlatformAllowedOrigins(KindMetric, "tonghuashun")) != 0 {
		t.Fatalf("unexpected 同花顺 origins: %v", got)
	}
}

func TestTaojianghuBuiltinOriginsKeepSSOAndMTopOnCloudEgress(t *testing.T) {
	got := BuiltinPlatformAllowedOrigins(KindSelfMedia, "taojianghu")
	want := map[string]bool{
		"https://login.taobao.com":    false,
		"https://passport.taobao.com": false,
		"https://m.taobao.com":        false,
	}
	for _, origin := range got {
		if _, ok := want[origin]; ok {
			want[origin] = true
		}
		if origin == "https://taobao.com" {
			t.Fatal("taojianghu must not tunnel every taobao.com subdomain")
		}
	}
	for origin, found := range want {
		if !found {
			t.Fatalf("missing taojianghu desktop origin %q: %v", origin, got)
		}
	}
	if other := BuiltinPlatformAllowedOrigins(KindSelfMedia, "toutiao"); len(other) != 0 {
		t.Fatalf("unrelated platform received taojianghu origins: %v", other)
	}
}
