package batchpublish

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/yuanxujie/geo-system/internal/domain/publish"
	"github.com/yuanxujie/geo-system/internal/domain/selfmedia"
)

func TestSelfmediaChannelAndPolicyFailure(t *testing.T) {
	var cfg Config
	if err := json.Unmarshal([]byte(`{"selfmedia":{"enabled":true,"account_ids":[4]},"selfmedia_execution_channel":"desktop"}`), &cfg); err != nil {
		t.Fatal(err)
	}
	in := cfg.selfmediaInput(&Job{TenantID: 7, ArticleID: 9}, 2)
	if in.ExecutionChannel != publish.ExecutionDesktop || in.TenantID != 7 || in.ArticleID != 9 || len(in.AccountIDs) != 1 || in.AccountIDs[0] != 4 {
		t.Fatalf("dispatch input: %+v", in)
	}
	blocked := fmt.Errorf("权限限制: %w", selfmedia.ErrOnlinePublishNotAllowed)
	if selfmediaRetryable(blocked) || selfmediaRetryable(selfmedia.ErrFeatureDisabled) || !selfmediaRetryable(errors.New("timeout")) {
		t.Fatal("unexpected retry decision")
	}
	notes := freeChannelNotes(true, 0, "", blocked, false, 0, "", nil)
	if len(notes) != 1 || !strings.Contains(notes[0], "跳过") || !strings.Contains(notes[0], blocked.Error()) {
		t.Fatal(notes)
	}
}
