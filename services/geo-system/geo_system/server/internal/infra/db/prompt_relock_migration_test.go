package db

import (
	"io/fs"
	"strings"
	"testing"
)

func TestPromptTemplateRelockMigrationTargetsOnlyPulledCopies(t *testing.T) {
	up, err := fs.ReadFile(migrationsFS, "migrations/0193_prompt_template_relock_content.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	sql := strings.ToLower(string(up))
	for _, required := range []string{"update `prompt_templates`", "`content_locked` = 1", "`source_system_id` > 0"} {
		if !strings.Contains(sql, required) {
			t.Fatalf("0193 up 迁移缺少约束 %q", required)
		}
	}
	if strings.Contains(sql, "set `content`") {
		t.Fatal("0193 up 迁移不得改写模板正文")
	}
}
