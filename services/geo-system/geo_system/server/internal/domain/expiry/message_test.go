package expiry

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/robfig/cron/v3"
	"go.uber.org/zap"
)

func TestDailyReminderSchedule(t *testing.T) {
	jobs := make(map[string]string)
	add := func(name, spec string, _ func()) { jobs[name] = spec }
	for _, url := range []string{"", "  ", "https://example.com/cgi-bin/webhook/send?key=abc"} {
		Register(add, nil, zap.NewNop(), url)
	}
	if len(jobs) != 0 {
		t.Fatal("scheduled reminders without a valid bot")
	}
	Register(add, nil, zap.NewNop(), "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=example")
	for name, want := range map[string]int{"enterprise-expiry": 30, "enterprise-expiry-resume": 35} {
		spec, err := cron.ParseStandard(jobs[name])
		if err != nil {
			t.Fatal(err)
		}
		// Including Saturday and Sunday.
		for day := 1; day <= 7; day++ {
			got := spec.Next(time.Date(2026, 6, day, 0, 0, 0, 0, beijing))
			if got.Day() != day || got.Hour() != 10 || got.Minute() != want {
				t.Fatalf("%s: %s", name, got)
			}
		}
	}
}

func TestMessagesUseBeijingDatesAndPlainNames(t *testing.T) {
	now := time.Date(2026, 12, 31, 2, 30, 0, 0, time.UTC)
	if parts, err := messages(now, nil); len(parts) != 0 || err != nil {
		t.Fatal(parts, err)
	}
	rows := []enterprise{
		{"甲\n<@all>**[链接](x)", time.Date(2026, 12, 31, 15, 59, 59, 0, time.UTC).Unix()},
		{"乙", time.Date(2026, 12, 31, 16, 0, 0, 0, time.UTC).Unix()},
		{"丙", now.AddDate(0, 0, 10).Unix()},
	}
	parts, err := messages(now, rows)
	if err != nil || len(parts) != 1 {
		t.Fatal(parts, err)
	}
	body := parts[0]
	for _, want := range []string{"共 3 家，今日到期 1 家", "甲 ＜＠all＞＊＊［链接］", "2026-12-31 23:59 到期（**今日到期**）", "2027-01-01 00:00 到期（剩余 1 天）", "剩余 10 天"} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in %q", want, body)
		}
	}
	if strings.Contains(body, "@all") || strings.Contains(body, "（1/1）") {
		t.Fatal(body)
	}
}

func TestMessagesSplitAtWholeRows(t *testing.T) {
	now := time.Now()
	var rows []enterprise
	for i := 1; i <= 150; i++ {
		rows = append(rows, enterprise{fmt.Sprintf("公司%03d%s", i, strings.Repeat("🌏", 110)), now.Add(time.Hour).Unix()})
	}
	parts, err := messages(now, rows)
	if err != nil || len(parts) < 10 {
		t.Fatal(len(parts), err)
	}
	n := 0
	for i, body := range parts {
		if len(body) > 4096 || !utf8.ValidString(body) || !strings.Contains(body, fmt.Sprintf("（%d/%d）", i+1, len(parts))) {
			t.Fatalf("invalid part %d: %d bytes", i+1, len(body))
		}
		count := strings.Count(body, "🌏") / 110
		if count == 0 || count != strings.Count(body, " 到期（") {
			t.Fatalf("split enterprise in part %d", i+1)
		}
		for _, row := range rows[n : n+count] {
			if !strings.Contains(body, row.Name) {
				t.Fatalf("wrong sequence in part %d", i+1)
			}
		}
		n += count
	}
	if n != len(rows) {
		t.Fatalf("got %d of %d rows", n, len(rows))
	}
}

func TestCancelledWait(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := sleep(ctx, time.Hour); err != context.Canceled {
		t.Fatal(err)
	}
}
