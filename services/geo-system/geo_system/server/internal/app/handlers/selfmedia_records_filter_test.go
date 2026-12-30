package handlers

import (
	"testing"
	"time"
)

func TestParseRecordDateRange(t *testing.T) {
	beijing := time.FixedZone("CST", 8*3600)

	t.Run("empty returns nil bounds", func(t *testing.T) {
		start, end, msg := parseRecordDateRange("", "   ")
		if msg != "" || start != nil || end != nil {
			t.Fatalf("got start=%v end=%v msg=%q, want all empty", start, end, msg)
		}
	})

	t.Run("both dates use inclusive start and exclusive next day in Beijing time", func(t *testing.T) {
		start, end, msg := parseRecordDateRange("2026-12-01", "2026-12-07")
		if msg != "" {
			t.Fatalf("unexpected err: %q", msg)
		}
		wantStart := time.Date(2026, 12, 1, 0, 0, 0, 0, beijing)
		wantEnd := time.Date(2026, 12, 8, 0, 0, 0, 0, beijing)
		if start == nil || !start.Equal(wantStart) {
			t.Fatalf("start=%v, want %v", start, wantStart)
		}
		if end == nil || !end.Equal(wantEnd) {
			t.Fatalf("end=%v, want %v", end, wantEnd)
		}
	})

	t.Run("same day covers full 24h", func(t *testing.T) {
		start, end, msg := parseRecordDateRange("2026-12-22", "2026-12-22")
		if msg != "" || start == nil || end == nil {
			t.Fatalf("got start=%v end=%v msg=%q", start, end, msg)
		}
		if end.Sub(*start) != 24*time.Hour {
			t.Fatalf("span=%v, want 24h", end.Sub(*start))
		}
	})

	t.Run("start only and end only", func(t *testing.T) {
		start, end, msg := parseRecordDateRange("2026-12-01", "")
		if msg != "" || start == nil || end != nil {
			t.Fatalf("start-only got start=%v end=%v msg=%q", start, end, msg)
		}
		start, end, msg = parseRecordDateRange("", "2026-12-07")
		if msg != "" || start != nil || end == nil {
			t.Fatalf("end-only got start=%v end=%v msg=%q", start, end, msg)
		}
	})

	t.Run("invalid format or reversed range rejected", func(t *testing.T) {
		for _, tc := range []struct {
			start, end string
		}{
			{"2026/12/01", "2026-12-07"},
			{"2026-12-01", "not-a-date"},
			{"2026-12-08", "2026-12-07"},
		} {
			if _, _, msg := parseRecordDateRange(tc.start, tc.end); msg == "" {
				t.Fatalf("expected error for start=%q end=%q", tc.start, tc.end)
			}
		}
	})
}
