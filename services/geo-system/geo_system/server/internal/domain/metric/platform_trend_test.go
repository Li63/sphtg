package metric

import (
	"testing"
	"time"
)

func TestPlatformTrendWindow_DayReturnsLast30CalendarDays(t *testing.T) {
	loc := time.FixedZone("CST", 8*60*60)
	now := time.Date(2026, 7, 27, 15, 42, 18, 0, loc)

	bucket, keys, since, dateFmt := platformTrendWindow(now, "day")
	if bucket != "day" {
		t.Fatalf("bucket 应保持 day,实际 %q", bucket)
	}
	if len(keys) != 30 {
		t.Fatalf("按日应返回 30 个日期桶,实际 %d", len(keys))
	}
	if keys[0] != "2026-06-28" || keys[len(keys)-1] != "2026-07-27" {
		t.Fatalf("按日日期范围错误:first=%q last=%q", keys[0], keys[len(keys)-1])
	}
	wantSince := time.Date(2026, 6, 28, 0, 0, 0, 0, loc)
	if !since.Equal(wantSince) {
		t.Fatalf("按日查询起点应为 29 天前零点,实际 %s", since)
	}
	if dateFmt != "%Y-%m-%d" {
		t.Fatalf("按日 DATE_FORMAT 应为 %%Y-%%m-%%d,实际 %q", dateFmt)
	}
	for i := 1; i < len(keys); i++ {
		prev, err := time.ParseInLocation("2006-01-02", keys[i-1], loc)
		if err != nil {
			t.Fatal(err)
		}
		cur, err := time.ParseInLocation("2006-01-02", keys[i], loc)
		if err != nil {
			t.Fatal(err)
		}
		if !cur.Equal(prev.AddDate(0, 0, 1)) {
			t.Fatalf("日期桶必须连续:%q 后为 %q", keys[i-1], keys[i])
		}
	}
}

func TestPlatformTrendWindow_ExistingBucketsAndFallback(t *testing.T) {
	loc := time.FixedZone("CST", 8*60*60)
	now := time.Date(2026, 7, 27, 15, 42, 18, 0, loc)

	weekBucket, weekKeys, _, weekFmt := platformTrendWindow(now, "week")
	if weekBucket != "week" || len(weekKeys) != 12 || weekFmt != "%x-W%v" {
		t.Fatalf("按周口径不应改变:bucket=%q len=%d fmt=%q", weekBucket, len(weekKeys), weekFmt)
	}

	monthBucket, monthKeys, since, monthFmt := platformTrendWindow(now, "invalid")
	if monthBucket != "month" || len(monthKeys) != 12 || monthFmt != "%Y-%m" {
		t.Fatalf("非法 bucket 应回落按月:bucket=%q len=%d fmt=%q", monthBucket, len(monthKeys), monthFmt)
	}
	if monthKeys[0] != "2025-08" || monthKeys[len(monthKeys)-1] != "2026-07" {
		t.Fatalf("按月日期范围不应改变:first=%q last=%q", monthKeys[0], monthKeys[len(monthKeys)-1])
	}
	if since.Day() != 1 || since.Hour() != 0 || since.Minute() != 0 || since.Second() != 0 {
		t.Fatalf("按月查询起点应保持月初零点,实际 %s", since)
	}
}
