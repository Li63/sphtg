package handlers

import (
	"fmt"
	"math/rand"
	"testing"
)

func TestSelectBulkKeywordsCanReachBeyondFirst200(t *testing.T) {
	words := make([]string, 250)
	for i := range words {
		words[i] = fmt.Sprintf("word-%03d", i)
	}
	selected := selectBulkKeywords(
		[]bulkKeywordBucket{{gid: 11, words: words}},
		len(words), 0, "first", rand.New(rand.NewSource(42)),
	)
	if len(selected) != len(words) {
		t.Fatalf("selected %d words, want %d", len(selected), len(words))
	}
	seen := make(map[string]bool, len(selected))
	for _, item := range selected {
		if item.gid != 11 || seen[item.word] {
			t.Fatalf("unexpected group or duplicate word: %+v", item)
		}
		seen[item.word] = true
	}
	if !seen["word-249"] {
		t.Fatal("word beyond the old 200-word prefix was never selected")
	}
}

func TestSelectBulkKeywordsShufflesAgainOnlyAfterExhaustion(t *testing.T) {
	words := []string{"a", "b", "c"}
	selected := selectBulkKeywords(
		[]bulkKeywordBucket{{gid: 11, words: words}},
		8, 0, "first", rand.New(rand.NewSource(7)),
	)
	if len(selected) != 8 {
		t.Fatalf("selected %d words, want 8", len(selected))
	}
	for start := 0; start < len(selected); start += len(words) {
		end := start + len(words)
		if end > len(selected) {
			end = len(selected)
		}
		seen := make(map[string]bool)
		for _, item := range selected[start:end] {
			if seen[item.word] {
				t.Fatalf("duplicate before exhaustion in cycle %d: %+v", start/len(words), selected[start:end])
			}
			seen[item.word] = true
		}
	}
}

func TestSelectBulkKeywordsKeepsMatrixDistributionAndIndependentPools(t *testing.T) {
	groups := []bulkKeywordBucket{
		{gid: 11, words: []string{"a1", "a2"}},
		{gid: 22, words: []string{"b1", "b2", "b3"}},
	}
	selected := selectBulkKeywords(groups, 10, 0, "round_robin", rand.New(rand.NewSource(11)))
	if len(selected) != 10 {
		t.Fatalf("selected %d words, want 10", len(selected))
	}
	byGroup := map[int64][]string{}
	for i, item := range selected {
		wantGID := groups[i%len(groups)].gid
		if item.gid != wantGID {
			t.Fatalf("index %d assigned group %d, want %d", i, item.gid, wantGID)
		}
		byGroup[item.gid] = append(byGroup[item.gid], item.word)
	}
	for _, group := range groups {
		got := byGroup[group.gid]
		for start := 0; start < len(got); start += len(group.words) {
			end := start + len(group.words)
			if end > len(got) {
				end = len(got)
			}
			seen := make(map[string]bool)
			for _, word := range got[start:end] {
				if seen[word] {
					t.Fatalf("group %d repeated %q before exhausting its own pool", group.gid, word)
				}
				seen[word] = true
			}
		}
	}
}

func TestSelectBulkKeywordsLegacyPerGroupCount(t *testing.T) {
	groups := []bulkKeywordBucket{
		{gid: 11, words: []string{"a1", "a2", "a3", "a4"}},
		{gid: 22, words: []string{"b1", "b2"}},
	}
	selected := selectBulkKeywords(groups, 0, 3, "first", rand.New(rand.NewSource(5)))
	if len(selected) != 5 {
		t.Fatalf("selected %d words, want min(3,4)+min(3,2)=5", len(selected))
	}
	counts := map[int64]int{}
	seen := map[int64]map[string]bool{}
	for _, item := range selected {
		if seen[item.gid] == nil {
			seen[item.gid] = map[string]bool{}
		}
		if seen[item.gid][item.word] {
			t.Fatalf("legacy selection repeated word in group %d: %q", item.gid, item.word)
		}
		seen[item.gid][item.word] = true
		counts[item.gid]++
	}
	if counts[11] != 3 || counts[22] != 2 {
		t.Fatalf("legacy group counts=%v, want 3 and 2", counts)
	}
	// Fixed seed proves the old first-N behavior is no longer used.
	if selected[0].word == "a1" && selected[1].word == "a2" && selected[2].word == "a3" {
		t.Fatalf("legacy selection still returned the first three words: %+v", selected[:3])
	}
}
