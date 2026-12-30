package selfmedia

import (
	"testing"
	"time"
)

// TestDedupModeHelpers 纯逻辑单测(无 DB):去重模式的合法性判定与归一。
func TestDedupModeHelpers(t *testing.T) {
	valid := []string{DedupModeNone, DedupModeAll, DedupModePerPlatform}
	for _, m := range valid {
		if !IsValidDedupMode(m) {
			t.Errorf("IsValidDedupMode(%q) = false, want true", m)
		}
		if got := NormalizeDedupMode(m); got != m {
			t.Errorf("NormalizeDedupMode(%q) = %q, want 原样返回", m, got)
		}
	}

	for _, bad := range []string{"", "ALL", "perPlatform", "x", "全部去重"} {
		if IsValidDedupMode(bad) {
			t.Errorf("IsValidDedupMode(%q) = true, want false", bad)
		}
		// 非法/空值必须归一到默认 all(本能力默认开启最强保护)。
		if got := NormalizeDedupMode(bad); got != DedupModeAll {
			t.Errorf("NormalizeDedupMode(%q) = %q, want %q(默认)", bad, got, DedupModeAll)
		}
	}
	if defaultDedupMode != DedupModeAll {
		t.Errorf("defaultDedupMode = %q, want %q", defaultDedupMode, DedupModeAll)
	}
}

// TestRotateForDistribution 多平台轮转分发的纯逻辑不变量:
//   - 仅重排不增删(rotation 是排列);
//   - len<=1 / articleID<=0 / off==0 时原样返回;
//   - 不同 article_id 轮流以不同账号为首,一批连续 id 能覆盖所有账号(根治「全压第一个」)。
func TestRotateForDistribution(t *testing.T) {
	// 单账号 / 非法 articleID:no-op(失败转投单账号入参即走这条)。
	if got := rotateForDistribution([]int64{7}, 5); len(got) != 1 || got[0] != 7 {
		t.Errorf("单账号应原样返回,得 %v", got)
	}
	if got := rotateForDistribution([]int64{10, 20, 30}, 0); got[0] != 10 {
		t.Errorf("articleID=0 不轮转,得 %v", got)
	}

	base := []int64{10, 20, 30}
	cases := map[int64][]int64{
		1: {20, 30, 10}, // off=1
		2: {30, 10, 20}, // off=2
		3: {10, 20, 30}, // off=0,原序
		4: {20, 30, 10}, // off=1
	}
	for aid, want := range cases {
		got := rotateForDistribution(append([]int64(nil), base...), aid)
		if len(got) != len(want) {
			t.Fatalf("articleID=%d 长度变了: %v", aid, got)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("articleID=%d 轮转结果 = %v, want %v", aid, got, want)
				break
			}
		}
	}

	// 关键不变量:一批连续 article_id × 固定账号顺序,首发账号应铺满所有账号(不再独压第一个)。
	firsts := map[int64]int{}
	for aid := int64(58); aid <= 62; aid++ { // 复刻用户截图的 5 篇连续 id
		got := rotateForDistribution([]int64{100, 200, 300}, aid)
		firsts[got[0]]++
	}
	if len(firsts) < 3 {
		t.Errorf("5 篇连续 id × 3 账号,首发账号只覆盖 %d 个平台(期望 3,根因未根治): %v", len(firsts), firsts)
	}
	// 且每个账号都恒为某些文章的首发(不存在永远轮不到的账号)。
	for _, acc := range []int64{100, 200, 300} {
		if firsts[acc] == 0 {
			t.Errorf("账号 %d 从未成为任何文章的首发(分发不均)", acc)
		}
	}
}

// TestStartOfTodayBeijing 北京当日 00:00 的基本不变量:
//   - 时区偏移恰好 +8h;
//   - 时分秒为零;
//   - 不晚于当前时刻,且与当前相距 < 24h(就是"今天")。
func TestStartOfTodayBeijing(t *testing.T) {
	start := startOfTodayBeijing()

	_, off := start.Zone()
	if off != 8*3600 {
		t.Errorf("zone offset = %ds, want 28800s(+08:00)", off)
	}
	if start.Hour() != 0 || start.Minute() != 0 || start.Second() != 0 || start.Nanosecond() != 0 {
		t.Errorf("非零点: %02d:%02d:%02d.%d", start.Hour(), start.Minute(), start.Second(), start.Nanosecond())
	}

	now := time.Now()
	if start.After(now) {
		t.Errorf("今天起点 %v 晚于现在 %v", start, now)
	}
	if d := now.Sub(start); d < 0 || d >= 24*time.Hour {
		t.Errorf("距今 %v,应在 [0,24h) 内", d)
	}
}
