package douyinlife

import (
	"context"
	"errors"
	"testing"
)

func TestCalendarDecisionUsesDisplayedMonth(t *testing.T) {
	months := []string{"2026-10", "2026-11"}
	for _, tc := range []struct {
		date      string
		view      int
		direction string
	}{
		{"2026-10-24", 0, ""},
		{"2026-11-01", 1, ""},
		{"2026-09-30", -1, "prev"},
		{"2026-12-01", -1, "next"},
	} {
		view, direction, err := calendarDecision(months, tc.date)
		if err != nil || view != tc.view || direction != tc.direction {
			t.Fatalf("date %s: view=%d direction=%q err=%v", tc.date, view, direction, err)
		}
	}
	for _, months := range [][]string{nil, {"2026-10", ""}, {"2026-10", "2026-12"}} {
		if _, _, err := calendarDecision(months, "2026-11-01"); err == nil {
			t.Fatalf("ambiguous calendar accepted: %q", months)
		}
	}
}

func TestCalendarRangeMustMatchSelectedDates(t *testing.T) {
	if !matchesDateValue("2026-10-24 ～ 2026-11-01", "2026-10-24", "2026-11-01") {
		t.Fatal("selected official range rejected")
	}
	if matchesDateValue("2026-10-26 ～ 2026-11-01", "2026-10-24", "2026-11-01") {
		t.Fatal("stale start date accepted")
	}
}

func TestCalendarDayWaitsForRenderedUniqueCell(t *testing.T) {
	counts := []int{0, 0, 1}
	probes, clicks, pauses := 0, 0, 0
	count, selected, err := retryCalendarDaySelection(6, func() (int, error) {
		value := counts[probes]
		probes++
		return value, nil
	}, func() error {
		clicks++
		return nil
	}, func() { pauses++ })
	if err != nil || !selected || count != 1 || probes != 3 || clicks != 1 || pauses != 2 {
		t.Fatalf("transient grid: count=%d selected=%v probes=%d clicks=%d pauses=%d err=%v", count, selected, probes, clicks, pauses, err)
	}
}

func TestCalendarDayRetriesStaleElementAndRejectsAmbiguity(t *testing.T) {
	clicks := 0
	count, selected, err := retryCalendarDaySelection(3, func() (int, error) { return 1, nil }, func() error {
		clicks++
		if clicks == 1 {
			return errors.New("stale element")
		}
		return nil
	}, func() {})
	if err != nil || !selected || count != 1 || clicks != 2 {
		t.Fatalf("stale element: count=%d selected=%v clicks=%d err=%v", count, selected, clicks, err)
	}
	clicks = 0
	count, selected, err = retryCalendarDaySelection(3, func() (int, error) { return 2, nil }, func() error {
		clicks++
		return nil
	}, func() {})
	if err != nil || selected || count != 2 || clicks != 0 {
		t.Fatalf("ambiguous day: count=%d selected=%v clicks=%d err=%v", count, selected, clicks, err)
	}
}

func TestReadOnlyNavigationRetriesOnlyTimeout(t *testing.T) {
	attempts := 0
	err := retryReadOnlyNavigation(func() error {
		attempts++
		if attempts == 1 {
			return context.DeadlineExceeded
		}
		return nil
	}, func() bool { return false })
	if err != nil || attempts != 2 {
		t.Fatalf("deadline retry: attempts=%d err=%v", attempts, err)
	}
	attempts = 0
	err = retryReadOnlyNavigation(func() error {
		attempts++
		return errors.New("navigation rejected")
	}, func() bool { return false })
	if err == nil || attempts != 1 {
		t.Fatalf("non-timeout navigation retried: attempts=%d err=%v", attempts, err)
	}
	attempts = 0
	err = retryReadOnlyNavigation(func() error {
		attempts++
		return context.DeadlineExceeded
	}, func() bool { return true })
	if err != nil || attempts != 1 {
		t.Fatalf("rendered page retried: attempts=%d err=%v", attempts, err)
	}
}
