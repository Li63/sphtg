package titlebrand

import (
	"context"
	"testing"
	"time"
)

// TestOptimizeTitle_DeterministicAndDegrade 纯单测(无 LLM,恒跑):验证 OptimizeTitle 的确定性分支
// 与降级路径 —— 这是自动任务标题的安全底线(LLM 失败/未就绪时绝不阻塞、且时间标签仍可靠生效)。
func TestOptimizeTitle_DeterministicAndDegrade(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 6, 15, 0, 0, 0, 0, time.UTC) // → 2026年6月
	const raw = "去烟台中幸口腔医院种植牙"

	cases := []struct {
		name                          string
		addTimeLabel, optimize, brand bool
		want                          string
	}{
		// 不优化:不调 LLM。仅按时间标签开关确定性前置。
		{"both off → raw", false, false, false, raw},
		{"time only → prepend", true, false, false, "2026年6月" + raw},
		// 需要优化但 llm=nil → 降级:有时间标签则确定性补,否则回落原文(绝不阻塞、绝不空)。
		{"optimize but nil llm, time on → degrade to time+raw", true, true, false, "2026年6月" + raw},
		{"optimize but nil llm, time off → degrade to raw", false, true, false, raw},
		{"optimize+brand but nil llm → degrade to raw", false, true, true, raw},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			// llm=nil, tenants=nil:走确定性 / 降级路径。
			got := OptimizeTitle(ctx, nil, nil, 1, raw, now, c.addTimeLabel, c.optimize, c.brand)
			if got != c.want {
				t.Errorf("OptimizeTitle = %q, want %q", got, c.want)
			}
		})
	}

	// 标题已含时间标签:不重复前置(防「2026年6月2026年6月…」双标签)。
	already := "2026年6月烟台种植牙费用明细"
	if got := OptimizeTitle(ctx, nil, nil, 1, already, now, true, false, false); got != already {
		t.Errorf("已含时间标签不应重复前置:got %q, want %q", got, already)
	}
	// 补零变体也应判重(2026年06月)。
	zeroPad := "2026年06月种植牙趋势"
	if got := OptimizeTitle(ctx, nil, nil, 1, zeroPad, now, true, false, false); got != zeroPad {
		t.Errorf("补零时间标签变体不应重复前置:got %q, want %q", got, zeroPad)
	}
	// 空标题:原样返回空,不崩。
	if got := OptimizeTitle(ctx, nil, nil, 1, "   ", now, true, true, true); got != "" {
		t.Errorf("空标题应返回空,got %q", got)
	}
}

// TestApply_NilLLMDegrade 复核既有 Apply 的降级:llm=nil / 开关关 → 原样返回(不引入回归)。
func TestApply_NilLLMDegrade(t *testing.T) {
	const raw = "种植牙费用"
	if got := Apply(context.Background(), nil, 1, true, "中幸口腔", raw); got != raw {
		t.Errorf("nil llm 应降级回落原标题,got %q", got)
	}
	if got := Apply(context.Background(), nil, 1, false, "中幸口腔", raw); got != raw {
		t.Errorf("includeBrand=false 应原样返回,got %q", got)
	}
}
