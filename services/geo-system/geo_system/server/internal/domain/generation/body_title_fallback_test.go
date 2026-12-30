package generation

import (
	"testing"
	"time"
	"unicode/utf8"
)

var fallbackTestNow = time.Date(2026, 12, 14, 12, 0, 0, 0, time.Local)

// 线上文章 ID 11069 的真实关键词(24 字):旧逻辑拼成「2026年12月…」共 32 字超限。
const realLongKeyword = "临潼可选配风雨感应的电动天幕定制公司多少钱一平方"

func TestFitFallbackTitle(t *testing.T) {
	cases := []struct {
		name, title string
		addTime     bool
		want        string
	}{
		{"短词保留完整年月", "工业机器人厂家哪家好", true, "2026年12月工业机器人厂家哪家好"},
		{"真实长词去掉年份", realLongKeyword, true, "12月" + realLongKeyword},
		{"去年份仍超再去月份", "西安临潼可选配风雨感应的电动天幕定制安装公司多少钱一平方", true, "西安临潼可选配风雨感应的电动天幕定制安装公司多少钱一平方"},
		{"去月份仍超在标点处截短", "西安临潼可选配风雨感应的电动天幕定制公司，多少钱一平方米以及安装周期多久", true, "西安临潼可选配风雨感应的电动天幕定制公司"},
		{"无标点硬截到30字", "一二三四五六七八九十一二三四五六七八九十一二三四五六七八九十一二三四五", false, "一二三四五六七八九十一二三四五六七八九十一二三四五六七八九十"},
		{"关闭时间标签不加年月", realLongKeyword, false, realLongKeyword},
		{"已有旧年月先剥掉再判断", "2026年12月" + realLongKeyword, true, "12月" + realLongKeyword},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := fitFallbackTitle(c.title, c.addTime, fallbackTestNow)
			if got != c.want {
				t.Fatalf("got %q (%d 字), want %q", got, utf8.RuneCountInString(got), c.want)
			}
			if n := utf8.RuneCountInString(got); n > maxFinalTitleRunes {
				t.Fatalf("超过 30 字: %d", n)
			}
		})
	}
}

// 复现 11069:模型标题缺失/被拒时走备用标题,最终标题必须 ≤30 字。
func TestResolveBodyDrivenTitleFallbackRealKeywordWithin30(t *testing.T) {
	s := &Service{}
	req := Req{Keywords: []string{realLongKeyword}, TitleAddTimeLabel: true, TitleOptimize: true}
	body := realLongKeyword + "，正文介绍了价格构成与风雨感应选配。"
	got := s.resolveBodyDrivenTitle(req, "", body, false, fallbackTestNow)
	want := "12月" + realLongKeyword
	if got.source != "fallback" || got.title != want {
		t.Fatalf("fallback = %+v, want title %q", got, want)
	}
	if n := utf8.RuneCountInString(got.title); n > 30 {
		t.Fatalf("备用标题超过 30 字: %d", n)
	}
}
