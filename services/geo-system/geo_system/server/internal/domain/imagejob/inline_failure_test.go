package imagejob

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"go.uber.org/zap"
)

type fakeArticleImageStore struct {
	removed []string
}

func (*fakeArticleImageStore) UpdateCover(int64, int64, string) error { return nil }
func (*fakeArticleImageStore) ReplaceInlinePlaceholder(int64, int64, string, string) error {
	return nil
}
func (f *fakeArticleImageStore) RemoveInlinePlaceholder(_, _ int64, seq string) error {
	f.removed = append(f.removed, seq)
	return nil
}

func TestSubmitFailureRemovesInlinePlaceholder(t *testing.T) {
	articles := &fakeArticleImageStore{}
	s := &Service{articles: articles, log: zap.NewNop()}
	_, err := s.Submit(context.Background(), SubmitInput{
		TenantID: 9, RelatedID: 21, Scene: SceneArticleInline,
		InlineSeq: "4", PromptRaw: "示意图",
	})
	if err == nil {
		t.Fatal("unconfigured image service should reject submission")
	}
	if !reflect.DeepEqual(articles.removed, []string{"4"}) {
		t.Fatalf("removed=%v, want [4]", articles.removed)
	}
}

func TestTerminalImageFailuresRemoveEachInlinePlaceholder(t *testing.T) {
	articles := &fakeArticleImageStore{}
	s := &Service{articles: articles, log: zap.NewNop()}
	for _, seq := range []string{"1", "2", "3"} {
		s.failRun(runParams{jobID: 100, tenantID: 9, relatedID: 21, inlineSeq: seq},
			"配图失败", errors.New("provider failed"))
	}
	if !reflect.DeepEqual(articles.removed, []string{"1", "2", "3"}) {
		t.Fatalf("removed=%v, want all failed inline sequences", articles.removed)
	}
}

func TestCanceledImageRemovesInlinePlaceholder(t *testing.T) {
	articles := &fakeArticleImageStore{}
	s := &Service{articles: articles, log: zap.NewNop()}
	workerCtx, cancel := context.WithCancel(context.Background())
	cancel()
	s.failRun(runParams{
		jobID: 100, tenantID: 9, relatedID: 21, inlineSeq: "7", workerCtx: workerCtx,
	}, "配图失败", context.Canceled)
	if !reflect.DeepEqual(articles.removed, []string{"7"}) {
		t.Fatalf("removed=%v, want canceled inline sequence", articles.removed)
	}
}
