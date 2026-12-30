package batchtask

import (
	"strings"
	"testing"
)

func TestConfirmationAuditNote(t *testing.T) {
	if got := confirmationAuditNote(""); got != "人工确认生成成功" {
		t.Fatalf("empty note = %q", got)
	}
	got := confirmationAuditNote("模型输出容量不足")
	if !strings.Contains(got, "原系统判定：模型输出容量不足") {
		t.Fatalf("original reason missing: %q", got)
	}
	long := confirmationAuditNote(strings.Repeat("长", 600))
	if len([]rune(long)) != 500 {
		t.Fatalf("note rune length = %d, want 500", len([]rune(long)))
	}
}
