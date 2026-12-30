package migration

import "testing"

func TestBatchRewritePromptContentIsExcludedFromTenantMigration(t *testing.T) {
	for _, spec := range migrationTables {
		if spec.Table != "batch_tasks" {
			continue
		}
		for _, col := range spec.OmitColumns {
			if col == "rewrite_prompt_content" {
				return
			}
		}
		t.Fatal("batch_tasks rewrite prompt snapshot must be excluded from tenant migration bundles")
	}
	t.Fatal("batch_tasks migration spec not found")
}

func TestOrganizationImportNormalizesMetricAccountSource(t *testing.T) {
	for _, spec := range migrationTables {
		if spec.Table != "organizations" {
			continue
		}
		if got := spec.Overrides["metric_account_source"]; got != "tenant" {
			t.Fatalf("metric_account_source override = %#v, want tenant", got)
		}
		return
	}
	t.Fatal("organizations migration spec not found")
}
