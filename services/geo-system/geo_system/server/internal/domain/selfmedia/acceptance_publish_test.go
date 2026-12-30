package selfmedia

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/publish"
)

func TestAcceptanceTransportFailureRetainsAccountGuardSignal(t *testing.T) {
	err := safeAcceptanceError(Spec{Code: "toutiao"}, &transportAmbiguousPlatformError{err: errors.New("sensitive response")})
	if !isTransportAmbiguousPlatformError(err) || strings.Contains(err.Error(), "sensitive response") {
		t.Fatalf("unsafe acceptance error: %v", err)
	}
}

func acceptanceRetryRecord(t *testing.T, steps ...string) *publish.Record {
	t.Helper()
	extra, err := json.Marshal(recordExtra{Acceptance: true, StepHistory: steps})
	if err != nil {
		t.Fatal(err)
	}
	return &publish.Record{Status: publish.StatusFailed, ErrorCode: "captcha", Extra: extra}
}

func TestCanResumeAcceptanceBeforeFinalSubmit(t *testing.T) {
	if !canResumeAcceptanceBeforeSubmit(acceptanceRetryRecord(t, "选择地区与分类", "上传分类信息图片(1张)")) {
		t.Fatal("验证码前失败且最终提交未开始时应允许人工恢复同一记录")
	}
	if canResumeAcceptanceBeforeSubmit(acceptanceRetryRecord(t, "提交列举网分类信息")) {
		t.Fatal("最终提交已经开始后必须永久禁止重试")
	}
	if canResumeAcceptanceBeforeSubmit(acceptanceRetryRecord(t, "确认提交一点号审核")) {
		t.Fatal("一点号确认提交已经开始后必须永久禁止重试")
	}
	unknown := acceptanceRetryRecord(t, "上传分类信息图片(1张)")
	unknown.ErrorCode = "unknown"
	if canResumeAcceptanceBeforeSubmit(unknown) {
		t.Fatal("状态未知必须永久禁止重试")
	}
	normal := acceptanceRetryRecord(t, "上传分类信息图片(1张)")
	normal.Extra = json.RawMessage(`{"acceptance":false}`)
	if canResumeAcceptanceBeforeSubmit(normal) {
		t.Fatal("普通失败记录不能走验收恢复")
	}
}

func TestCanResumeAcceptanceUsesDurableSafeBeforeSubmitContract(t *testing.T) {
	for _, code := range []string{"platform_down", "format_repair_exhausted"} {
		rec := acceptanceRetryRecord(t, "填写正文", "提交前结构校验")
		rec.PlatformCode = "topnews"
		rec.ErrorCode = code
		var ex recordExtra
		if err := json.Unmarshal(rec.Extra, &ex); err != nil {
			t.Fatal(err)
		}
		ex.RetrySafety = retrySafetySafeBeforeSubmit
		rec.Extra, _ = json.Marshal(ex)
		if !canResumeAcceptanceBeforeSubmit(rec) {
			t.Fatalf("error_code=%q with durable safe_before_submit should resume the same acceptance record", code)
		}

		ex.RetrySafety = ""
		rec.Extra, _ = json.Marshal(ex)
		if canResumeAcceptanceBeforeSubmit(rec) {
			t.Fatalf("error_code=%q without durable retry evidence must remain blocked", code)
		}
	}
}

func TestCanResumeYidianAcceptanceOnlyBeforeConfirmSubmit(t *testing.T) {
	legacy := acceptanceRetryRecord(t, "设置频道与内容声明", "提交一点号审核")
	legacy.PlatformCode = "yidian"
	legacy.ErrorCode = "platform_down"
	if !canResumeAcceptanceBeforeSubmit(legacy) {
		t.Fatal("旧版底部发布按钮只打开确认弹窗时，应允许人工恢复同一记录")
	}
	current := acceptanceRetryRecord(t, "打开一点号发布确认")
	current.PlatformCode = "yidian"
	current.ErrorCode = "platform_down"
	if !canResumeAcceptanceBeforeSubmit(current) {
		t.Fatal("确认弹窗前失败应允许人工恢复同一记录")
	}
	unknown := acceptanceRetryRecord(t, "打开一点号发布确认")
	unknown.PlatformCode = "yidian"
	unknown.ErrorCode = "unknown"
	if canResumeAcceptanceBeforeSubmit(unknown) {
		t.Fatal("unknown 结果不得依赖旧步骤文案恢复")
	}
	checkpointed := acceptanceRetryRecord(t, "打开一点号发布确认")
	checkpointed.PlatformCode = "yidian"
	checkpointed.ErrorCode = "platform_down"
	now := time.Now()
	checkpointed.FinalSubmitStartedAt = &now
	if canResumeAcceptanceBeforeSubmit(checkpointed) {
		t.Fatal("持久化最终提交检查点必须永久阻止验收恢复")
	}
	receipted := acceptanceRetryRecord(t, "打开一点号发布确认")
	receipted.PlatformCode = "yidian"
	receipted.ErrorCode = "platform_down"
	receipted.PlatformPostID = "possible-post-id"
	if canResumeAcceptanceBeforeSubmit(receipted) {
		t.Fatal("已有平台回执必须永久阻止验收恢复")
	}
	confirmed := acceptanceRetryRecord(t, "打开一点号发布确认", "确认提交一点号审核")
	confirmed.PlatformCode = "yidian"
	confirmed.ErrorCode = "platform_down"
	if canResumeAcceptanceBeforeSubmit(confirmed) {
		t.Fatal("确认提交开始后必须永久禁止重试")
	}
	other := acceptanceRetryRecord(t, "打开一点号发布确认")
	other.PlatformCode = "topnews"
	other.ErrorCode = "platform_down"
	if canResumeAcceptanceBeforeSubmit(other) {
		t.Fatal("其它平台的 platform_down 不能走一点号恢复规则")
	}
}

func TestAcceptancePublishAllowlistAndYidianAIDeclaration(t *testing.T) {
	for _, code := range []string{"lieju", "yidian", "topnews"} {
		if acceptancePublishAllowed(code) {
			t.Fatalf("legacy acceptance must remain fail-closed for %s", code)
		}
	}
	if !acceptanceDeclareAIGenerated("yidian", false) {
		t.Fatal("一点号真实验收必须由服务端强制声明 AI 生成")
	}
	if acceptanceDeclareAIGenerated("lieju", false) {
		t.Fatal("其它平台不应被无条件标记为 AI 生成")
	}
}
