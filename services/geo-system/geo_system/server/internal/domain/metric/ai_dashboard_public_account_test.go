package metric

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestAIAnswerDetailFromRowRedactsPublicPoolBrowserEvidence(t *testing.T) {
	completedAt := time.Date(2026, time.October, 13, 9, 30, 0, 0, time.UTC)
	row := aiAnswerDetailRow{
		Question: "公共池回答", SourceWords: []byte(`["公共池关键词"]`), PlatformCode: "doubao",
		Mentioned: 1, PositionRank: 2, Excerpt: " answer ",
		ShareURL: "https://public-account-secret.invalid/thread", Screenshot: "public/secret.png",
		PublicAccount: 1, CompletedAt: completedAt,
	}

	detail := aiAnswerDetailFromRow(row)
	if detail.ShareURL != "" || detail.Screenshot != "" {
		t.Fatalf("public-pool evidence leaked: %+v", detail)
	}
	if detail.Keyword != "公共池关键词" || detail.Question != row.Question || detail.Rank != 2 || detail.QueriedAt != "2026-10-13" {
		t.Fatalf("non-sensitive dashboard fields changed: %+v", detail)
	}
	raw, err := json.Marshal(detail)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"public-account-secret.invalid", "public/secret.png", `"account_id"`, `"proxy_id"`} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatalf("public DTO contains %q: %s", forbidden, raw)
		}
	}
}

func TestAIAnswerDetailFromRowPreservesTenantBrowserEvidence(t *testing.T) {
	row := aiAnswerDetailRow{
		Question: "企业自有回答", PlatformCode: "deepseek", Mentioned: 1,
		ShareURL: "https://tenant-evidence.example/thread", Screenshot: "tenant/evidence.png",
	}

	detail := aiAnswerDetailFromRow(row)
	if detail.ShareURL != row.ShareURL || detail.Screenshot != row.Screenshot {
		t.Fatalf("tenant-owned evidence changed: %+v", detail)
	}
}
