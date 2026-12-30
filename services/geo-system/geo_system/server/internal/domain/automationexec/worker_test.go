package automationexec

import (
	"strings"
	"testing"

	"github.com/yuanxujie/geo-system/internal/domain/publish"
	"github.com/yuanxujie/geo-system/internal/domain/selfmedia"
)

func TestSelfmediaExecutionChannelKeepsLegacyOnlineDefault(t *testing.T) {
	for _, tc := range []struct {
		input string
		want  string
		valid bool
	}{
		{"", publish.ExecutionOnline, true},
		{"desktop", publish.ExecutionDesktop, true},
		{"online", publish.ExecutionOnline, true},
		{"other", "other", false},
	} {
		got, valid := selfmediaExecutionChannel(tc.input)
		if got != tc.want || valid != tc.valid {
			t.Errorf("channel %q = (%q, %v), want (%q, %v)", tc.input, got, valid, tc.want, tc.valid)
		}
	}
}

func TestSelfmediaSkipReasonNamesBlockedAccounts(t *testing.T) {
	got := selfmediaSkipReason([]selfmedia.DispatchSkip{
		{AccountID: 12, AccountName: "正常账号", Reasons: []string{"该平台尚未通过桌面发布安全验收"}},
		{AccountID: 13, Reasons: []string{"账号登录已失效"}},
	})
	if !strings.Contains(got, "正常账号:该平台尚未通过桌面发布安全验收") ||
		!strings.Contains(got, "账号 #13:账号登录已失效") {
		t.Fatalf("skip reason does not identify both blocked accounts: %q", got)
	}
}
