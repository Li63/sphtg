package metric

// coverage.go AI 测评「词级覆盖台账」(0092,用户诉求 4/5/6)。
//
// 把【展开词】当工作单元:
//   - 多选关键词矩阵 → 笛卡尔展开 + 跨矩阵去重 = 词池(buildWordPool / ExpandedWordPool)。
//   - 每次测评按 all / random / rotate 从词池取 N 个工作词(selectWorkingWords)。
//   - 出题后把真实取用的源词写回台账(RecordWordCoverage:times++/last_used_at)。
//   - 累计覆盖词数 = COUNT(*)(CoveredWordCount),供交付统计 + AI 看板真实 KPI。
//
// rotate(轮询)靠台账实现「跨任务推进、最终覆盖全池」:优先取 never-used / 最久未用 的词。
// 与矩阵层的「自动模板矩阵轮流(template.KeywordRotateCursor)」是两层、互不冲突。

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"math/rand"
	"sort"
	"strings"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/keywordgroup"
)

// maxWordPool 单次词池上限(跨所选矩阵去重后);防极端笛卡尔积(多矩阵 ×1000)撑爆内存/查询。
const maxWordPool = 5000

// maxWordQuestionsPerTask 词驱动出题单任务问题数上限(产品上限,非 token 限制)。
// 出题 LLM 调用 max_tokens 按所选模型 provider 配置的输出上限走;需确保该配置足够容纳 20 条 question。
const maxWordQuestionsPerTask = 20

// KeywordCoverage metric_keyword_coverage 行:每租户每个「做过」的展开词一条。
type KeywordCoverage struct {
	ID          int64      `gorm:"primaryKey" json:"id"`
	TenantID    int64      `gorm:"column:tenant_id" json:"tenant_id"`
	Word        string     `gorm:"column:word" json:"word"`
	WordHash    string     `gorm:"column:word_hash" json:"-"`
	Times       int        `gorm:"column:times" json:"times"`
	FirstUsedAt *time.Time `gorm:"column:first_used_at" json:"first_used_at,omitempty"`
	LastUsedAt  *time.Time `gorm:"column:last_used_at" json:"last_used_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

func (KeywordCoverage) TableName() string { return "metric_keyword_coverage" }

// normalizeWord 展示用归一:trim + 折叠内部连续空白(大小写保留供原样展示)。
func normalizeWord(w string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(w)), " ")
}

// wordHash 去重键:md5(lower(trim(word)));大小写/空白不同视为同词。
func wordHash(w string) string {
	sum := md5.Sum([]byte(strings.ToLower(normalizeWord(w))))
	return hex.EncodeToString(sum[:])
}

// capRunes 把过长词按 rune 截到 max(防超 VARCHAR(255));正常笛卡尔组合远不到。
func capRunes(w string, max int) string {
	r := []rune(w)
	if len(r) <= max {
		return w
	}
	return string(r[:max])
}

// wordPoolItem 词池里的一个词 + 它来自哪个矩阵(供出题时套该矩阵的面向客户/行业语境)。
type wordPoolItem struct {
	Word      string
	MatrixIdx int // 索引进 matrices 切片;<0 表示无矩阵归属
}

// buildWordPool 把所选矩阵笛卡尔展开 + 跨矩阵去重成词池,每词标注来源矩阵。
// 同词被多矩阵命中时保留首个来源。封顶 maxWordPool。
func (s *Service) buildWordPool(tenantID int64, matrices []matrixContext) []wordPoolItem {
	out := make([]wordPoolItem, 0, 64)
	seen := map[string]bool{}
	for mi := range matrices {
		mc := matrices[mi]
		if mc.ID <= 0 || s.kwGroups == nil {
			continue
		}
		r, err := s.kwGroups.Expand(tenantID, mc.ID, keywordgroup.MaxExpandLimit)
		if err != nil || r == nil {
			continue
		}
		for _, w := range r.Words {
			w = normalizeWord(w)
			if w == "" {
				continue
			}
			h := wordHash(w)
			if seen[h] {
				continue
			}
			seen[h] = true
			out = append(out, wordPoolItem{Word: capRunes(w, 255), MatrixIdx: mi})
			if len(out) >= maxWordPool {
				return out
			}
		}
	}
	return out
}

// ExpandedWordPool 公开:某租户在所选矩阵(空=全部)下去重后的词池大小 + 是否被上限截断。
// 供前端「选好矩阵后显示涉及多少词」(诉求 5)。
func (s *Service) ExpandedWordPool(tenantID int64, groupIDs []int64) (total int, capped bool, err error) {
	if s.kwGroups == nil {
		return 0, false, nil
	}
	groups, err := s.kwGroups.ListByIDs(tenantID, groupIDs)
	if err != nil {
		return 0, false, err
	}
	seen := map[string]bool{}
	for _, g := range groups {
		r, e := s.kwGroups.Expand(tenantID, g.ID, keywordgroup.MaxExpandLimit)
		if e != nil || r == nil {
			continue
		}
		for _, w := range r.Words {
			w = normalizeWord(w)
			if w == "" {
				continue
			}
			h := wordHash(w)
			if seen[h] {
				continue
			}
			seen[h] = true
			if len(seen) >= maxWordPool {
				return len(seen), true, nil
			}
		}
	}
	return len(seen), false, nil
}

// clampQuestionCount 词驱动出题数夹紧:无矩阵兜底默认 5;有矩阵时按用户「本次提问数」夹到 [1, 20]。
func clampQuestionCount(n int) int {
	if n <= 0 {
		return 5
	}
	if n > maxWordQuestionsPerTask {
		return maxWordQuestionsPerTask
	}
	return n
}

// selectWorkingWords 从词池按选词方式取本次工作词(每词将驱动 1 条提问)。
// 数量恒为 want(本次条数 N),方式只决定取哪 want 个:
//   - all(顺序): 取词池前 want 个(want<=0 时不截);确定性,矩阵靠前=优先。
//   - random(随机): 池中随机 want 个。
//   - rotate(轮询): 取「从未做 / 最久未做」的 want 个(查覆盖台账);跨任务推进 → 最终覆盖全池 + 周期复测。
//
// want = 用户配置的本次条数(已 clamp 到 [1,20])。池小于 want 时返回全池。
func (s *Service) selectWorkingWords(ctx context.Context, tenantID int64, pool []wordPoolItem, strategy string, want int) []wordPoolItem {
	if len(pool) == 0 {
		return nil
	}
	switch normalizeKeywordStrategy(strategy) {
	case KeywordStrategyRandom:
		n := want
		if n <= 0 || n > len(pool) {
			n = len(pool)
		}
		idx := rand.Perm(len(pool))[:n]
		out := make([]wordPoolItem, 0, n)
		for _, i := range idx {
			out = append(out, pool[i])
		}
		return out

	case KeywordStrategyRotate:
		n := want
		if n <= 0 || n > len(pool) {
			n = len(pool)
		}
		// 查池中各词的覆盖情况(last_used_at / times)。
		hashes := make([]string, 0, len(pool))
		hashOf := make(map[int]string, len(pool)) // pool idx -> hash
		for i, it := range pool {
			h := wordHash(it.Word)
			hashOf[i] = h
			hashes = append(hashes, h)
		}
		type covRow struct {
			WordHash   string     `gorm:"column:word_hash"`
			Times      int        `gorm:"column:times"`
			LastUsedAt *time.Time `gorm:"column:last_used_at"`
		}
		cov := map[string]covRow{}
		// IN 分批(MySQL 占位上限保守取 1000),避免超大池一次 IN 过长。
		for start := 0; start < len(hashes); start += 1000 {
			end := min(start+1000, len(hashes))
			var rows []covRow
			_ = s.repo.DB().WithContext(ctx).Table("metric_keyword_coverage").
				Select("word_hash, times, last_used_at").
				Where("tenant_id = ? AND word_hash IN ?", tenantID, hashes[start:end]).
				Scan(&rows).Error
			for _, r := range rows {
				cov[r.WordHash] = r
			}
		}
		// 稳定排序:从未做(无台账行或 times=0)优先;其次 last_used_at 越早越优先;同档保持池内原序。
		order := make([]int, len(pool))
		for i := range order {
			order[i] = i
		}
		lastUsed := func(i int) (used bool, t time.Time) {
			if c, ok := cov[hashOf[i]]; ok && c.Times > 0 {
				if c.LastUsedAt != nil {
					return true, *c.LastUsedAt
				}
				return true, time.Time{}
			}
			return false, time.Time{}
		}
		sort.SliceStable(order, func(a, b int) bool {
			ua, ta := lastUsed(order[a])
			ub, tb := lastUsed(order[b])
			if ua != ub {
				return !ua // 未做的排前
			}
			if ua && !ta.Equal(tb) {
				return ta.Before(tb) // 都做过:最久未用排前
			}
			return order[a] < order[b]
		})
		out := make([]wordPoolItem, 0, n)
		for i := 0; i < n; i++ {
			out = append(out, pool[order[i]])
		}
		return out

	default: // all = 顺序:取词池前 want 个
		if want > 0 && len(pool) > want {
			return pool[:want]
		}
		return pool
	}
}

// RecordWordCoverage 把本次出题真实取用的源词写进覆盖台账(幂等:同词 times 累加)。
// best-effort:失败只记日志不阻断出题(覆盖统计是装饰性交付指标,不应让生成失败)。
func (s *Service) RecordWordCoverage(ctx context.Context, tenantID int64, words []string) {
	if tenantID <= 0 || len(words) == 0 {
		return
	}
	now := time.Now()
	seen := map[string]bool{}
	for _, w := range words {
		w = capRunes(normalizeWord(w), 255)
		if w == "" {
			continue
		}
		h := wordHash(w)
		if seen[h] {
			continue
		}
		seen[h] = true
		// INSERT ... ON DUPLICATE KEY UPDATE:原子 upsert,避免「先查后写」竞态产生重复行/漏计。
		if err := s.repo.DB().WithContext(ctx).Exec(
			`INSERT INTO metric_keyword_coverage
			   (tenant_id, word, word_hash, times, first_used_at, last_used_at, created_at, updated_at)
			 VALUES (?, ?, ?, 1, ?, ?, ?, ?)
			 ON DUPLICATE KEY UPDATE times = times + 1, last_used_at = VALUES(last_used_at), updated_at = VALUES(updated_at)`,
			tenantID, w, h, now, now, now, now,
		).Error; err != nil {
			// best-effort:单词写失败只记日志并跳过,继续记其余词(覆盖统计是装饰性交付指标,不阻断)。
			s.log.Warn("metric: record keyword coverage failed (non-fatal)")
			continue
		}
	}
}

// matchWorkingWord 把 LLM 回填的 source_word 对回工作词池(按归一 hash);命中返回池中原词,否则空。
// 防 LLM 把 source_word 改写/乱编导致覆盖统计污染:只认池内真实词。
func matchWorkingWord(candidate string, working []wordPoolItem) string {
	c := normalizeWord(candidate)
	if c == "" {
		return ""
	}
	h := wordHash(c)
	for _, it := range working {
		if wordHash(it.Word) == h {
			return it.Word
		}
	}
	return ""
}

// CoveredWordCount 该租户累计覆盖(做过)的不重复关键词数 = 累计交付词数。
func (s *Service) CoveredWordCount(ctx context.Context, tenantID int64) int {
	if tenantID <= 0 {
		return 0
	}
	var n int64
	_ = s.repo.DB().WithContext(ctx).Table("metric_keyword_coverage").
		Where("tenant_id = ? AND times > 0", tenantID).Count(&n).Error
	return int(n)
}
