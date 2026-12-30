package main

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/yuanxujie/geo-system/desktop-login/internal/api"
	"github.com/yuanxujie/geo-system/desktop-login/internal/sidecar"
)

func TestInternalDryRunPayloadUsesObjectsForRequiredMaps(t *testing.T) {
	params := newInternalDryRunParams(8, "internal-dry-run-test", "toutiao", api.BundleV2{
		SchemaVersion: 2,
		Domain:        ".toutiao.com",
		Cookies:       []api.CookieV2{},
		Origins:       []api.OriginStorage{},
	})
	payload, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(payload, &decoded); err != nil {
		t.Fatal(err)
	}
	account, ok := decoded["account"].(map[string]any)
	if !ok {
		t.Fatalf("account was not an object: %s", payload)
	}
	article, ok := decoded["article"].(map[string]any)
	if !ok {
		t.Fatalf("article was not an object: %s", payload)
	}
	for _, key := range []string{"extra_config", "sensitive_config"} {
		if _, ok := account[key].(map[string]any); !ok {
			t.Fatalf("account.%s must encode as an object, got %#v", key, account[key])
		}
	}
	if _, ok := article["inline_images"].(map[string]any); !ok {
		t.Fatalf("article.inline_images must encode as an object, got %#v", article["inline_images"])
	}
	if dryRun, ok := decoded["dryRun"].(bool); !ok || !dryRun {
		t.Fatalf("dryRun must remain true, got %#v", decoded["dryRun"])
	}
	if decoded["humanControlMode"] != "parallel" {
		t.Fatalf("dry-run must use parallel human control, got %#v", decoded["humanControlMode"])
	}
}

func TestInternalDryRunFixtureIsLocalHashedAndDisposable(t *testing.T) {
	params := newInternalDryRunParams(9, "internal-dry-run-test", "xiaohongshu", api.BundleV2{})
	directory, err := attachInternalDryRunFixture(&params)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(directory) })
	if len(params.Assets) != 1 || params.Article.CoverLocalPath != params.Assets[0].Path {
		t.Fatalf("fixture must include exactly one cover asset: %+v", params.Assets)
	}
	if params.Article.InlineImages[params.Assets[0].SourceRef] != params.Assets[0].Path {
		t.Fatal("fixture inline image must resolve to the same verified file")
	}
	if params.Assets[0].Size <= 0 || len(params.Assets[0].SHA256) != 64 {
		t.Fatal("fixture asset must have a nonempty SHA-256 manifest")
	}
	if _, err := os.Stat(params.Assets[0].Path); err != nil {
		t.Fatal(err)
	}
	if !params.DryRun || params.TaskChallenge != "" {
		t.Fatal("fixture must never authorize final submission")
	}
}

func TestInternalDryRunPlatformMatrixIsDryRunOnly(t *testing.T) {
	for _, platformCode := range []string{
		"baijiahao", "toutiao", "zhihu", "csdn", "weixin_mp", "xiaohongshu",
		"smzdm", "qiehao", "douyin", "douyin_article", "jianshu", "sohu",
		"netease", "bilibili", "taojianghu", "eastmoney", "topnews", "lieju", "yidian", "tonghuashun",
	} {
		if !regularPublishingEnabled && platformCode != "toutiao" {
			if internalDryRunPlatformAllowed(platformCode) {
				t.Fatalf("single-platform acceptance admitted %s", platformCode)
			}
			continue
		}
		if !internalDryRunPlatformAllowed(platformCode) {
			t.Fatalf("desktop publisher %s must have an internal dry-run", platformCode)
		}
		params := newInternalDryRunParams(9, "internal-dry-run-test", platformCode, api.BundleV2{})
		if !params.DryRun || params.TaskChallenge != "" || params.PlatformCode != platformCode || params.Account.PlatformCode != platformCode {
			t.Fatalf("unsafe simulated %s task: %+v", platformCode, params)
		}
		if params.Article.Title == "" || params.Article.Content == "" || params.Article.InlineImages == nil {
			t.Fatalf("simulated %s article must have complete content and object fields", platformCode)
		}
	}
	for _, platformCode := range []string{"", "unknown", "kuaishou", "shipinhao"} {
		if internalDryRunPlatformAllowed(platformCode) {
			t.Fatalf("unreviewed platform %s must be denied", platformCode)
		}
	}
}

func TestObserveInternalDryRunEventsRequiresExactEditorEvidenceAndSanitizesHumanType(t *testing.T) {
	result := &InternalDryRunResult{}
	sequence := observeInternalDryRunEvents(result, []sidecar.PublishEvent{{
		Sequence: 1, EventType: "agent_step", CurrentStep: "填写标题", Progress: 99,
	}}, 0)
	if result.OpenedEditor {
		t.Fatal("progress alone must not claim that the editor-open event was observed")
	}
	sequence = observeInternalDryRunEvents(result, []sidecar.PublishEvent{
		{Sequence: 2, EventType: "agent_step", CurrentStep: "打开平台编辑器", Progress: 20},
		{Sequence: 3, EventType: "human_activity", ControlMode: "agent", Payload: map[string]any{"type": "wheel", "text": "secret"}},
		{Sequence: 4, EventType: "agent_step", ControlMode: "agent", CurrentStep: "继续执行"},
	}, sequence)
	if sequence != 4 || !result.OpenedEditor || !result.HumanActivity || !result.ParallelHuman {
		t.Fatalf("unexpected dry-run evidence: sequence=%d result=%+v", sequence, result)
	}
	if result.HumanEventType != "wheel" {
		t.Fatalf("expected allowlisted event type, got %q", result.HumanEventType)
	}
	observeInternalDryRunEvents(result, []sidecar.PublishEvent{{
		Sequence: 5, EventType: "human_activity", Payload: map[string]any{"type": "credential=value"},
	}}, sequence)
	if result.HumanEventType != "other" {
		t.Fatalf("unapproved event detail escaped sanitizer: %q", result.HumanEventType)
	}
}

func TestInternalDryRunStepExposesOnlySanitizedHumanEventType(t *testing.T) {
	result := &InternalDryRunResult{HumanActivity: true, HumanEventType: "wheel"}
	status := &sidecar.PublishStatus{
		CurrentStep: "检测到人工操作，Agent 已暂停",
		ControlMode: "human_active",
	}
	got := internalDryRunStep(status, result)
	if got != "检测到人工操作，Agent 已暂停（最近人工事件：wheel）" {
		t.Fatalf("unexpected diagnostic step: %q", got)
	}
	status.ControlMode = "agent"
	if got := internalDryRunStep(status, result); got != status.CurrentStep {
		t.Fatalf("agent mode must not retain stale human diagnostic: %q", got)
	}
}
