package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/yuanxujie/geo-system/desktop-login/internal/api"
)

func TestPublishAccountFromTaskForwardsOnlyBoundSubjectHash(t *testing.T) {
	for _, tc := range []struct {
		name, hash string
	}{
		{name: "bound", hash: "aabbcc001122"},
		{name: "unbound", hash: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := api.PublishTaskAccount{
				ID: 458, TenantID: 3, PlatformCode: "zhihu",
				AccountName: "display-name-must-not-be-hashed", LoginName: "login-name-must-not-be-hashed",
				PlatformSubjectHash: tc.hash,
			}
			got := publishAccountFromTask(account)
			if got.ID != account.ID || got.TenantID != account.TenantID || got.PlatformCode != account.PlatformCode || got.PlatformSubjectHash != tc.hash {
				t.Fatalf("task account identity changed: %+v", got)
			}
			encoded, err := json.Marshal(got)
			if err != nil {
				t.Fatal(err)
			}
			var fields map[string]any
			if err := json.Unmarshal(encoded, &fields); err != nil {
				t.Fatal(err)
			}
			if _, hasRawSubject := fields["platform_subject"]; hasRawSubject {
				t.Fatal("raw platform subject must not be sent as an account field")
			}
			if tc.hash == "" {
				if _, present := fields["platform_subject_hash"]; present {
					t.Fatal("unbound subject must omit the hash field")
				}
			} else if fields["platform_subject_hash"] != tc.hash {
				t.Fatal("sidecar payload lost the server-bound subject hash")
			}
			if strings.Contains(string(encoded), "platformSubject") {
				t.Fatal("login collection field must not leak into publish account payload")
			}
		})
	}
}
