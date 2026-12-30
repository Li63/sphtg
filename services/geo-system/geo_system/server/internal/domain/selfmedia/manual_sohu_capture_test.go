package selfmedia

import (
	"errors"
	"strings"
	"testing"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
)

func TestManualSohuIdentityKeepsParentIDAndChildTargetSeparate(t *testing.T) {
	raw := `{"id":1234,"name":"parent"}`
	identity, err := parseManualSohuIdentity(manualSohuProbe{
		RouteOK: true, EditorReady: true, VisibleCount: 1,
		VisibleName: "child", CurrentAccount: raw,
	})
	if err != nil || identity.SubjectID != "1234" || identity.TargetName != "child" {
		t.Fatal("valid parent and selected child were not bound separately")
	}
	bundle := platform.CookieBundle{PrimaryOrigin: "https://mp.sohu.com", SessionStorage: map[string]string{"currentAccount": raw}}
	if err := bindManualSohuCredential(&bundle, identity); err != nil {
		t.Fatal(err)
	}
	if bundle.PrimaryOrigin != "https://mp.sohu.com" || bundle.Extra["sohu_target_account_name"] != "child" {
		t.Fatal("scoped selected child was not saved")
	}
	if !versionedSohuMatrixTargetBound(&bundle, nil) {
		t.Fatal("saved credential does not satisfy versioned target contract")
	}
	if platformaccount.HashPlatformSubject("sohu", identity.SubjectID) == "" {
		t.Fatal("parent ID hash missing")
	}
}

func TestManualSohuIdentityRejectsUnconfirmedEvidence(t *testing.T) {
	raw := `{"id":1234,"name":"parent"}`
	cases := []struct {
		name   string
		probe  manualSohuProbe
		reason string
	}{
		{"public route", manualSohuProbe{EditorReady: true, VisibleCount: 1, VisibleName: "child", CurrentAccount: raw}, manualSohuRouteUnconfirmed},
		{"editor absent", manualSohuProbe{RouteOK: true, VisibleCount: 1, VisibleName: "child", CurrentAccount: raw}, manualSohuEditorUnconfirmed},
		{"two names", manualSohuProbe{RouteOK: true, EditorReady: true, VisibleCount: 2, VisibleName: "child", CurrentAccount: raw}, manualSohuVisibleUnconfirmed},
		{"subject missing", manualSohuProbe{RouteOK: true, EditorReady: true, VisibleCount: 1, VisibleName: "child"}, manualSohuSubjectMissing},
		{"id missing", manualSohuProbe{RouteOK: true, EditorReady: true, VisibleCount: 1, VisibleName: "child", CurrentAccount: `{"name":"parent"}`}, manualSohuSubjectInvalid},
		{"id zero", manualSohuProbe{RouteOK: true, EditorReady: true, VisibleCount: 1, VisibleName: "child", CurrentAccount: `{"id":0,"name":"parent"}`}, manualSohuSubjectInvalid},
		{"parent missing", manualSohuProbe{RouteOK: true, EditorReady: true, VisibleCount: 1, VisibleName: "child", CurrentAccount: `{"id":1234}`}, manualSohuSubjectInvalid},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseManualSohuIdentity(tc.probe)
			if !errors.Is(err, ErrManualCredentialReject) || !strings.Contains(err.Error(), tc.reason) {
				t.Fatalf("wrong fixed rejection category: %v", err)
			}
			if strings.Contains(err.Error(), "parent") || strings.Contains(err.Error(), "child") {
				t.Fatal("identity text leaked into rejection")
			}
		})
	}
}

func TestManualSohuCaptureMismatchPreservesCandidate(t *testing.T) {
	bundle := platform.CookieBundle{
		PrimaryOrigin:  "https://other.example",
		SessionStorage: map[string]string{"currentAccount": `{"id":9999,"name":"wrong"}`},
		Extra:          map[string]string{"existing": "keep"},
	}
	err := bindManualSohuCredential(&bundle, manualSohuIdentity{
		SubjectID: "1234", TargetName: "child", RawAccount: `{"id":1234,"name":"parent"}`,
	})
	if !errors.Is(err, ErrManualCredentialReject) || !strings.Contains(err.Error(), manualSohuCaptureMismatch) {
		t.Fatalf("mismatched capture was not rejected: %v", err)
	}
	if bundle.PrimaryOrigin != "https://other.example" || bundle.Extra["existing"] != "keep" || bundle.Extra["sohu_target_account_name"] != "" {
		t.Fatal("failed capture mutated candidate")
	}
}

func TestManualSohuCaptureIgnoresStaleLocalStorage(t *testing.T) {
	raw := `{"id":1234,"name":"parent"}`
	bundle := platform.CookieBundle{
		PrimaryOrigin: "https://mp.sohu.com",
		LocalStorage: map[string]string{"currentAccount": raw},
	}
	err := bindManualSohuCredential(&bundle, manualSohuIdentity{
		SubjectID: "1234", TargetName: "child", RawAccount: raw,
	})
	if !errors.Is(err, ErrManualCredentialReject) || bundle.Extra["sohu_target_account_name"] != "" {
		t.Fatal("local storage must not bind the current Sohu subject")
	}
}

func TestManualSohuIdentityAcceptsBoundedLargeCurrentAccount(t *testing.T) {
	raw := `{"id":1234,"name":"parent","state":"` + strings.Repeat("x", 12*1024) + `"}`
	identity, err := parseManualSohuIdentity(manualSohuProbe{
		RouteOK: true, EditorReady: true, VisibleCount: 1,
		VisibleName: "child", CurrentAccount: raw,
	})
	if err != nil || identity.SubjectID != "1234" {
		t.Fatal("valid large account state was rejected")
	}
}
