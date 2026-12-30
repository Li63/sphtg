package systemsettings

import (
	"strings"
	"testing"
	"time"
)

func TestPortalNav(t *testing.T) {
	svc := &Service{cache: map[string]string{}, specs: map[string]Spec{}, exp: time.Now().Add(time.Minute)}
	if got := svc.PortalNav(); got != nil {
		t.Fatalf("empty settings should return nil: %#v", got)
	}
	svc.cache[specKey(CatPortalNav, KeyPortalNavArchiveName)] = "  企业档案  "
	svc.cache[specKey(CatPortalNav, KeyPortalNavArchiveDesc)] = strings.Repeat("中", 121)
	got := svc.PortalNav()["archive"]
	if got.Name != "企业档案" {
		t.Fatalf("name not trimmed: %q", got.Name)
	}
	if len([]rune(got.Desc)) != 120 {
		t.Fatalf("desc length = %d", len([]rune(got.Desc)))
	}

	svc.cache[specKey(CatPortalNav, KeyPortalNavShortVideoName)] = "  视频增长引擎  "
	shortVideo := svc.PortalNav()["short_video"]
	if shortVideo.Name != "视频增长引擎" {
		t.Fatalf("short-video name not trimmed: %q", shortVideo.Name)
	}
	if shortVideo.Desc != "" {
		t.Fatalf("short-video desc should be empty: %q", shortVideo.Desc)
	}
}

func TestNormalizePortalNavValue(t *testing.T) {
	got, ok := NormalizePortalNavValue(KeyPortalNavMetricName, "  "+strings.Repeat("效", 41)+"  ")
	if !ok || len([]rune(got)) != 40 {
		t.Fatalf("name normalization failed: ok=%v len=%d", ok, len([]rune(got)))
	}
	got, ok = NormalizePortalNavValue(KeyPortalNavShortVideoName, "  "+strings.Repeat("视", 41)+"  ")
	if !ok || len([]rune(got)) != 40 {
		t.Fatalf("short-video name normalization failed: ok=%v len=%d", ok, len([]rune(got)))
	}
	if _, ok := NormalizePortalNavValue("unknown", "x"); ok {
		t.Fatal("unknown key should be rejected")
	}
}
