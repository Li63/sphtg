package handlers

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/yuanxujie/geo-system/internal/domain/automation"
	"github.com/yuanxujie/geo-system/internal/domain/batchtask"
)

func TestTemplateViewOmitsPublishConfigForReadOnlyMember(t *testing.T) {
	template := automation.Template{
		ID:                7,
		TargetPlatforms:   json.RawMessage(`["toutiao"]`),
		PlatformStrategy:  "round_robin",
		TargetAccountIDs:  json.RawMessage(`[41]`),
		PublishMode:       "auto",
		MediaSquare:       json.RawMessage(`{"resource_ids":[1,2],"price_max":100}`),
		Selfmedia:         json.RawMessage(`{"account_ids":[41]}`),
		CustomSites:       json.RawMessage(`{"site_ids":[51]}`),
		MediaRotateCursor: 3,
	}

	memberJSON, err := json.Marshal(toTemplateView(template, false))
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{
		`"target_platforms"`, `"platform_strategy"`, `"target_account_ids"`,
		`"publish_mode"`, `"media_square"`, `"selfmedia"`, `"custom_sites"`,
		`"media_rotate_cursor"`, `"price_max"`, `"account_ids"`, `"site_ids"`,
	} {
		if bytes.Contains(memberJSON, []byte(key)) {
			t.Fatalf("成员模板响应泄露发布配置 %s:%s", key, memberJSON)
		}
	}

	adminJSON, err := json.Marshal(toTemplateView(template, true))
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{
		`"target_platforms"`, `"platform_strategy"`, `"target_account_ids"`,
		`"publish_mode"`, `"media_square"`, `"selfmedia"`, `"custom_sites"`,
		`"media_rotate_cursor"`, `"price_max"`, `"account_ids"`, `"site_ids"`,
	} {
		if !bytes.Contains(adminJSON, []byte(key)) {
			t.Fatalf("所有者模板响应缺少原有发布配置 %s:%s", key, adminJSON)
		}
	}
}

func TestBatchTaskViewOmitsPublishConfigForReadOnlyMember(t *testing.T) {
	h := &BatchTaskHandler{}
	row := batchtask.BatchTask{
		ID:                   9,
		OptimizeForLLM:       1,
		RewritePromptVersion: 12,
		RewritePromptContent: "server-only-secret-policy",
		PublishConfig:        json.RawMessage(`{"media_square":{"resource_ids":[1]},"price_max":100}`),
	}

	memberJSON, err := json.Marshal(h.attachPublishSummaries(1, []batchtask.BatchTask{row}, false)[0])
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(memberJSON, []byte(`"publish_config"`)) || bytes.Contains(memberJSON, []byte(`"price_max"`)) {
		t.Fatalf("成员批量任务响应泄露发布配置:%s", memberJSON)
	}
	if bytes.Contains(memberJSON, []byte("server-only-secret-policy")) || bytes.Contains(memberJSON, []byte(`"rewrite_prompt_content"`)) {
		t.Fatalf("成员批量任务响应泄露二次优化提示词:%s", memberJSON)
	}
	if !bytes.Contains(memberJSON, []byte(`"optimize_for_llm":1`)) || !bytes.Contains(memberJSON, []byte(`"rewrite_prompt_version":12`)) {
		t.Fatalf("成员批量任务响应缺少二次优化审计字段:%s", memberJSON)
	}

	adminJSON, err := json.Marshal(h.attachPublishSummaries(1, []batchtask.BatchTask{row}, true)[0])
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(adminJSON, []byte(`"publish_config"`)) || !bytes.Contains(adminJSON, []byte(`"price_max"`)) {
		t.Fatalf("所有者批量任务响应缺少原有发布配置:%s", adminJSON)
	}
	if bytes.Contains(adminJSON, []byte("server-only-secret-policy")) || bytes.Contains(adminJSON, []byte(`"rewrite_prompt_content"`)) {
		t.Fatalf("所有者批量任务响应泄露二次优化提示词:%s", adminJSON)
	}
}
