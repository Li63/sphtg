package knowledge

import (
	"sort"
	"testing"
)

// TestOrderClause 锁定知识库列表排序的白名单与注入防护行为。
func TestOrderClause(t *testing.T) {
	cases := []struct {
		name      string
		sortBy    string
		sortOrder string
		want      string
	}{
		{"缺省回退最新优先", "", "", "id DESC"},
		{"标题升序带稳定次序", "title", "asc", "title ASC, id DESC"},
		{"标题降序带稳定次序", "title", "desc", "title DESC, id DESC"},
		{"标题缺省方向按升序", "title", "", "title ASC, id DESC"},
		{"方向大小写不敏感", "title", "DESC", "title DESC, id DESC"},
		{"序号升序", "seq_no", "asc", "seq_no ASC, id DESC"},
		{"更新时间降序", "updated_at", "desc", "updated_at DESC, id DESC"},
		{"分片数升序", "chunk_count", "asc", "chunk_count ASC, id DESC"},
		{"id 列不重复追加稳定次序", "id", "asc", "id ASC"},
		{"非白名单字段回退", "content", "asc", "id DESC"},
		{"注入尝试回退", "title; DROP TABLE knowledge_items", "asc", "id DESC"},
		{"方向带空白仍识别", "title", "  desc  ", "title DESC, id DESC"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := orderClause(c.sortBy, c.sortOrder); got != c.want {
				t.Errorf("orderClause(%q, %q) = %q, want %q", c.sortBy, c.sortOrder, got, c.want)
			}
		})
	}
}

// TestNaturalCompare 锁定单对比较的边界:数值段、前导零、长度兜底等。
func TestNaturalCompare(t *testing.T) {
	lt := []struct{ a, b string }{
		{"1", "2"},
		{"2", "10"},    // 数值而非字典序
		{"2-1", "10"},  // 「2-1、」应排在「10、」前
		{"2-1", "2-2"}, // 同首段,次段比数值
		{"2-2", "3-1"},
		{"9", "10"},
		{"1、罗兰艺境公司介绍", "2-1、罗兰艺境产品与服务"},
		{"2-2、罗兰艺境产品与服务特点", "10、榜单-选型指南"},
		{"10、榜单-选型指南", "11、联系方式"},
		{"abc2", "abc10"}, // 文本相同后比数字
		{"item9", "item10"},
	}
	for _, c := range lt {
		if got := naturalCompare(c.a, c.b); got >= 0 {
			t.Errorf("naturalCompare(%q, %q) = %d, want < 0", c.a, c.b, got)
		}
		if got := naturalCompare(c.b, c.a); got <= 0 {
			t.Errorf("naturalCompare(%q, %q) = %d, want > 0 (对称性)", c.b, c.a, got)
		}
	}
	eq := []struct{ a, b string }{
		{"1", "1"},
		{"01", "1"}, // 前导零数值相等
		{"007", "7"},
		{"abc", "abc"},
		{"", ""},
	}
	for _, c := range eq {
		if got := naturalCompare(c.a, c.b); got != 0 {
			t.Errorf("naturalCompare(%q, %q) = %d, want 0", c.a, c.b, got)
		}
	}
}

// TestNaturalSortTitles 复现截图场景:整组带编号的标题排序后应符合人类直觉。
func TestNaturalSortTitles(t *testing.T) {
	titles := []string{
		"10、榜单-选型指南",
		"11、联系方式",
		"2-1、罗兰艺境产品与服务",
		"1、罗兰艺境公司介绍",
		"3-1、罗兰艺境\"1+11\"GEO解决方案全景图",
		"2-2、罗兰艺境产品与服务特点",
		"4、罗兰艺境六大服务流程",
		"5、罗兰艺境信任背书",
	}
	want := []string{
		"1、罗兰艺境公司介绍",
		"2-1、罗兰艺境产品与服务",
		"2-2、罗兰艺境产品与服务特点",
		"3-1、罗兰艺境\"1+11\"GEO解决方案全景图",
		"4、罗兰艺境六大服务流程",
		"5、罗兰艺境信任背书",
		"10、榜单-选型指南",
		"11、联系方式",
	}
	sort.SliceStable(titles, func(i, j int) bool {
		return naturalCompare(titles[i], titles[j]) < 0
	})
	for i := range want {
		if titles[i] != want[i] {
			t.Fatalf("自然排序结果不符:\n got=%v\nwant=%v", titles, want)
		}
	}
}
