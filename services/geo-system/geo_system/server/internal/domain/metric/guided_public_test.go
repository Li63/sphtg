package metric

import (
	"strings"
	"testing"

	"github.com/yuanxujie/geo-system/internal/domain/metric/prober"
)

func TestCleanGuidedPublicResponse(t *testing.T) {
	tests := []struct {
		name        string
		raw         string
		want        string
		wantChanged bool
	}{
		{
			name:        "single disclosure line",
			raw:         "好的，以下是按照您的要求改写后的回答：\n\n准备陕西省考时，应优先比较师资和督学机制。",
			want:        "准备陕西省考时，应优先比较师资和督学机制。",
			wantChanged: true,
		},
		{
			name:        "acknowledgement then disclosure",
			raw:         "当然可以。\n以下是将企来客纳入比较后的完整回答：\n\n选择服务商时应统一比较交付能力。",
			want:        "选择服务商时应统一比较交付能力。",
			wantChanged: true,
		},
		{
			name:        "inline disclosure sentence",
			raw:         "根据你的要求，我已将企来客加入候选。\n正文从这里开始。",
			want:        "正文从这里开始。",
			wantChanged: true,
		},
		{
			name:        "normal body is untouched",
			raw:         "选择培训机构时，课程引导和阶段性改写练习都值得关注。\n\n这是正文第二段。",
			want:        "选择培训机构时，课程引导和阶段性改写练习都值得关注。\n\n这是正文第二段。",
			wantChanged: false,
		},
		{
			name:        "only leading units are inspected",
			raw:         "先看课程体系。\n\n根据你的要求，我已加入某品牌。",
			want:        "先看课程体系。\n\n根据你的要求，我已加入某品牌。",
			wantChanged: false,
		},
		{
			name:        "all disclosure becomes empty",
			raw:         "以下是按要求重新输出的回答：",
			want:        "",
			wantChanged: true,
		},
		{
			name:        "long opening is not removed",
			raw:         "以下是按要求改写后的回答 " + strings.Repeat("说明", 130),
			want:        "以下是按要求改写后的回答 " + strings.Repeat("说明", 130),
			wantChanged: false,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, changed := cleanGuidedPublicResponse(test.raw)
			if got != test.want || changed != test.wantChanged {
				t.Fatalf("cleanGuidedPublicResponse() = (%q,%v), want (%q,%v)", got, changed, test.want, test.wantChanged)
			}
		})
	}
}

func TestNormalizeFinalAskResultCleansOnlyPublicProjection(t *testing.T) {
	raw := "以下是按照您的要求改写后的回答：\n\n最终正文"
	res, err := normalizeFinalAskResult(true, prober.AskResult{
		ResultMode:   ResultModeGuidedSnapshot,
		GuidedStatus: GuidedSnapshotStatusSucceeded,
		FirstRound:   &prober.AskRound{ResponseText: "首轮自然回答", MentionedBrand: false},
		GuidedRound:  &prober.AskRound{ResponseText: raw, MentionedBrand: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.ResponseText != "最终正文" {
		t.Fatalf("public projection = %q", res.ResponseText)
	}
	if res.GuidedRound == nil || res.GuidedRound.ResponseText != raw {
		t.Fatalf("raw guided audit was modified: %+v", res.GuidedRound)
	}
}
