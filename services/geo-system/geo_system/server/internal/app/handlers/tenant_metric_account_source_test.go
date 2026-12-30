package handlers

import (
	"testing"

	"github.com/yuanxujie/geo-system/internal/domain/tenant"
)

func TestNormalizeCreatedOrganizationForcesTenantMetricAccountsOnNode(t *testing.T) {
	h := &TenantHandler{
		NodeMode:    true,
		NodeAgentID: func() int64 { return 42 },
	}
	o := &tenant.Organization{
		OrgType:             "agent",
		ParentAgentID:       7,
		CertStatus:          "verified",
		MetricAccountSource: tenant.MetricAccountSourcePlatform,
	}

	h.normalizeCreatedOrganization(o)

	if o.OrgType != "enterprise" {
		t.Fatalf("org type = %q, want enterprise", o.OrgType)
	}
	if o.ParentAgentID != 42 {
		t.Fatalf("parent agent = %d, want 42", o.ParentAgentID)
	}
	if o.CertStatus != "unverified" {
		t.Fatalf("cert status = %q, want unverified", o.CertStatus)
	}
	if o.MetricAccountSource != tenant.MetricAccountSourceTenant {
		t.Fatalf("metric account source = %q, want tenant", o.MetricAccountSource)
	}
}

func TestNormalizeCreatedOrganizationKeepsCenterMetricAccountSource(t *testing.T) {
	h := &TenantHandler{NodeMode: false}
	o := &tenant.Organization{MetricAccountSource: tenant.MetricAccountSourcePlatform}

	h.normalizeCreatedOrganization(o)

	if o.MetricAccountSource != tenant.MetricAccountSourcePlatform {
		t.Fatalf("metric account source = %q, want platform", o.MetricAccountSource)
	}
}
