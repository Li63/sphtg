//go:build desktopacceptance

package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/yuanxujie/geo-system/desktop-login/internal/api"
)

func TestTargetDryRunPreparationConflictGuidesAuditedRecovery(t *testing.T) {
	original := &api.ResponseError{StatusCode: 409, Code: "dry_run_conflict", Message: "dry-run 已过期、已完成或发布输入发生变化"}
	got := targetDryRunPreparationError(original)
	if !errors.Is(got, original) {
		t.Fatal("preparation conflict must retain the original API error")
	}
	for _, want := range []string{"准备阶段", "核对记录和平台草稿", "同记录审计恢复", "不要重复点击", "dry_run_conflict"} {
		if !strings.Contains(got.Error(), want) {
			t.Errorf("conflict explanation missing %q: %s", want, got)
		}
	}
	other := &api.ResponseError{StatusCode: 409, Code: "publish_lease_conflict", Message: "lease lost"}
	if targetDryRunPreparationError(other) != other {
		t.Fatal("non-dry-run conflicts must retain their existing handling")
	}
}
