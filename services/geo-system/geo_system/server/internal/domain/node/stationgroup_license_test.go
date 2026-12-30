package node

import (
	"reflect"
	"testing"
)

func TestNormalizeStationGroupDomains(t *testing.T) {
	got, err := normalizeStationGroupDomains([]string{" Example.COM. ", "a.example.com", "example.com"})
	if err != nil {
		t.Fatalf("normalize: %v", err)
	}
	want := []string{"a.example.com", "example.com"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("domains = %#v, want %#v", got, want)
	}
}

func TestNormalizeStationGroupDomainsRejectsUnsafeValues(t *testing.T) {
	for _, raw := range []string{
		"https://example.com",
		"example.com/path",
		"example.com:443",
		"*.example.com",
		"localhost",
		"-bad.example.com",
		"bad..example.com",
	} {
		t.Run(raw, func(t *testing.T) {
			if _, err := normalizeStationGroupDomains([]string{raw}); err == nil {
				t.Fatalf("%q should be rejected", raw)
			}
		})
	}
}

func TestDecodeStationGroupDomainsRejectsMalformedGrant(t *testing.T) {
	if _, err := decodeStationGroupDomains(`{"domain":"example.com"}`); err == nil {
		t.Fatal("object grant should be rejected")
	}
	if _, err := decodeStationGroupDomains(`[]`); err == nil {
		t.Fatal("empty grant should be rejected")
	}
}

func TestRejectedStationGroupFailClosed(t *testing.T) {
	got := rejectedStationGroup("expired")
	if got.Valid || !got.Revoked || got.Reason != "expired" {
		t.Fatalf("unexpected rejection: %#v", got)
	}
}
