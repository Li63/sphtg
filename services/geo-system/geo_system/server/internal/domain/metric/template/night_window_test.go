package template

import (
	"testing"
	"time"
)

func TestNightAdmissionOpen(t *testing.T) {
	for _, tc := range []struct {
		clock string
		want  bool
	}{
		{"17:59", false},
		{"18:00", true},
		{"23:59", true},
		{"00:00", true},
		{"05:44", true},
		{"05:45", false},
		{"06:00", false},
		{"12:00", false},
	} {
		at, err := time.ParseInLocation("2006-01-02 15:04", "2026-11-19 "+tc.clock, shanghaiLocation)
		if err != nil {
			t.Fatal(err)
		}
		if got := nightAdmissionOpen(at); got != tc.want {
			t.Errorf("nightAdmissionOpen(%s) = %v, want %v", tc.clock, got, tc.want)
		}
	}
}
