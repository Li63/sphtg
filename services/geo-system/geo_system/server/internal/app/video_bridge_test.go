package app

import (
	"math"
	"testing"
)

func TestVideoChargeRoundsUpAndRejectsOverflow(t *testing.T) {
	for _, tc := range []struct{ ms, rate, seconds, amount int64 }{
		{1, 3, 1, 3}, {1000, 3, 1, 3}, {1001, 3, 2, 6},
		{24*60*60*1000 + 1, 1, 86401, 86401},
	} {
		seconds, amount, err := videoCharge(tc.ms, tc.rate)
		if err != nil || seconds != tc.seconds || amount != tc.amount {
			t.Fatalf("%+v: seconds=%d amount=%d err=%v", tc, seconds, amount, err)
		}
	}
	for _, tc := range [][2]int64{{0, 1}, {1, 0}, {1001, math.MaxInt64}} {
		if _, _, err := videoCharge(tc[0], tc[1]); err == nil {
			t.Fatalf("expected rejection for %v", tc)
		}
	}
}
