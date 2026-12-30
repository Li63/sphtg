package selfmedia

import (
	"slices"
	"testing"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/infra/pybrowser"
)

func TestDouyinManualOpenBundleKeepsOnlyPlatformCredentials(t *testing.T) {
	spec, _ := Get("douyin")
	bundle := platform.CookieBundle{
		SchemaVersion: 2, PrimaryOrigin: "https://creator.douyin.com",
		Cookies: []platform.Cookie{
			{Name: "sessionid", Value: "session", Domain: ".douyin.com", Path: "/"},
			{Name: "sid_tt", Value: "sid", Domain: ".douyin.com", Path: "/"},
			{Name: "partitioned", Value: "part", Domain: ".douyin.com", PartitionKey: "https://www.douyin.com"},
			{Name: "unrelated", Value: "secret", Domain: ".example.com", Path: "/"},
		},
		Origins: []platform.StorageOrigin{
			{Origin: "https://creator.douyin.com", LocalStorage: map[string]string{"draft": "1"}},
			{Origin: "https://example.com", LocalStorage: map[string]string{"secret": "2"}},
		},
	}
	got, origins, err := douyinManualOpenBundle(bundle, spec)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Cookies) != 3 || len(got.Origins) != 1 {
		t.Fatalf("unexpected filtered credential sizes: cookies=%d origins=%d", len(got.Cookies), len(got.Origins))
	}
	if !slices.Contains(origins, "https://creator.douyin.com") || !slices.Contains(origins, "https://www.douyin.com") {
		t.Fatalf("missing allowed Douyin origins: %v", origins)
	}
	for _, cookie := range got.Cookies {
		if !douyinHost(cookie.Domain) {
			t.Fatalf("unrelated cookie survived: %s", cookie.Domain)
		}
	}
	if got.Cookies[2].PartitionKey != "https://www.douyin.com" {
		t.Fatal("partition key was lost")
	}
	if _, _, err := douyinManualOpenBundle(platform.CookieBundle{SchemaVersion: 1}, spec); err == nil {
		t.Fatal("legacy bundle must require relogin")
	}
	bundle.Cookies = bundle.Cookies[:1]
	if _, _, err := douyinManualOpenBundle(bundle, spec); err == nil {
		t.Fatal("incomplete Douyin bundle must require relogin")
	}
}

func TestFromPyCookieBundlePreservesPartitionSite(t *testing.T) {
	got := fromPyCookieBundle(pybrowser.CookieBundle{Cookies: []pybrowser.Cookie{
		{Name: "a", PartitionKey: map[string]any{"topLevelSite": "https://creator.douyin.com"}},
	}})
	if len(got.Cookies) != 1 || got.Cookies[0].PartitionKey != "https://creator.douyin.com" {
		t.Fatalf("partition site not preserved: %+v", got.Cookies)
	}
}
