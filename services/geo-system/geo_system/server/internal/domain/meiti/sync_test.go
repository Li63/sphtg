package meiti

import (
	"testing"
)

// TestMapResourceStatus 钉住上游 status 的映射语义:显式 0(暂停)/-1(删除)必须保留,
// 缺失/异常值按 1(正常)兜底。旧逻辑曾把 0 无条件归一成 1,导致上游明示暂停的资源
// 在本地恒为"正常"照常展示可下单;本测试防止回归。
func TestMapResourceStatus(t *testing.T) {
	cases := []struct {
		name string
		raw  map[string]any
		want int
	}{
		{"字段缺失默认正常", map[string]any{"id": float64(1), "name": "媒体A"}, 1},
		{"显式nil默认正常", map[string]any{"status": nil}, 1},
		{"数字1正常", map[string]any{"status": float64(1)}, 1},
		{"数字0保留为暂停", map[string]any{"status": float64(0)}, 0},
		{"字符串0保留为暂停", map[string]any{"status": "0"}, 0},
		{"数字-1保留为删除", map[string]any{"status": float64(-1)}, -1},
		{"字符串-1保留为删除", map[string]any{"status": "-1"}, -1},
		{"空串视同缺失", map[string]any{"status": ""}, 1},
		{"异常值兜底正常防误下架", map[string]any{"status": "abc"}, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := mapResource(ModelNews, tc.raw)
			if r.Status != tc.want {
				t.Errorf("status=%v 映射为 %d, 期望 %d", tc.raw["status"], r.Status, tc.want)
			}
		})
	}
}

// TestMapResourceFetchedAt 差量下架(PurgeStale)依赖每次 upsert 都刷新 fetched_at,
// 钉住 mapResource 必须给 FetchedAt 赋值,防止日后改动导致全量同步后误删全表。
func TestMapResourceFetchedAt(t *testing.T) {
	r := mapResource(ModelNews, map[string]any{"id": float64(7), "name": "媒体B"})
	if r.FetchedAt == nil || r.FetchedAt.IsZero() {
		t.Fatal("mapResource 未设置 FetchedAt;PurgeStale 差量下架依赖该字段,缺失会导致同步后误删资源")
	}
}
