package selfmedia

import (
	"testing"

	"github.com/yuanxujie/geo-system/internal/domain/publish"
)

// interleaveByPlatform 是平台轮询发布的排序核心。这些用例验证:一批 pending 记录按「一个平台
// 一篇、换到下一个平台一篇」交错重排,且不受历史发布污染(污染防护由外层 created_at 锚点把
// processed 归零表达,这里用「processed 传什么值 → 排成什么序」覆盖锚点前后的两种输入)。

func rr(id, tenant int64, platform string) publish.Record {
	return publish.Record{ID: id, TenantID: tenant, PlatformCode: platform}
}

func idsOf(recs []publish.Record) []int64 {
	out := make([]int64, len(recs))
	for i := range recs {
		out[i] = recs[i].ID
	}
	return out
}

func sameIDs(a, b []int64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// 首轮(各平台已处理数 0):P1[a1,a2,a3] + P2[b1,b2],FIFO 输入 → 交错 a1,b1,a2,b2,a3。
func TestInterleaveByPlatform_FirstRoundInterleaves(t *testing.T) {
	recs := []publish.Record{
		rr(1, 7, "toutiao"), rr(2, 7, "toutiao"), rr(3, 7, "toutiao"),
		rr(4, 7, "baijiahao"), rr(5, 7, "baijiahao"),
	}
	interleaveByPlatform(recs, nil)
	if got := idsOf(recs); !sameIDs(got, []int64{1, 4, 2, 5, 3}) {
		t.Fatalf("首轮轮询序错: got %v want [1 4 2 5 3]", got)
	}
}

// 跨轮次:上一轮 P1 已发 1 篇(a1 离开 pending),本批 [a2,a3,b1,b2] + processed{P1:1}
// → 该换 P2:b1 排第一。
func TestInterleaveByPlatform_CrossRoundUsesProcessed(t *testing.T) {
	recs := []publish.Record{
		rr(2, 7, "toutiao"), rr(3, 7, "toutiao"),
		rr(4, 7, "baijiahao"), rr(5, 7, "baijiahao"),
	}
	processed := map[int64]map[string]int64{7: {"toutiao": 1}}
	interleaveByPlatform(recs, processed)
	if got := idsOf(recs); !sameIDs(got, []int64{4, 2, 5, 3}) {
		t.Fatalf("跨轮次应先发未轮到的平台: got %v want [4 2 5 3]", got)
	}
}

// 历史污染对照:若 processed 被历史大值污染(P1 历史 500 篇),P1 的 pending 会被永久压到 P2 之后
// (退化成「追平历史」而非轮询)。此用例锁定「为什么外层必须用 created_at 锚点把历史清零」——
// 同一批记录,processed 归零(锚点后)得交错序,processed 带历史得退化序,两者必须不同。
func TestInterleaveByPlatform_HistoryPollutionDegrades(t *testing.T) {
	mk := func() []publish.Record {
		return []publish.Record{
			rr(1, 7, "toutiao"), rr(2, 7, "toutiao"),
			rr(3, 7, "baijiahao"), rr(4, 7, "baijiahao"),
		}
	}
	clean := mk()
	interleaveByPlatform(clean, nil) // 锚点后:P1/P2 都 0
	if got := idsOf(clean); !sameIDs(got, []int64{1, 3, 2, 4}) {
		t.Fatalf("归零应交错: got %v want [1 3 2 4]", got)
	}
	polluted := mk()
	interleaveByPlatform(polluted, map[int64]map[string]int64{7: {"toutiao": 500}})
	if got := idsOf(polluted); !sameIDs(got, []int64{3, 4, 1, 2}) {
		t.Fatalf("历史污染会把老平台压到最后(证明锚点必要): got %v want [3 4 1 2]", got)
	}
}

// 多租户互不干扰:各租户在自己的记录内轮询,按租户聚合。
func TestInterleaveByPlatform_MultiTenantIndependent(t *testing.T) {
	// 输入按 updated_at 交错混排;t7 有 P1 两条+P2 一条,t9 有 P1/P2 各一条。
	recs := []publish.Record{
		rr(71, 7, "toutiao"), rr(91, 9, "toutiao"),
		rr(72, 7, "baijiahao"), rr(92, 9, "baijiahao"),
		rr(73, 7, "toutiao"),
	}
	interleaveByPlatform(recs, nil)
	// t7: 71(P1#0),72(P2#0),73(P1#1) → 71,72,73;t9: 91,92。租户聚合(7 在 9 前)。
	if got := idsOf(recs); !sameIDs(got, []int64{71, 72, 73, 91, 92}) {
		t.Fatalf("多租户轮询序错: got %v want [71 72 73 91 92]", got)
	}
}

// 单平台不受影响:全 P1 → 保持 FIFO,不交错(没有别的平台可换)。
func TestInterleaveByPlatform_SinglePlatformKeepsFIFO(t *testing.T) {
	recs := []publish.Record{
		rr(1, 7, "toutiao"), rr(2, 7, "toutiao"), rr(3, 7, "toutiao"),
	}
	interleaveByPlatform(recs, nil)
	if got := idsOf(recs); !sameIDs(got, []int64{1, 2, 3}) {
		t.Fatalf("单平台应保持 FIFO: got %v want [1 2 3]", got)
	}
}

// 少于两条:直接返回不 panic。
func TestInterleaveByPlatform_Trivial(t *testing.T) {
	interleaveByPlatform(nil, nil)
	one := []publish.Record{rr(1, 7, "toutiao")}
	interleaveByPlatform(one, nil)
	if got := idsOf(one); !sameIDs(got, []int64{1}) {
		t.Fatalf("单条应原样: got %v", got)
	}
}
