package branding

import "testing"

func TestAgentBranding_PortalNav(t *testing.T) {
	t.Run("empty config", func(t *testing.T) {
		b := &AgentBranding{}
		if got := b.PortalNav(); got != nil {
			t.Errorf("expected nil for empty config, got %v", got)
		}
	})

	t.Run("valid keys kept, unknown dropped, empty dropped, trimmed", func(t *testing.T) {
		b := &AgentBranding{PortalNavConfig: `{
			"archive": {"name": "  我的档案 ", "desc": "建立企业画像"},
			"corpus":  {"name": "", "desc": ""},
			"bogus":   {"name": "x"}
		}`}
		got := b.PortalNav()
		if len(got) != 1 {
			t.Fatalf("expected 1 entry (archive), got %d: %v", len(got), got)
		}
		if got["archive"].Name != "我的档案" {
			t.Errorf("expected trimmed name '我的档案', got %q", got["archive"].Name)
		}
		if _, ok := got["corpus"]; ok {
			t.Errorf("all-empty entry should be dropped")
		}
		if _, ok := got["bogus"]; ok {
			t.Errorf("unknown key should be dropped")
		}
	})

	t.Run("invalid json -> nil", func(t *testing.T) {
		b := &AgentBranding{PortalNavConfig: `{not json`}
		if got := b.PortalNav(); got != nil {
			t.Errorf("expected nil for invalid json, got %v", got)
		}
	})

	t.Run("desc-only override kept", func(t *testing.T) {
		b := &AgentBranding{PortalNavConfig: `{"metric":{"desc":"看看效果"}}`}
		got := b.PortalNav()
		if got["metric"].Desc != "看看效果" || got["metric"].Name != "" {
			t.Errorf("expected desc-only metric override, got %+v", got["metric"])
		}
	})
}
