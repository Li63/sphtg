package pricing

import (
	"errors"
	"math"
	"testing"
)

func TestMultiplyCreditConsumeSplit(t *testing.T) {
	base := RevenueSplit{
		GrossCredits: 18, GrossCents: 180,
		PlatformCostCents: 120, SuperProfitCents: 30, AgentProfitCents: 30,
		AgentTenantID: 88,
	}
	got, err := multiplyCreditConsumeSplit(base, 6)
	if err != nil {
		t.Fatal(err)
	}
	want := RevenueSplit{
		GrossCredits: 108, GrossCents: 1080,
		PlatformCostCents: 720, SuperProfitCents: 180, AgentProfitCents: 180,
		AgentTenantID: 88,
	}
	if got != want {
		t.Fatalf("multiplyCreditConsumeSplit() = %+v, want %+v", got, want)
	}
	if got.PlatformCostCents+got.SuperProfitCents+got.AgentProfitCents != got.GrossCents {
		t.Fatal("multiplied split must add up to gross cents")
	}
}

func TestCreditConsumeUnitsRejectsInvalidAndOverflow(t *testing.T) {
	if _, err := multiplyCreditConsumeSplit(RevenueSplit{}, 0); !errors.Is(err, ErrInvalidCreditConsumeUnits) {
		t.Fatalf("zero units error = %v", err)
	}
	if _, err := multiplyCreditConsumeSplit(RevenueSplit{GrossCredits: math.MaxInt64}, 2); err == nil {
		t.Fatal("overflow must be rejected")
	}
	if _, err := multiplyCreditConsumeSplit(RevenueSplit{GrossCredits: -1}, 1); err == nil {
		t.Fatal("negative split must be rejected")
	}

	// Public APIs reject invalid units/node mode before touching uninitialized dependencies.
	svc := &Service{}
	if _, err := svc.ResolveCreditConsumeUnits(1, ActionMetric, 0); !errors.Is(err, ErrInvalidCreditConsumeUnits) {
		t.Fatalf("ResolveCreditConsumeUnits() error = %v", err)
	}
	if _, _, err := svc.CheckCreditEnoughUnits(1, ActionMetric, 0); !errors.Is(err, ErrInvalidCreditConsumeUnits) {
		t.Fatalf("CheckCreditEnoughUnits() error = %v", err)
	}
	nodeSvc := &Service{nodeMode: true}
	if _, err := nodeSvc.ResolveCreditConsumeUnits(1, ActionMetric, 1); !errors.Is(err, ErrCreditConsumeUnitsNodeUnsupported) {
		t.Fatalf("node ResolveCreditConsumeUnits() error = %v", err)
	}
}
