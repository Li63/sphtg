package credit

import (
	"math"
	"testing"
)

func TestCreditConversionsAvoidPositiveInt64Wrap(t *testing.T) {
	svc := &Service{}

	// The old credits*100 expression overflowed before division at this boundary
	// and could return a negative amount even though the final quotient fits.
	wrapBoundary := int64(math.MaxInt64/100 + 1)
	if got, want := svc.CreditsToCents(wrapBoundary), int64(9_223_372_036_854_776); got != want {
		t.Fatalf("CreditsToCents(%d) = %d, want %d", wrapBoundary, got, want)
	}
	if got, want := svc.CreditsToCents(math.MaxInt64), int64(922_337_203_685_477_581); got != want {
		t.Fatalf("CreditsToCents(MaxInt64) = %d, want %d", got, want)
	}
	if got, want := svc.buyCostCents(math.MaxInt64), int64(922_337_203_685_477_581); got != want {
		t.Fatalf("buyCostCents(MaxInt64) = %d, want %d", got, want)
	}
	if got := svc.CentsToCredits(math.MaxInt64); got != math.MaxInt64 {
		t.Fatalf("CentsToCredits(MaxInt64) = %d, want saturated MaxInt64", got)
	}
}

func TestCreditConversionsKeepRoundingSemantics(t *testing.T) {
	svc := &Service{}
	tests := []struct {
		credits int64
		cents   int64
		cost    int64
	}{
		{credits: 1, cents: 0, cost: 1},
		{credits: 5, cents: 1, cost: 1},
		{credits: 10, cents: 1, cost: 1},
		{credits: 15, cents: 2, cost: 2},
	}
	for _, tt := range tests {
		if got := svc.CreditsToCents(tt.credits); got != tt.cents {
			t.Errorf("CreditsToCents(%d) = %d, want %d", tt.credits, got, tt.cents)
		}
		if got := svc.buyCostCents(tt.credits); got != tt.cost {
			t.Errorf("buyCostCents(%d) = %d, want %d", tt.credits, got, tt.cost)
		}
	}
	if got := svc.CentsToCredits(123); got != 1230 {
		t.Fatalf("CentsToCredits(123) = %d, want 1230", got)
	}
}
