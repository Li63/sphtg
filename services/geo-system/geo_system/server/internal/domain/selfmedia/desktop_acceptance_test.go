package selfmedia

import (
	"strings"
	"testing"
	"time"
)

func TestDesktopRevisionComparisonFailsClosed(t *testing.T) {
	tests := []struct {
		actual, minimum string
		compare         int
		valid           bool
	}{
		{"0.2.17", "0.2.17", 0, true},
		{"0.2.18", "0.2.17", 1, true},
		{"0.3.0", "0.2.17", 1, true},
		{"0.2.16", "0.2.17", -1, true},
		{"", "0.2.17", 0, false},
		{"test-revision", "0.2.17", 0, false},
		{"0.2.17-beta", "0.2.17", 0, false},
		{"00.2.17", "0.2.17", 0, false},
	}
	for _, tt := range tests {
		got, ok := compareDesktopRevision(tt.actual, tt.minimum)
		if got != tt.compare || ok != tt.valid {
			t.Errorf("compareDesktopRevision(%q,%q)=(%d,%v), want (%d,%v)",
				tt.actual, tt.minimum, got, ok, tt.compare, tt.valid)
		}
	}
}

func TestDesktopEvidenceRequiresVerifiableReference(t *testing.T) {
	for _, raw := range []string{"", "http://reports.test/r/1", "https://user:pass@reports.test/r/1", "https://reports.test/r/1#secret"} {
		if desktopEvidenceURL(raw) {
			t.Errorf("unsafe evidence URL accepted: %q", raw)
		}
	}
	if !desktopEvidenceURL("https://reports.example.test/desktop/toutiao/0.2.17/report.json") {
		t.Fatal("HTTPS evidence report URL rejected")
	}
	if !desktopEvidenceSHA256Pattern.MatchString(strings.Repeat("a", 64)) {
		t.Fatal("valid report digest rejected")
	}
}

func TestDesktopClaimAdmissionRequiresAcceptanceAndVersion(t *testing.T) {
	now := time.Now().UTC()
	state := DesktopAcceptance{PlatformCode: "toutiao", CodeAvailable: true, Status: DesktopAcceptancePending}
	if allowed, reason := evaluateDesktopClaimAdmission(state, "0.2.17", now.Add(time.Second)); allowed || !strings.Contains(reason, "验收") {
		t.Fatalf("pending platform claimed: allowed=%v reason=%q", allowed, reason)
	}
	state.Status = DesktopAcceptanceAccepted
	state.MinimumExecutorRevision = "0.2.17"
	state.ApprovedAt = now
	if allowed, reason := evaluateDesktopClaimAdmission(state, "0.2.17", now.Add(-time.Second)); allowed || !strings.Contains(reason, "早于") {
		t.Fatalf("historical record claimed after approval: allowed=%v reason=%q", allowed, reason)
	}
	for _, revision := range []string{"", "test-revision", "0.2.16"} {
		if allowed, _ := evaluateDesktopClaimAdmission(state, revision, now.Add(time.Second)); allowed {
			t.Fatalf("invalid or old revision %q claimed platform", revision)
		}
	}
	if allowed, reason := evaluateDesktopClaimAdmission(state, "0.2.17", now.Add(time.Second)); !allowed || reason != "" {
		t.Fatalf("accepted matching revision denied: allowed=%v reason=%q", allowed, reason)
	}
	state.ApprovedAt = now.Add(time.Hour)
	state.acceptedSince = now
	if allowed, reason := evaluateDesktopClaimAdmission(state, "0.2.17", now.Add(time.Minute)); !allowed || reason != "" {
		t.Fatalf("report refresh invalidated an existing accepted record: allowed=%v reason=%q", allowed, reason)
	}
	if allowed, reason := evaluateDesktopClaimAdmission(state, "0.2.17", now.Add(-time.Second)); allowed || !strings.Contains(reason, "早于") {
		t.Fatalf("record before continuous acceptance was admitted: allowed=%v reason=%q", allowed, reason)
	}
	state.MinimumExecutorRevision = "0.2.26"
	if allowed, reason := evaluateDesktopClaimAdmission(state, "0.2.25", now.Add(time.Minute)); allowed || !strings.Contains(reason, "版本") {
		t.Fatalf("refresh bypassed latest minimum revision: allowed=%v reason=%q", allowed, reason)
	}
}

func TestDesktopAcceptanceWriteValidation(t *testing.T) {
	var service Service
	if _, err := service.SetDesktopAcceptance("toutiao", DesktopAcceptanceAccepted, "0.2.16",
		"https://reports.example.test/r.json", strings.Repeat("a", 64), "", 7); err == nil {
		t.Fatal("old client revision accepted")
	}
	if _, err := service.SetDesktopAcceptance("toutiao", DesktopAcceptanceAccepted, "0.2.17",
		"http://reports.example.test/r.json", strings.Repeat("a", 64), "", 7); err == nil {
		t.Fatal("insecure evidence URL accepted")
	}
	if _, err := service.SetDesktopAcceptance("toutiao", DesktopAcceptancePending, "", "", "", "", 7); err == nil {
		t.Fatal("revocation without reason accepted")
	}
}
