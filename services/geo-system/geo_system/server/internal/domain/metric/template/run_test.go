package template

import (
	"testing"
	"time"
)

func TestLatestDueSlotCoalescesMissedMinutes(t *testing.T) {
	s := &Service{parser: NewService(nil).parser}
	now := time.Date(2026, 11, 16, 17, 23, 45, 0, shanghaiLocation)
	first := now.Add(-5 * time.Minute).Truncate(time.Minute)
	tmpl := &Template{ScheduleCron: "* * * * *", NextRunAt: &first}
	latest, next, catchup, err := s.latestDueSlot(tmpl, now)
	if err != nil {
		t.Fatal(err)
	}
	if catchup || !latest.Equal(now.Truncate(time.Minute)) || !next.After(now) {
		t.Fatalf("latest=%v next=%v catchup=%v", latest, next, catchup)
	}
	if got := cronSlot(latest, false); got != "202611161723" {
		t.Fatalf("slot=%s", got)
	}
}

func TestLatestDueSlotBoundsLongBacklog(t *testing.T) {
	s := &Service{parser: NewService(nil).parser}
	now := time.Date(2026, 11, 16, 17, 23, 45, 0, shanghaiLocation)
	first := now.Add(-20000 * time.Minute).Truncate(time.Minute)
	tmpl := &Template{ScheduleCron: "* * * * *", NextRunAt: &first}
	latest, next, catchup, err := s.latestDueSlot(tmpl, now)
	if err != nil {
		t.Fatal(err)
	}
	if !catchup || !latest.Equal(now.Truncate(time.Minute)) || !next.After(now) {
		t.Fatalf("latest=%v next=%v catchup=%v", latest, next, catchup)
	}
	if got := cronSlot(latest, true); got != "C202611161723" {
		t.Fatalf("slot=%s", got)
	}
}
