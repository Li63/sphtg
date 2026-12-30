package selfmedia

import (
	"errors"
	"strings"
	"testing"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
)

type panicRedactionPayload struct {
	methodCalled *bool
}

func (p panicRedactionPayload) Error() string {
	*p.methodCalled = true
	return "sensitive panic payload"
}

func (p panicRedactionPayload) String() string {
	*p.methodCalled = true
	return "sensitive panic payload"
}

func TestRecoveredPanicMetadataDoesNotStringifyPayload(t *testing.T) {
	methodCalled := false
	got := recoveredPanicType(&panicRedactionPayload{methodCalled: &methodCalled})
	if methodCalled {
		t.Fatal("panic payload Error or String method was invoked")
	}
	if !strings.HasSuffix(got, ".panicRedactionPayload") {
		t.Fatalf("unexpected panic type metadata: %q", got)
	}
	for _, message := range []string{manualBrowserPanicMessage, publishWorkerPanicMessage} {
		if strings.Contains(message, "sensitive panic payload") {
			t.Fatalf("generic failure message leaked panic payload: %q", message)
		}
	}
}

func TestValidateManualCredentialBundle(t *testing.T) {
	spec := Spec{
		RequiredCookieNames: []string{"required"},
		AuthCookieNames:     []string{"auth_a", "auth_b"},
	}
	tests := []struct {
		name       string
		cookies    []platform.Cookie
		wantErr    bool
		wantDetail string
	}{
		{name: "empty", wantErr: true, wantDetail: "未检测到 Cookie"},
		{
			name:       "missing required",
			cookies:    []platform.Cookie{{Name: "auth_a", Value: "token"}},
			wantErr:    true,
			wantDetail: "required",
		},
		{
			name: "missing auth",
			cookies: []platform.Cookie{
				{Name: "required", Value: "ok"},
				{Name: "unrelated", Value: "value"},
			},
			wantErr:    true,
			wantDetail: "鉴权 Cookie",
		},
		{
			name: "valid second auth cookie",
			cookies: []platform.Cookie{
				{Name: "required", Value: "ok"},
				{Name: "auth_b", Value: "token"},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateManualCredentialBundle(platform.CookieBundle{Cookies: tt.cookies}, spec)
			if tt.wantErr {
				if !errors.Is(err, ErrManualCredentialReject) {
					t.Fatalf("want ErrManualCredentialReject, got %v", err)
				}
				if !strings.Contains(err.Error(), tt.wantDetail) {
					t.Fatalf("error %q should contain %q", err, tt.wantDetail)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestManualBrowserPhase(t *testing.T) {
	for _, phase := range []string{LoginPhaseManualBrowse, LoginPhaseManualSaving} {
		if !isManualBrowserPhase(phase) {
			t.Fatalf("phase %q should be manual", phase)
		}
	}
	for _, phase := range []string{"", LoginPhaseInteractive, LoginPhaseFinalizing} {
		if isManualBrowserPhase(phase) {
			t.Fatalf("phase %q should not be manual", phase)
		}
	}
}

func TestManualBrowserAllowsLoginEnabledPendingPlatform(t *testing.T) {
	pending := Spec{Enabled: false, LoginEnabled: true}
	if !manualBrowserAllowed(pending) {
		t.Fatal("Enabled=false/LoginEnabled=true 的待验收平台应允许手动打开后台")
	}
	if manualBrowserAllowed(Spec{}) {
		t.Fatal("未开放登录且未开放发布的平台不应允许手动后台")
	}
}
