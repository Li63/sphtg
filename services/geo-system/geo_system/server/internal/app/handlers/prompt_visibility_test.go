package handlers

import (
	"encoding/json"
	"testing"

	"github.com/yuanxujie/geo-system/internal/domain/prompt"
)

func TestMaskLockedPromptRemovesProtectedBody(t *testing.T) {
	tpl := &prompt.Template{
		ID:            42,
		Name:          "上游模板",
		Content:       "不得下发的模板正文",
		Variables:     json.RawMessage(`[{"name":"topic"}]`),
		ContentLocked: 1,
	}

	if !maskLockedPrompt(tpl) {
		t.Fatal("锁定模板应被识别并脱敏")
	}
	if tpl.Content != "" {
		t.Fatalf("锁定模板正文未清空: %q", tpl.Content)
	}
	if tpl.Variables != nil {
		t.Fatalf("锁定模板变量定义未清空: %s", tpl.Variables)
	}
	if tpl.ID != 42 || tpl.Name != "上游模板" {
		t.Fatal("脱敏不应修改模板元数据")
	}
}

func TestMaskLockedPromptKeepsOwnedBody(t *testing.T) {
	vars := json.RawMessage(`[{"name":"topic"}]`)
	tpl := &prompt.Template{
		Content:       "企业自建模板正文",
		Variables:     vars,
		ContentLocked: 0,
	}

	if maskLockedPrompt(tpl) {
		t.Fatal("自建模板不应被识别为锁定模板")
	}
	if tpl.Content != "企业自建模板正文" || string(tpl.Variables) != string(vars) {
		t.Fatal("自建模板正文和变量定义不应被修改")
	}
}

func TestMaskLockedPromptProtectsUnmigratedPulledCopy(t *testing.T) {
	tpl := &prompt.Template{
		SourceSystemID: 88,
		Content:        "迁移前仍不得下发的上游正文",
		Variables:      json.RawMessage(`[{"name":"topic"}]`),
		ContentLocked:  0,
	}

	if !maskLockedPrompt(tpl) {
		t.Fatal("带来源标记的历史拉取副本必须按锁定模板脱敏")
	}
	if tpl.ContentLocked != 1 {
		t.Fatal("响应应规范化为锁定态,确保页面显示锁图案")
	}
	if tpl.Content != "" || tpl.Variables != nil {
		t.Fatal("历史拉取副本不得返回正文或变量定义")
	}
}
