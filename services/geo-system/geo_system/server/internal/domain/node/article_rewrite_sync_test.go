package node

import (
	"errors"
	"testing"

	"github.com/yuanxujie/geo-system/internal/domain/prompt"
)

type rewriteSyncStore struct {
	cached      *prompt.Template
	importCount int
}

func (s *rewriteSyncStore) GetArticleRewritePrompt() (*prompt.Template, error) {
	if s.cached == nil {
		return nil, errors.New("not found")
	}
	copy := *s.cached
	return &copy, nil
}

func (s *rewriteSyncStore) ImportArticleRewritePrompt(src prompt.Template) (*prompt.Template, error) {
	s.importCount++
	copy := src
	s.cached = &copy
	return &copy, nil
}

type rewriteSyncFetcher struct {
	wantKnown int
	prompt    *prompt.Template
	changed   bool
	err       error
	calls     int
}

func (f *rewriteSyncFetcher) FetchArticleRewritePrompt(knownVersion int, out any) error {
	f.calls++
	if knownVersion != f.wantKnown {
		return errors.New("unexpected known version")
	}
	if f.err != nil {
		return f.err
	}
	resp := out.(*articleRewritePromptSyncResponse)
	resp.Changed = f.changed
	resp.Prompt = f.prompt
	return nil
}

func TestSyncArticleRewritePromptFirstSyncAndVersionCheck(t *testing.T) {
	store := &rewriteSyncStore{}
	src := &prompt.Template{
		ID: 42, Code: prompt.ArticleRewritePromptCode, Content: "quality policy",
		Enabled: 1, Version: 3, SourceSystemID: 42,
	}
	first := &rewriteSyncFetcher{wantKnown: 0, prompt: src, changed: true}
	changed, err := SyncArticleRewritePrompt(first, store)
	if err != nil || !changed {
		t.Fatalf("first sync changed=%v err=%v", changed, err)
	}
	if store.importCount != 1 || store.cached == nil || store.cached.Version != 3 {
		t.Fatalf("cache not imported: count=%d cached=%+v", store.importCount, store.cached)
	}

	unchanged := &rewriteSyncFetcher{wantKnown: 3, changed: false}
	changed, err = SyncArticleRewritePrompt(unchanged, store)
	if err != nil || changed {
		t.Fatalf("version check changed=%v err=%v", changed, err)
	}
	if store.importCount != 1 {
		t.Fatalf("unchanged response imported again: %d", store.importCount)
	}
}

func TestSyncArticleRewritePromptFailurePreservesCache(t *testing.T) {
	original := &prompt.Template{
		ID: 42, Code: prompt.ArticleRewritePromptCode, Content: "last good policy",
		Enabled: 1, Version: 5, SourceSystemID: 42,
	}
	store := &rewriteSyncStore{cached: original}
	fetcher := &rewriteSyncFetcher{wantKnown: 5, err: errors.New("offline")}
	changed, err := SyncArticleRewritePrompt(fetcher, store)
	if err == nil || changed {
		t.Fatalf("offline sync changed=%v err=%v", changed, err)
	}
	if store.importCount != 0 || store.cached.Content != "last good policy" || store.cached.Version != 5 {
		t.Fatalf("offline sync mutated cache: %+v", store.cached)
	}
}

func TestSyncArticleRewritePromptPropagatesDisabledVersion(t *testing.T) {
	store := &rewriteSyncStore{cached: &prompt.Template{
		ID: 42, Code: prompt.ArticleRewritePromptCode, Content: "old",
		Enabled: 1, Version: 5, SourceSystemID: 42,
	}}
	disabled := &prompt.Template{
		ID: 42, Code: prompt.ArticleRewritePromptCode, Content: "policy",
		Enabled: 0, Version: 6, SourceSystemID: 42,
	}
	changed, err := SyncArticleRewritePrompt(
		&rewriteSyncFetcher{wantKnown: 5, prompt: disabled, changed: true}, store,
	)
	if err != nil || !changed {
		t.Fatalf("disable sync changed=%v err=%v", changed, err)
	}
	if store.cached.Enabled != 0 || store.cached.Version != 6 {
		t.Fatalf("disabled cache not authoritative: %+v", store.cached)
	}
}
