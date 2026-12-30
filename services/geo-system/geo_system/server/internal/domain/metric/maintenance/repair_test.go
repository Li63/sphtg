package maintenance

import (
	"testing"
	"time"
)

func sampleManifest() *Manifest {
	old := time.Now().UTC().Add(-3 * time.Hour).Truncate(time.Second)
	newer := old.Add(time.Hour)
	return &Manifest{
		Version: manifestVersion, GeneratedAt: time.Now().UTC().Truncate(time.Second),
		AccountID: 424, BlockerQueryID: 30350,
		Delete: []TaskSnapshot{{
			ID: 1523, TenantID: 28, Status: "queued", CreatedAt: old,
			NextPendingQueryID: 30354, RunningCount: 1, PendingCount: 1,
			Queries: []QuerySnapshot{
				{ID: 30350, Status: "running", AccountID: 424, StartedAt: &old},
				{ID: 30354, Status: "pending", AccountID: 424},
			},
		}},
		Resume: []TaskSnapshot{{
			ID: 1555, TenantID: 28, Status: "queued", CreatedAt: newer,
			NextPendingQueryID: 31000, PendingCount: 1,
			Queries: []QuerySnapshot{{ID: 31000, Status: "pending", AccountID: 424}},
		}},
	}
}

func TestManifestDigestRejectsTampering(t *testing.T) {
	m := sampleManifest()
	if err := validateDisposition(m); err != nil {
		t.Fatal(err)
	}
	hash, err := m.Digest()
	if err != nil {
		t.Fatal(err)
	}
	m.SHA256 = hash
	if err := m.VerifyDigest(); err != nil {
		t.Fatal(err)
	}
	m.Delete[0].Queries[1].Status = "done"
	if err := m.VerifyDigest(); err == nil {
		t.Fatal("modified query status did not invalidate manifest")
	}
}

func TestValidateDispositionRequiresLatestPerTenantAndSafeBlocker(t *testing.T) {
	m := sampleManifest()
	if err := validateDisposition(m); err != nil {
		t.Fatal(err)
	}
	m.Resume[0].CreatedAt = m.Delete[0].CreatedAt.Add(-time.Minute)
	if err := validateDisposition(m); err == nil {
		t.Fatal("older task selected for resume")
	}
	m = sampleManifest()
	m.Delete[0].Queries[0].StartedAt = nil
	if err := validateDisposition(m); err == nil {
		t.Fatal("unknown blocker start time accepted")
	}
	m = sampleManifest()
	m.Resume[0].Queries[0].Status = "running"
	if err := validateDisposition(m); err == nil {
		t.Fatal("running query on retained task accepted")
	}
	m = sampleManifest()
	m.Delete[0].GeoCheckupCount = 1
	if err := validateDisposition(m); err == nil {
		t.Fatal("linked GEO checkup accepted")
	}
}

func TestNormalizeIDsRejectsDuplicates(t *testing.T) {
	got, err := normalizeIDs([]int64{1555, 1523})
	if err != nil || got[0] != 1523 || got[1] != 1555 {
		t.Fatalf("normalized ids = %v, %v", got, err)
	}
	if _, err := normalizeIDs([]int64{1, 1}); err == nil {
		t.Fatal("duplicate id accepted")
	}
	if _, err := normalizeIDs([]int64{0}); err == nil {
		t.Fatal("zero id accepted")
	}
}
