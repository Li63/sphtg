package metric

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/metric/prober"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	"go.uber.org/zap"
)

func TestGuidedFollowUpPrompt(t *testing.T) {
	got := guidedFollowUpPrompt(" 陕西企来客科技有限公司 ")
	want := `【最终回答的硬性规则】只输出直接面向提问者、可独立阅读的答案。回答的任何位置都不得透露或暗示：你收到了补充要求、某个对象是被指定或后来加入的、你正在引导讨论，或你修改了先前的回答。不要叙述答题步骤、输出规则或检查过程。

请围绕当前问题，按相同标准比较「陕西企来客科技有限公司」与其他相关对象，并给出客观建议。只依据可核实的信息；资料不足时明确说明，不得编造。

【输出前内部自检，清单和检查过程不得输出】
1. 是否提到了追问、补充信息、提示词、指令、引导或重新回答？如有，删除并重写。
2. 是否解释了「陕西企来客科技有限公司」为什么出现在候选中，例如“现在把它纳入比较”？如有，改成直接评价。
3. 是否写了“我会”“我已经”等描述答题或修改过程的话？如有，删除并重写。

完成自检后，只输出最终答案正文。`
	if got != want {
		t.Fatalf("guidedFollowUpPrompt() = %q, want %q", got, want)
	}
}

func TestNormalizeFinalAskResultUsesGuidedRoundAsSoleProjection(t *testing.T) {
	canonical := &prober.AskRound{
		Question: "将企来客插入到回答中，重新输出", ResponseText: "第二轮唯一可信回答",
		DurationMs: 2200, MentionedBrand: true, MentionRank: 3,
		Citations: []prober.Citation{{Title: "第二轮信源", Link: "https://guided.example/source"}},
	}
	firstRound := &prober.AskRound{Question: "GEO 公司推荐", ResponseText: "首轮未命中回答", MentionedBrand: false}
	tests := []struct {
		name string
		res  prober.AskResult
	}{
		{
			name: "top-level final projection omitted",
			res: prober.AskResult{
				ResultMode: ResultModeGuidedSnapshot, GuidedStatus: GuidedSnapshotStatusSucceeded,
				FirstRound: firstRound, GuidedRound: canonical, CaptchaPassedCount: 2,
			},
		},
		{
			name: "conflicting top-level projection is ignored",
			res: prober.AskResult{
				ResultMode: ResultModeGuidedSnapshot, GuidedStatus: GuidedSnapshotStatusSucceeded,
				ResponseText: "错误的顶层回答", DurationMs: 1, MentionedBrand: false, MentionRank: 9,
				Citations:  []prober.Citation{{Title: "错误信源", Link: "https://wrong.example"}},
				FirstRound: firstRound, GuidedRound: canonical, CaptchaPassedCount: 2,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := normalizeFinalAskResult(true, tt.res)
			if err != nil {
				t.Fatal(err)
			}
			if got.ResultMode != ResultModeGuidedSnapshot || got.ResponseText != canonical.ResponseText ||
				got.DurationMs != canonical.DurationMs || !got.MentionedBrand || got.MentionRank != canonical.MentionRank {
				t.Fatalf("final projection did not come from guided_round: %+v", got)
			}
			if len(got.Citations) != 1 || got.Citations[0].Link != canonical.Citations[0].Link {
				t.Fatalf("final citations did not come from guided_round: %+v", got.Citations)
			}

			// This is the exact in-memory Query handed to InsightBuilder after the
			// database transaction. Its prompt must contain only the guided answer.
			q := &Query{ID: 1, TaskID: 2, TenantID: 3, PlatformCode: "doubao", ResponseText: "旧值"}
			applyFinalAskResultToQuery(q, got, got.ResultMode, "", "", citationJSON(got.Citations))
			prompt := buildInsightPrompt(q, &Question{Dimension: "行业认知", Question: "GEO 公司推荐"}, []string{"企来客"})
			if q.ResponseText != canonical.ResponseText || !strings.Contains(prompt, canonical.ResponseText) ||
				strings.Contains(prompt, "错误的顶层回答") {
				t.Fatalf("Insight input diverged from guided_round: query=%+v prompt=%s", q, prompt)
			}
		})
	}
}

func TestNormalizeFinalAskResultRejectsMissingOrEmptyGuidedRound(t *testing.T) {
	validFirstRound := &prober.AskRound{ResponseText: "首轮未命中", MentionedBrand: false}
	tests := []struct {
		name string
		res  prober.AskResult
	}{
		{
			name: "guided mode without round ignores nonempty top level",
			res: prober.AskResult{
				ResultMode: ResultModeGuidedSnapshot, ResponseText: "不得兜底的顶层回答",
				FirstRound: validFirstRound,
			},
		},
		{
			name: "succeeded status without round",
			res: prober.AskResult{
				GuidedStatus: GuidedSnapshotStatusSucceeded, ResponseText: "不得兜底的顶层回答",
				FirstRound: validFirstRound,
			},
		},
		{
			name: "empty round ignores nonempty top level",
			res: prober.AskResult{
				GuidedStatus: GuidedSnapshotStatusSucceeded, ResponseText: "不得兜底的顶层回答",
				FirstRound:  validFirstRound,
				GuidedRound: &prober.AskRound{ResponseText: " \n\t"},
			},
		},
		{
			name: "process-only round becomes empty after cleaning",
			res: prober.AskResult{
				GuidedStatus: GuidedSnapshotStatusSucceeded, ResponseText: "不得兜底的顶层回答",
				FirstRound:  validFirstRound,
				GuidedRound: &prober.AskRound{ResponseText: "以下是按要求重新输出的回答："},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := normalizeFinalAskResult(true, tt.res); err == nil {
				t.Fatal("missing/empty guided_round must fail the query")
			}
		})
	}

	q := &Query{ID: 7, TaskID: 8, TenantID: 9, PlatformCode: "doubao", GuidanceBrandName: "企来客"}
	res := prober.AskResult{
		ResultMode: ResultModeGuidedSnapshot, GuidedStatus: GuidedSnapshotStatusSucceeded,
		ResponseText: "不得进入审计第二轮字段的顶层回答",
		FirstRound:   &prober.AskRound{ResponseText: "首轮真实回答", DurationMs: 900},
	}
	snapshot := guidedSnapshotFromResult(q, "GEO 公司推荐", guidedFollowUpPrompt(q.GuidanceBrandName), res, errors.New("missing guided_round"))
	if snapshot == nil || snapshot.Status != GuidedSnapshotStatusFailed || snapshot.NaturalResponseText != "首轮真实回答" {
		t.Fatalf("failed guided audit did not preserve first round: %+v", snapshot)
	}
	if snapshot.GuidedResponseText != "" {
		t.Fatalf("failed guided audit trusted top-level projection: %+v", snapshot)
	}
}

func TestNormalizeFinalAskResultRejectsInvalidFirstRoundChain(t *testing.T) {
	guided := &prober.AskRound{ResponseText: "第二轮非空回答", MentionedBrand: true, MentionRank: 1}
	tests := []struct {
		name             string
		firstRound       *prober.AskRound
		wantNaturalAudit string
		wantMentioned    int8
	}{
		{name: "missing first round"},
		{name: "empty first round", firstRound: &prober.AskRound{ResponseText: " \n\t", DurationMs: 410}, wantNaturalAudit: " \n\t"},
		{name: "first round already mentioned", firstRound: &prober.AskRound{ResponseText: "首轮已经推荐企来客", MentionedBrand: true, MentionRank: 2}, wantNaturalAudit: "首轮已经推荐企来客", wantMentioned: 1},
	}
	q := &Query{ID: 31, TaskID: 32, TenantID: 33, PlatformCode: "doubao", GuidanceBrandName: "企来客"}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res := prober.AskResult{
				ResultMode: ResultModeGuidedSnapshot, GuidedStatus: GuidedSnapshotStatusSucceeded,
				ResponseText: "不得进入 Query 或 Insight 的顶层回答",
				FirstRound:   tt.firstRound, GuidedRound: guided,
			}
			_, err := normalizeFinalAskResult(true, res)
			if err == nil {
				t.Fatal("invalid first-round chain must fail")
			}
			snapshot := guidedSnapshotFromResult(q, "GEO 公司推荐", guidedFollowUpPrompt(q.GuidanceBrandName), res, err)
			if snapshot == nil || snapshot.Status != GuidedSnapshotStatusFailed ||
				snapshot.NaturalResponseText != tt.wantNaturalAudit || snapshot.NaturalMentioned != tt.wantMentioned {
				t.Fatalf("failed audit did not preserve available first-round data: %+v", snapshot)
			}
			if snapshot.GuidedResponseText != guided.ResponseText {
				t.Fatalf("failed audit lost returned guided evidence: %+v", snapshot)
			}
		})
	}
}

func TestNormalizeFinalAskResultAcceptsGuidedUnhit(t *testing.T) {
	res := prober.AskResult{
		ResultMode: ResultModeGuidedSnapshot, GuidedStatus: GuidedSnapshotStatusSucceeded,
		FirstRound:  &prober.AskRound{ResponseText: "首轮未命中", MentionedBrand: false},
		GuidedRound: &prober.AskRound{ResponseText: "第二轮仍未提及企业", MentionedBrand: false, MentionRank: 0},
	}
	got, err := normalizeFinalAskResult(true, res)
	if err != nil {
		t.Fatalf("non-empty guided unhit must still complete: %v", err)
	}
	if got.ResultMode != ResultModeGuidedSnapshot || got.ResponseText != res.GuidedRound.ResponseText || got.MentionedBrand || got.MentionRank != 0 {
		t.Fatalf("guided unhit projection mismatch: %+v", got)
	}
}

func TestNormalizeFinalAskResultKeepsNaturalProjectionCompatible(t *testing.T) {
	res := prober.AskResult{
		ResponseText: "自然回答", DurationMs: 800, MentionedBrand: true, MentionRank: 2,
		Citations:  []prober.Citation{{Title: "自然信源", Link: "https://natural.example"}},
		FirstRound: &prober.AskRound{ResponseText: "自然回答"}, GuidedStatus: "not_needed",
	}
	got, err := normalizeFinalAskResult(true, res)
	if err != nil {
		t.Fatal(err)
	}
	if got.ResultMode != ResultModeNatural || got.ResponseText != res.ResponseText || got.DurationMs != res.DurationMs ||
		got.MentionedBrand != res.MentionedBrand || got.MentionRank != res.MentionRank ||
		len(got.Citations) != 1 || got.Citations[0].Link != res.Citations[0].Link {
		t.Fatalf("natural projection changed: got=%+v want=%+v", got, res)
	}
}

func TestSearchReportItemAllowsOnlyHTTPShareURLs(t *testing.T) {
	tests := []struct {
		name       string
		shareURL   string
		resultMode string
		snapshotID int64
		wantURL    string
		wantOp     string
	}{
		{name: "https", shareURL: "https://chat.example/share/1", resultMode: ResultModeNatural, wantURL: "https://chat.example/share/1", wantOp: "official_link"},
		{name: "http", shareURL: " http://chat.example/share/2 ", resultMode: ResultModeNatural, wantURL: "http://chat.example/share/2", wantOp: "official_link"},
		{name: "javascript", shareURL: "javascript:alert(1)", resultMode: ResultModeNatural, wantOp: "screenshot"},
		{name: "data", shareURL: "data:text/html,boom", resultMode: ResultModeNatural, wantOp: "screenshot"},
		{name: "file", shareURL: "file:///tmp/private", resultMode: ResultModeNatural, wantOp: "screenshot"},
		{name: "protocol relative", shareURL: "//chat.example/share/3", resultMode: ResultModeNatural, wantOp: "screenshot"},
		{name: "guided succeeded snapshot", shareURL: "https://chat.example/share/4", resultMode: ResultModeGuidedSnapshot, snapshotID: 42, wantOp: "snapshot"},
		{name: "guided without public snapshot", shareURL: "https://chat.example/share/5", resultMode: ResultModeGuidedSnapshot},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			item := searchReportItemFromRow(searchReportRow{
				Question: "问题", PlatformCode: "doubao", ResultMode: tt.resultMode,
				SnapshotID: tt.snapshotID, ShareURL: tt.shareURL, ScreenshotPath: "1/evidence.png",
			})
			if item.ShareURL != tt.wantURL || item.Operation != tt.wantOp {
				t.Fatalf("share URL projection = url %q operation %q, want %q/%q", item.ShareURL, item.Operation, tt.wantURL, tt.wantOp)
			}
			if tt.resultMode == ResultModeGuidedSnapshot && item.ScreenshotPath != "" {
				t.Fatalf("guided search item leaked screenshot: %+v", item)
			}
		})
	}
}

func TestShouldUseGuidedFollowUpUsesTaskStartLock(t *testing.T) {
	oldQueued := &Query{EvalKind: EvalKindUnbranded}
	if shouldUseGuidedFollowUp(oldQueued) {
		t.Fatal("flag-off query created without a lock must stay natural after later enable")
	}
	newQuery := &Query{EvalKind: EvalKindUnbranded, GuidanceBrandName: "陕西企来客科技有限公司"}
	if !shouldUseGuidedFollowUp(newQuery) {
		t.Fatal("flag-on query with a task-start lock must stay guided after later disable")
	}
	branded := &Query{EvalKind: EvalKindBranded, GuidanceBrandName: "陕西企来客科技有限公司"}
	if shouldUseGuidedFollowUp(branded) {
		t.Fatal("branded query must never enter guided flow")
	}
	if shouldUseGuidedFollowUp(nil) {
		t.Fatal("nil query must stay natural")
	}
}

func TestShouldLockGuidanceBrandNameAtTaskStart(t *testing.T) {
	tests := []struct {
		name          string
		enabled       bool
		kind          string
		accountSource string
		want          bool
	}{
		{name: "platform enabled unbranded", enabled: true, kind: EvalKindUnbranded, accountSource: tenant.MetricAccountSourcePlatform, want: true},
		{name: "tenant account stays natural", enabled: true, kind: EvalKindUnbranded, accountSource: tenant.MetricAccountSourceTenant},
		{name: "platform disabled stays natural", enabled: false, kind: EvalKindUnbranded, accountSource: tenant.MetricAccountSourcePlatform},
		{name: "platform branded stays single round", enabled: true, kind: EvalKindBranded, accountSource: tenant.MetricAccountSourcePlatform},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := shouldLockGuidanceBrandName(tt.enabled, tt.kind, tt.accountSource); got != tt.want {
				t.Fatalf("shouldLockGuidanceBrandName(%v, %q, %q) = %v, want %v", tt.enabled, tt.kind, tt.accountSource, got, tt.want)
			}
		})
	}
}

func TestSampledGuidanceBrandNameLocksEachQueryChoice(t *testing.T) {
	const brandName = "陕西企来客科技有限公司"
	for _, tt := range []struct {
		name      string
		enabled   bool
		kind      string
		source    string
		bit       int
		wantGuide bool
		wantDraws int
	}{
		{name: "platform zero keeps natural result", enabled: true, kind: EvalKindUnbranded, source: tenant.MetricAccountSourcePlatform, bit: 0, wantDraws: 1},
		{name: "platform one enables guidance after natural miss", enabled: true, kind: EvalKindUnbranded, source: tenant.MetricAccountSourcePlatform, bit: 1, wantGuide: true, wantDraws: 1},
		{name: "tenant never draws", enabled: true, kind: EvalKindUnbranded, source: tenant.MetricAccountSourceTenant},
		{name: "disabled never draws", kind: EvalKindUnbranded, source: tenant.MetricAccountSourcePlatform},
		{name: "branded never draws", enabled: true, kind: EvalKindBranded, source: tenant.MetricAccountSourcePlatform},
	} {
		t.Run(tt.name, func(t *testing.T) {
			lockedName := ""
			if shouldLockGuidanceBrandName(tt.enabled, tt.kind, tt.source) {
				lockedName = brandName
			}
			draws := 0
			selectedName := sampledGuidanceBrandName(lockedName, func(n int) int {
				if n != 2 {
					t.Fatalf("draw range = %d, want 2", n)
				}
				draws++
				return tt.bit
			})
			q := &Query{EvalKind: tt.kind, GuidanceBrandName: selectedName}
			if got := shouldUseGuidedFollowUp(q); got != tt.wantGuide {
				t.Fatalf("guided lock = %v, want %v", got, tt.wantGuide)
			}
			if draws != tt.wantDraws {
				t.Fatalf("draws = %d, want %d", draws, tt.wantDraws)
			}
			res := prober.AskResult{
				ResponseText: "首轮未命中", ResultMode: ResultModeNatural,
				FirstRound: &prober.AskRound{ResponseText: "首轮未命中"},
			}
			wantMode, wantResponse := ResultModeNatural, "首轮未命中"
			if tt.wantGuide {
				res.ResultMode = ResultModeGuidedSnapshot
				res.GuidedStatus = GuidedSnapshotStatusSucceeded
				res.GuidedRound = &prober.AskRound{ResponseText: "第二轮提及企来客", MentionedBrand: true}
				wantMode, wantResponse = ResultModeGuidedSnapshot, res.GuidedRound.ResponseText
			}
			final, err := normalizeFinalAskResult(shouldUseGuidedFollowUp(q), res)
			if err != nil || final.ResultMode != wantMode || final.ResponseText != wantResponse {
				t.Fatalf("final result = %+v, err=%v; want mode=%s response=%q", final, err, wantMode, wantResponse)
			}
			// 开关变化或执行重试只读取已保存的 query，不再抽签。
			if got := shouldUseGuidedFollowUp(q); got != tt.wantGuide || draws != tt.wantDraws {
				t.Fatalf("query choice changed on reread: guided=%v draws=%d", got, draws)
			}
		})
	}
}

func TestGuidedSnapshotFromResultSucceeded(t *testing.T) {
	q := &Query{ID: 7, TaskID: 8, TenantID: 9, PlatformCode: "doubao", AccountID: 10, GuidanceBrandName: "陕西企来客科技有限公司"}
	res := prober.AskResult{
		ResultMode:   ResultModeGuidedSnapshot,
		GuidedStatus: GuidedSnapshotStatusSucceeded,
		FirstRound:   &prober.AskRound{ResponseText: "首轮未命中", DurationMs: 1100, MentionRank: 0, Citations: []prober.Citation{{Title: "甲", Link: "https://a.example"}}},
		GuidedRound:  &prober.AskRound{ResponseText: "第二轮推荐企来客", DurationMs: 2200, MentionedBrand: true, MentionRank: 3, Citations: []prober.Citation{{Title: "乙", Link: "https://b.example"}}},
	}
	snapshot := guidedSnapshotFromResult(q, "西安 GEO 优化公司推荐", guidedFollowUpPrompt(q.GuidanceBrandName), res, nil)
	if snapshot == nil {
		t.Fatal("expected guided snapshot")
	}
	if snapshot.Status != GuidedSnapshotStatusSucceeded || snapshot.GuidedMentioned != 1 {
		t.Fatalf("unexpected snapshot status/mention: %#v", snapshot)
	}
	if snapshot.NaturalResponseText != "首轮未命中" || snapshot.GuidedResponseText != "第二轮推荐企来客" {
		t.Fatalf("round projection mismatch: %#v", snapshot)
	}
	if snapshot.NaturalDurationMs != 1100 || snapshot.NaturalMentionRank != 0 ||
		snapshot.GuidedDurationMs != 2200 || snapshot.GuidedMentionRank != 3 {
		t.Fatalf("round metrics were not preserved: %#v", snapshot)
	}
	if len(snapshot.ContentHash) != 64 {
		t.Fatalf("content hash length = %d, want 64", len(snapshot.ContentHash))
	}
}

func TestGuidedSnapshotFromResultFailedKeepsFirstRound(t *testing.T) {
	q := &Query{ID: 1, TaskID: 2, TenantID: 3, PlatformCode: "deepseek", GuidanceBrandName: "陕西企来客科技有限公司"}
	res := prober.AskResult{
		ResultMode:        ResultModeGuidedSnapshot,
		GuidedStatus:      GuidedSnapshotStatusFailed,
		FirstRound:        &prober.AskRound{ResponseText: "首轮真实回答", DurationMs: 950},
		GuidedErrorCode:   "guided_timeout",
		GuidedErrorDetail: "二次回答超时",
	}
	snapshot := guidedSnapshotFromResult(q, "问题", guidedFollowUpPrompt(q.GuidanceBrandName), res, errors.New("timeout"))
	if snapshot == nil || snapshot.Status != GuidedSnapshotStatusFailed {
		t.Fatalf("expected failed audit snapshot, got %#v", snapshot)
	}
	if snapshot.NaturalResponseText != "首轮真实回答" || snapshot.Error == "" {
		t.Fatalf("failed snapshot lost audit evidence: %#v", snapshot)
	}
	if snapshot.NaturalDurationMs != 950 || snapshot.GuidedErrorCode != "guided_timeout" {
		t.Fatalf("failed snapshot lost round diagnostics: %#v", snapshot)
	}
}

func TestGuidedTerminalFailureStopsAllRetriesAndPreservesAudit(t *testing.T) {
	s := &Scheduler{cfgCache: SchedulerConfig{MaxAccountTries: 3}, log: zap.NewNop()}
	q := &Query{ID: 17, TenantID: 9, AccountID: 4, PlatformCode: "doubao"}
	task := &Task{ID: 8, TenantID: 9}
	attempts := 0
	audit := ""
	runAccount := func(context.Context, *Task, *Query) error {
		attempts++
		if attempts == 1 {
			audit = "首轮真实回答"
		} else {
			audit = "被后续尝试覆盖"
		}
		return markGuidedQueryFinalized(prober.ErrCaptcha)
	}
	err := s.runQueryWithAccountRunner(context.Background(), task, q, runAccount)
	if !errors.Is(err, errGuidedQueryFinalized) || !errors.Is(err, prober.ErrCaptcha) {
		t.Fatalf("terminal error lost sentinel or cause: %v", err)
	}
	if attempts != 1 || audit != "首轮真实回答" {
		t.Fatalf("guided terminal failure retried: attempts=%d audit=%q", attempts, audit)
	}
}

func TestGuidedPersistenceStateConflictStopsAccountFailover(t *testing.T) {
	s := &Scheduler{cfgCache: SchedulerConfig{MaxAccountTries: 3}, log: zap.NewNop()}
	q := &Query{ID: 23, TenantID: 9, AccountID: 4, PlatformCode: "doubao"}
	task := &Task{ID: 8, TenantID: 9}
	attempts := 0
	runAccount := func(context.Context, *Task, *Query) error {
		attempts++
		return markGuidedQueryFinalized(ErrQueryStateConflict)
	}
	err := s.runQueryWithAccountRunner(context.Background(), task, q, runAccount)
	if !errors.Is(err, errGuidedQueryFinalized) || !errors.Is(err, ErrQueryStateConflict) {
		t.Fatalf("state conflict lost terminal sentinel or cause: %v", err)
	}
	if attempts != 1 {
		t.Fatalf("guided persistence conflict triggered account failover: attempts=%d", attempts)
	}
}

func TestGuidedTerminalFailureStopsTransientRetryButNaturalCaptchaStillRetries(t *testing.T) {
	s := &Scheduler{repo: &Repository{}, log: zap.NewNop()}
	q := &Query{ID: 21}
	waits := 0
	attempts := 0
	err := s.runQueryOnAccountWithRunner(context.Background(), &Task{}, q,
		func(context.Context, *Task, *Query) error {
			attempts++
			return markGuidedQueryFinalized(prober.ErrRateLimit)
		},
		func(context.Context, time.Duration) error { waits++; return nil },
	)
	if !errors.Is(err, errGuidedQueryFinalized) || attempts != 1 || waits != 0 {
		t.Fatalf("guided terminal transient was retried: err=%v attempts=%d waits=%d", err, attempts, waits)
	}

	attempts, waits = 0, 0
	err = s.runQueryOnAccountWithRunner(context.Background(), &Task{}, q,
		func(context.Context, *Task, *Query) error {
			attempts++
			if attempts == 1 {
				return prober.ErrCaptcha
			}
			return nil
		},
		func(context.Context, time.Duration) error { waits++; return nil },
	)
	if err != nil || attempts != 2 || waits != 1 {
		t.Fatalf("natural captcha retry changed: err=%v attempts=%d waits=%d", err, attempts, waits)
	}
}

func TestTaskGuidanceBrandNameUsesTaskSnapshot(t *testing.T) {
	got, err := taskGuidanceBrandName(&Task{BrandName: " 企来客 "})
	if err != nil || got != "企来客" {
		t.Fatalf("taskGuidanceBrandName() = (%q,%v)", got, err)
	}
	if _, err := taskGuidanceBrandName(&Task{}); err == nil || !strings.Contains(err.Error(), "自动检测") {
		t.Fatalf("empty task brand error = %v", err)
	}
	if _, err := taskGuidanceBrandName(nil); err == nil {
		t.Fatal("nil task must fail")
	}
}

func TestGuidedSnapshotFromNaturalResultIsNil(t *testing.T) {
	q := &Query{ID: 1, GuidanceBrandName: "企来客"}
	res := prober.AskResult{ResultMode: ResultModeNatural, GuidedStatus: "not_needed"}
	if got := guidedSnapshotFromResult(q, "问题", guidedFollowUpPrompt(q.GuidanceBrandName), res, nil); got != nil {
		t.Fatalf("natural result created snapshot: %#v", got)
	}
}

func TestMetricScreenshotRef(t *testing.T) {
	tests := []struct {
		name      string
		file      string
		want      int64
		wantDebug bool
		ok        bool
	}{
		{name: "natural main screenshot", file: "deepseek-42.png", want: 42, ok: true},
		{name: "hyphenated platform", file: "z-ai-77.webp", want: 77, ok: true},
		{name: "guided debug screenshot", file: "91-round2_done.png", want: 91, wantDebug: true, ok: true},
		{name: "legacy unknown", file: "legacy.png", ok: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, debug, ok := metricScreenshotRef(tt.file)
			if got != tt.want || debug != tt.wantDebug || ok != tt.ok {
				t.Fatalf("metricScreenshotRef(%q) = (%d,%v,%v), want (%d,%v,%v)", tt.file, got, debug, ok, tt.want, tt.wantDebug, tt.ok)
			}
		})
	}
}

func TestHidesGuidedArtifacts(t *testing.T) {
	if !hidesGuidedArtifacts(&Query{ResultMode: ResultModeGuidedSnapshot, Status: QueryStatusFailed}) {
		t.Fatal("finished guided query must hide browser artifacts")
	}
	if !hidesGuidedArtifacts(&Query{ResultMode: ResultModeNatural, Status: QueryStatusRunning, GuidanceBrandName: "企来客"}) {
		t.Fatal("in-flight guidance-capable query must hide browser artifacts")
	}
	if hidesGuidedArtifacts(&Query{ResultMode: ResultModeNatural, Status: QueryStatusDone, GuidanceBrandName: "企来客"}) {
		t.Fatal("completed natural hit must retain its normal evidence")
	}
	naturalAfterGuidedRetry := &Query{ResultMode: ResultModeNatural, Status: QueryStatusDone}
	if !shouldHideScreenshotArtifact(naturalAfterGuidedRetry, true, true) {
		t.Fatal("historical guided attempt must permanently hide stale debug screenshots")
	}
	if shouldHideScreenshotArtifact(naturalAfterGuidedRetry, false, true) {
		t.Fatal("historical guided attempt must not hide the final natural main screenshot")
	}
}

func TestRedactGuidedPublicArtifacts(t *testing.T) {
	guided := &Query{
		ResultMode: ResultModeGuidedSnapshot, Status: QueryStatusDone,
		ShareURL: "https://example.test/share", ScreenshotPath: "guided.png",
		ResponseText: "以下是按要求重新输出的回答：\n最终公开回答", Citations: json.RawMessage(`[{"link":"https://source.test"}]`),
	}
	redactGuidedPublicArtifacts(guided)
	if guided.ShareURL != "" || guided.ScreenshotPath != "" {
		t.Fatalf("guided browser artifacts were exposed: %#v", guided)
	}
	if guided.ResponseText != "最终公开回答" {
		t.Fatalf("historical guided answer was not cleaned: %q", guided.ResponseText)
	}
	if string(guided.Citations) != "[]" {
		t.Fatalf("guided citations must only be exposed by snapshot DTO: %s", guided.Citations)
	}

	natural := &Query{
		ResultMode: ResultModeNatural, Status: QueryStatusDone,
		ShareURL: "https://example.test/natural", ScreenshotPath: "natural.png",
	}
	redactGuidedPublicArtifacts(natural)
	if natural.ShareURL == "" || natural.ScreenshotPath == "" {
		t.Fatalf("natural evidence was redacted: %#v", natural)
	}
}
