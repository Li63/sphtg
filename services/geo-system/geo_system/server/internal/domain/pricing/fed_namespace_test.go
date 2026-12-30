package pricing

import (
	"testing"

	"github.com/yuanxujie/geo-system/internal/domain/credit"
)

// TestImageAnnotateIsDistinctAction 钉住「图片标注是与文章/图片生成并列的独立可计费动作」资金不变量:
//
// 独立动作字符串 + 独立分账事件 + 独立 credit 流水 biz。任何一处塌缩回 image,都会让节点回中心扣费与图片
// 生成共用 node{license}:image 幂等桶,而 media_items.id 与 image_gen_jobs.id 各自从 1 自增必然重号 →
// 被 nodeChargeAlreadySettled 误判「已结算」而漏扣预扣池、漏写中心分账(资金漏账)。
func TestImageAnnotateIsDistinctAction(t *testing.T) {
	if ActionImageAnnotate == ActionImage {
		t.Fatal("ActionImageAnnotate 不能等于 ActionImage,否则节点命名空间塌缩、漏分账")
	}
	// 分账事件按动作映射,图片标注独立事件 → 分账对账可单列。
	eventCases := map[string]string{
		ActionArticle:       EventCreditArticle,
		ActionImage:         EventCreditImage,
		ActionImageAnnotate: EventCreditImageAnnotate,
		ActionMetric:        EventCreditMetric,
	}
	for action, want := range eventCases {
		if got := creditConsumeEvent(action); got != want {
			t.Errorf("creditConsumeEvent(%q)=%q want %q", action, got, want)
		}
	}
	if EventCreditImageAnnotate == EventCreditImage {
		t.Fatal("图片标注事件不能等于图片生成事件,否则分账对账无法分列")
	}
}

// TestImageAnnotateConsumeBiz 钉住图片标注的 credit 流水 biz 独立(类同文章/图片生成各有独立 biz),
// 使客户算力值流水能单列「图片标注」。
func TestImageAnnotateConsumeBiz(t *testing.T) {
	bizCases := map[string]string{
		ActionArticle:       credit.BizConsumeArticle,
		ActionImage:         credit.BizConsumeImage,
		ActionImageAnnotate: credit.BizConsumeImageAnnotate,
		ActionMetric:        credit.BizConsumeMetric,
	}
	for action, want := range bizCases {
		if got := creditConsumeBiz(action); got != want {
			t.Errorf("creditConsumeBiz(%q)=%q want %q", action, got, want)
		}
	}
	if credit.BizConsumeImageAnnotate == credit.BizConsumeImage {
		t.Fatal("图片标注 biz 不能等于图片生成 biz")
	}
}
