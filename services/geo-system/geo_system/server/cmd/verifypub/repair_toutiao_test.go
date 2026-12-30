package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fakeToutiaoRepairStore struct {
	candidates map[int64]toutiaoRepairCandidate
	duplicates map[int64]bool
	applied    []toutiaoRepairUpdate
	applyOK    bool
	applyErr   error
}

func (s *fakeToutiaoRepairStore) LoadCandidate(_ context.Context, id int64) (toutiaoRepairCandidate, error) {
	candidate, ok := s.candidates[id]
	if !ok {
		return toutiaoRepairCandidate{}, errors.New("record not found")
	}
	return candidate, nil
}

func (s *fakeToutiaoRepairStore) HasSuccessSibling(_ context.Context, candidate toutiaoRepairCandidate) (bool, error) {
	return s.duplicates[candidate.ID], nil
}

func (s *fakeToutiaoRepairStore) ApplyRepair(_ context.Context, _ toutiaoRepairCandidate, update toutiaoRepairUpdate) (bool, error) {
	s.applied = append(s.applied, update)
	return s.applyOK, s.applyErr
}

type fakeToutiaoRepairVerifier struct {
	errors map[int64]error
	calls  []int64
}

func (v *fakeToutiaoRepairVerifier) Verify(_ context.Context, candidate toutiaoRepairCandidate, _ string) error {
	v.calls = append(v.calls, candidate.ID)
	return v.errors[candidate.ID]
}

func validToutiaoRepairCandidate(id int64) toutiaoRepairCandidate {
	return toutiaoRepairCandidate{
		ID:              id,
		TenantID:        10,
		ArticleID:       20,
		AccountID:       30,
		PlatformCode:    "toutiao",
		Status:          "failed",
		ErrorCode:       "content_rejected",
		ErrorMessage:    "平台拒绝发布(审核未通过)",
		Extra:           json.RawMessage(`{"kind":"selfmedia","current_step":"发布失败","step_history":["提交发布","发布失败"],"reasons":["审核未通过"]}`),
		UpdatedAt:       time.Date(2026, 8, 28, 9, 30, 0, 0, time.Local),
		ArticleTitle:    "今日头条精准修复测试文章",
		AccountName:     "头条测试号",
		AccountPlatform: "toutiao",
		AccountTenantID: 10,
		CookiesCipher:   "encrypted-cookie",
	}
}

func validToutiaoRepairEntry(id int64) toutiaoRepairEntry {
	return toutiaoRepairEntry{
		RecordID: id,
		PgcID:    "1798123456789012345",
		URL:      "https://www.toutiao.com/item/1798123456789012345/",
	}
}

func TestValidateToutiaoRepairCandidateAcceptsCurrentSignatureFalseFailure(t *testing.T) {
	candidate := validToutiaoRepairCandidate(101)
	candidate.ErrorCode = "unknown"
	candidate.ErrorMessage = "unknown: 未发出真正的发布请求(点「预览并发布」后未推进到「确认发布」,签名发布未发出;页面仍停在编辑器)"
	if err := validateToutiaoRepairCandidate(candidate, validToutiaoRepairEntry(101)); err != nil {
		t.Fatalf("新版签名兼容导致的已确认假失败应允许精准修复: %v", err)
	}

	candidate.ErrorMessage = "unknown: 普通未知错误"
	if err := validateToutiaoRepairCandidate(candidate, validToutiaoRepairEntry(101)); err == nil {
		t.Fatal("普通 unknown 错误不得放行")
	}
}

func TestLoadToutiaoRepairManifest(t *testing.T) {
	path := filepath.Join(t.TempDir(), "repair.json")
	if err := os.WriteFile(path, []byte(`{
		"102": "https://www.toutiao.com/item/1798123456789012346/",
		"101": "1798123456789012345"
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	entries, err := loadToutiaoRepairManifest(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 || entries[0].RecordID != 101 || entries[1].RecordID != 102 {
		t.Fatalf("清单应按 record_id 精确排序，got %+v", entries)
	}
	if entries[0].URL != "https://www.toutiao.com/item/1798123456789012345/" {
		t.Fatalf("纯 pgc_id 未生成规范链接: %+v", entries[0])
	}
}

func TestParseToutiaoRepairTargetRejectsOtherSites(t *testing.T) {
	for _, target := range []string{
		"https://example.com/item/1798123456789012345/",
		"http://www.toutiao.com/item/1798123456789012345/",
		"https://www.toutiao.com/article/1798123456789012345/",
		"not-an-id",
	} {
		if _, _, err := parseToutiaoRepairTarget(target); err == nil {
			t.Errorf("应拒绝目标 %q", target)
		}
	}
}

func TestRunToutiaoRepairDryRunDoesNotWrite(t *testing.T) {
	candidate := validToutiaoRepairCandidate(101)
	store := &fakeToutiaoRepairStore{
		candidates: map[int64]toutiaoRepairCandidate{
			101: candidate,
			102: validToutiaoRepairCandidate(102), // 未写进清单，绝不能被扫描或修复。
		},
		duplicates: map[int64]bool{},
		applyOK:    true,
	}
	verifier := &fakeToutiaoRepairVerifier{errors: map[int64]error{}}
	var output bytes.Buffer
	summary, err := runToutiaoRepair(
		context.Background(), store, verifier, []toutiaoRepairEntry{validToutiaoRepairEntry(101)},
		false, time.Now(), &output,
	)
	if err != nil {
		t.Fatal(err)
	}
	if summary.Verified != 1 || summary.Updated != 0 || len(store.applied) != 0 {
		t.Fatalf("dry-run 不得写库，summary=%+v applied=%d", summary, len(store.applied))
	}
	if len(verifier.calls) != 1 || verifier.calls[0] != 101 {
		t.Fatalf("只能核验显式清单中的记录，calls=%v", verifier.calls)
	}
	if !strings.Contains(output.String(), "dry-run 可修复") {
		t.Fatalf("dry-run 输出不明确: %s", output.String())
	}
}

func TestRunToutiaoRepairApplyWritesSuccessFields(t *testing.T) {
	candidate := validToutiaoRepairCandidate(101)
	store := &fakeToutiaoRepairStore{
		candidates: map[int64]toutiaoRepairCandidate{101: candidate},
		duplicates: map[int64]bool{},
		applyOK:    true,
	}
	now := time.Date(2026, 8, 28, 10, 0, 0, 0, time.Local)
	summary, err := runToutiaoRepair(
		context.Background(), store, &fakeToutiaoRepairVerifier{errors: map[int64]error{}},
		[]toutiaoRepairEntry{validToutiaoRepairEntry(101)}, true, now, &bytes.Buffer{},
	)
	if err != nil {
		t.Fatal(err)
	}
	if summary.Updated != 1 || len(store.applied) != 1 {
		t.Fatalf("apply 应精确更新一条，summary=%+v applied=%d", summary, len(store.applied))
	}
	update := store.applied[0]
	if update.PgcID != "1798123456789012345" || update.PublishedAt != candidate.UpdatedAt || update.UpdatedAt != now {
		t.Fatalf("更新字段不正确: %+v", update)
	}
	var extra map[string]any
	if err := json.Unmarshal(update.Extra, &extra); err != nil {
		t.Fatal(err)
	}
	if extra["current_step"] != "发布成功" || extra["reasons"] != nil {
		t.Fatalf("extra 未清理失败态/改成功步骤: %+v", extra)
	}
	history, _ := extra["step_history"].([]any)
	if len(history) == 0 || history[len(history)-1] != "发布成功" {
		t.Fatalf("step_history 未追加发布成功: %+v", history)
	}
}

func TestRunToutiaoRepairRejectsUnsafeRecords(t *testing.T) {
	tests := []struct {
		name      string
		mutate    func(*toutiaoRepairCandidate)
		duplicate bool
		verifyErr error
	}{
		{name: "错平台", mutate: func(c *toutiaoRepairCandidate) { c.PlatformCode = "baijiahao" }},
		{name: "非失败状态", mutate: func(c *toutiaoRepairCandidate) { c.Status = "success" }},
		{name: "非本次假失败特征", mutate: func(c *toutiaoRepairCandidate) { c.ErrorMessage = "标题过短" }},
		{name: "成功兄弟记录", mutate: func(*toutiaoRepairCandidate) {}, duplicate: true},
		{name: "线上标题不匹配或文章不存在", mutate: func(*toutiaoRepairCandidate) {}, verifyErr: errors.New("线上标题不匹配")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			candidate := validToutiaoRepairCandidate(101)
			tt.mutate(&candidate)
			store := &fakeToutiaoRepairStore{
				candidates: map[int64]toutiaoRepairCandidate{101: candidate},
				duplicates: map[int64]bool{101: tt.duplicate},
				applyOK:    true,
			}
			verifier := &fakeToutiaoRepairVerifier{errors: map[int64]error{101: tt.verifyErr}}
			summary, err := runToutiaoRepair(
				context.Background(), store, verifier, []toutiaoRepairEntry{validToutiaoRepairEntry(101)},
				true, time.Now(), &bytes.Buffer{},
			)
			if err == nil || summary.Rejected != 1 || len(store.applied) != 0 {
				t.Fatalf("不安全记录必须拒绝且不写库，err=%v summary=%+v applied=%d", err, summary, len(store.applied))
			}
		})
	}
}

func TestRunToutiaoRepairApplyRejectsStateChange(t *testing.T) {
	store := &fakeToutiaoRepairStore{
		candidates: map[int64]toutiaoRepairCandidate{101: validToutiaoRepairCandidate(101)},
		duplicates: map[int64]bool{},
		applyOK:    false,
	}
	summary, err := runToutiaoRepair(
		context.Background(), store, &fakeToutiaoRepairVerifier{errors: map[int64]error{}},
		[]toutiaoRepairEntry{validToutiaoRepairEntry(101)}, true, time.Now(), &bytes.Buffer{},
	)
	if err == nil || summary.Rejected != 1 || summary.Updated != 0 {
		t.Fatalf("条件更新 0 行必须拒绝，err=%v summary=%+v", err, summary)
	}
}
