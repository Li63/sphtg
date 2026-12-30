package prompt

import (
	"os"
	"testing"

	"gorm.io/gorm"
)

func TestSharedPlatformPromptAccess(t *testing.T) {
	s := &Service{}
	s.SetSharedPlatformAllowed(func(tenantID int64) bool { return tenantID == 10 })
	platform := &Template{TenantID: 0, OwnerAgentID: 0, Enabled: 1, Content: "v1"}
	if !s.CanUseForTenant(platform, 10) || s.CanUseForTenant(platform, 11) {
		t.Fatal("platform access must follow the agent gate")
	}
	platform.Content = "v2"
	if !s.CanUseForTenant(platform, 10) || platform.Content != "v2" {
		t.Fatal("platform original should remain the source of current content")
	}
	platform.Enabled = 0
	if s.CanUseForTenant(platform, 10) {
		t.Fatal("disabled platform prompt must not execute")
	}
	enterprise := &Template{TenantID: 11, Enabled: 1}
	if !s.CanUseForTenant(enterprise, 11) || s.CanUseForTenant(enterprise, 10) {
		t.Fatal("enterprise prompt must remain tenant scoped")
	}
	agent := &Template{TenantID: 0, OwnerAgentID: 99, Enabled: 1}
	if s.CanUseForTenant(agent, 10) {
		t.Fatal("agent original must still be pulled before use")
	}
}

func TestSharedPlatformCleanupIntegration(t *testing.T) {
	dsn := os.Getenv("TEST_MYSQL_ADMIN_DSN")
	if dsn == "" {
		t.Skip("set TEST_MYSQL_ADMIN_DSN to run prompt cleanup integration test")
	}
	db := openRewritePromptTestDB(t, dsn, "geo_shared_prompt_test")
	if err := db.AutoMigrate(&Template{}); err != nil {
		t.Fatal(err)
	}
	for _, row := range []struct{ id, tenant, owner, source int64 }{
		{1, 0, 0, 0},  // platform original
		{2, 0, 7, 1},  // agent copy of platform
		{3, 0, 7, 0},  // agent-authored original
		{4, 10, 0, 1}, // enterprise copy of platform
		{5, 11, 0, 2}, // enterprise copy of agent's platform copy
		{6, 11, 0, 3}, // enterprise copy of agent-authored template
		{7, 11, 0, 0}, // enterprise-authored template
	} {
		if err := db.Exec("INSERT INTO prompt_templates (id, tenant_id, owner_agent_id, source_system_id, name, content, enabled, version, is_system) VALUES (?, ?, ?, ?, 'prompt', 'body', 1, 1, 0)", row.id, row.tenant, row.owner, row.source).Error; err != nil {
			t.Fatal(err)
		}
	}
	s := NewService(db)
	s.SetSharedPlatformAllowed(func(id int64) bool { return id == 10 })
	if _, err := s.CopyToTenant(1, 10, 1, 0); err == nil {
		t.Fatal("center must reject enterprise copies of platform originals")
	}
	if _, _, err := s.CopyToAgent(1, 7, 1); err == nil {
		t.Fatal("center must reject agent copies of platform originals")
	}
	if n, err := s.RemoveLegacyPlatformCopies(); err != nil || n != 3 {
		t.Fatalf("removed=%d err=%v", n, err)
	}
	for _, id := range []int64{1, 3, 6, 7} {
		if _, err := s.Get(id); err != nil {
			t.Fatalf("preserved #%d: %v", id, err)
		}
	}
	for _, id := range []int64{2, 4, 5} {
		if _, err := s.Get(id); err != gorm.ErrRecordNotFound {
			t.Fatalf("deleted #%d: %v", id, err)
		}
	}
	rows, _, err := s.ListPortal(10, ListOpts{Page: 1, PageSize: 20})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].ID != 1 || rows[0].Origin != "platform" {
		t.Fatalf("tenant 10 rows=%+v", rows)
	}
	rows, _, err = s.ListPortal(11, ListOpts{Page: 1, PageSize: 20})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("tenant 11 rows=%+v", rows)
	}
}
