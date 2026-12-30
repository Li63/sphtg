package selfmedia

import "testing"

func TestManualSohuChildScopeRequiresUniqueSameGroup(t *testing.T) {
	identity := manualSohuIdentity{SubjectID: "123", TargetName: "child", RawAccount: `{"id":123,"name":"parent","status":1}`}
	valid := `{"code":8800000,"data":{"data":[{"accountInfos":[{"id":123,"name":"parent","status":1}],"managerAccounts":[],"authorAccounts":[{"id":456,"nickName":"child"}]}]}}`
	if got := parseManualSohuChildID([]byte(valid), identity); got != "456" {
		t.Fatalf("same group rejected: %q", got)
	}
	cases := []string{
		`{"code":8800000,"data":{"data":[{"accountInfos":[{"id":123,"name":"parent","status":1}],"authorAccounts":[]},{"accountInfos":[{"id":999,"name":"other","status":1}],"authorAccounts":[{"id":456,"nickName":"child"}]}]}}`,
		`{"code":8800000,"data":{"data":[{"accountInfos":[{"id":123,"name":"parent","status":1}],"authorAccounts":[{"id":456,"nickName":"child"}]},{"accountInfos":[{"id":999,"name":"other","status":1}],"authorAccounts":[{"id":789,"nickName":"child"}]}]}}`,
		`{"success":false,"code":8800000,"data":{"data":[{"accountInfos":[{"id":123,"name":"parent","status":1}],"authorAccounts":[{"id":456,"nickName":"child"}]}]}}`,
	}
	for _, raw := range cases {
		if got := parseManualSohuChildID([]byte(raw), identity); got != "" {
			t.Fatalf("ambiguous scope accepted: %q", got)
		}
	}
}
