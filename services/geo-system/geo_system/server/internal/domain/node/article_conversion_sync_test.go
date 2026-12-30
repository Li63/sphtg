package node

import (
	"errors"
	"testing"

	"github.com/yuanxujie/geo-system/internal/domain/prompt"
)

type conversionSyncStore struct {
	rows        []prompt.Template
	importCount int
}

func (s *conversionSyncStore) GetArticleConversionPrompts() ([]prompt.Template, error) {
	return append([]prompt.Template(nil), s.rows...), nil
}

func (s *conversionSyncStore) ImportArticleConversionPrompt(src prompt.Template) (*prompt.Template, error) {
	s.importCount++
	for i := range s.rows {
		if s.rows[i].Code == src.Code {
			s.rows[i] = src
			copy := src
			return &copy, nil
		}
	}
	s.rows = append(s.rows, src)
	copy := src
	return &copy, nil
}

func (s *conversionSyncStore) RemoveNodeArticleConversionPromptCache(key string) error {
	code, ok := prompt.ArticleConversionPromptCode(key)
	if !ok || !prompt.IsCustomArticleConversionKey(key) {
		return errors.New("invalid key")
	}
	for i := range s.rows {
		if s.rows[i].Code == code {
			s.rows = append(s.rows[:i], s.rows[i+1:]...)
			break
		}
	}
	return nil
}

type conversionSyncFetcher struct {
	wantKnown   map[string]int
	prompts     []prompt.Template
	deletedKeys []string
	changed     bool
	err         error
}

func (f *conversionSyncFetcher) FetchArticleConversionPrompts(known map[string]int, out any) error {
	if len(known) != len(f.wantKnown) {
		return errors.New("unexpected known versions")
	}
	for key, version := range f.wantKnown {
		if known[key] != version {
			return errors.New("unexpected known version")
		}
	}
	if f.err != nil {
		return f.err
	}
	resp := out.(*articleConversionPromptSyncResponse)
	resp.Changed = f.changed
	resp.Prompts = append([]prompt.Template(nil), f.prompts...)
	resp.DeletedKeys = append([]string(nil), f.deletedKeys...)
	return nil
}

func TestSyncArticleConversionPromptsRemovesDeletedCustomTemplate(t *testing.T) {
	key := "custom_0123456789abcdef0123456789abcdef"
	code, _ := prompt.ArticleConversionPromptCode(key)
	store := &conversionSyncStore{rows: []prompt.Template{{Code: code, Version: 1, SourceSystemID: 42}}}
	n, err := SyncArticleConversionPrompts(&conversionSyncFetcher{
		wantKnown: map[string]int{key: 1}, deletedKeys: []string{key}, changed: true,
	}, store)
	if err != nil || n != 0 || len(store.rows) != 0 {
		t.Fatalf("deleted sync imported=%d rows=%d err=%v", n, len(store.rows), err)
	}
}

func TestSyncArticleConversionPromptsImportsChangedRows(t *testing.T) {
	code, _ := prompt.ArticleConversionPromptCode("short_video_qa")
	store := &conversionSyncStore{rows: []prompt.Template{{
		Code: code, Version: 2, SourceSystemID: 42, Content: "old", Enabled: 1,
	}}}
	updated := prompt.Template{
		ID: 42, Code: code, Version: 3, SourceSystemID: 42, Content: "new", Enabled: 0,
	}
	n, err := SyncArticleConversionPrompts(&conversionSyncFetcher{
		wantKnown: map[string]int{"short_video_qa": 2},
		prompts:   []prompt.Template{updated},
		changed:   true,
	}, store)
	if err != nil || n != 1 || store.importCount != 1 {
		t.Fatalf("sync imported=%d count=%d err=%v", n, store.importCount, err)
	}
	if store.rows[0].Version != 3 || store.rows[0].Enabled != 0 || store.rows[0].Content != "new" {
		t.Fatalf("updated cache=%+v", store.rows[0])
	}
}

func TestSyncArticleConversionPromptsFailurePreservesCache(t *testing.T) {
	code, _ := prompt.ArticleConversionPromptCode("xiaohongshu_tutorial")
	store := &conversionSyncStore{rows: []prompt.Template{{
		Code: code, Version: 5, SourceSystemID: 9, Content: "last good", Enabled: 1,
	}}}
	n, err := SyncArticleConversionPrompts(&conversionSyncFetcher{
		wantKnown: map[string]int{"xiaohongshu_tutorial": 5},
		err:       errors.New("offline"),
	}, store)
	if err == nil || n != 0 || store.importCount != 0 {
		t.Fatalf("offline sync imported=%d count=%d err=%v", n, store.importCount, err)
	}
	if store.rows[0].Content != "last good" || store.rows[0].Version != 5 {
		t.Fatalf("offline sync mutated cache: %+v", store.rows[0])
	}
}

func TestSyncArticleConversionPromptsUnchangedIsLightweight(t *testing.T) {
	store := &conversionSyncStore{}
	n, err := SyncArticleConversionPrompts(&conversionSyncFetcher{
		wantKnown: map[string]int{}, changed: false,
	}, store)
	if err != nil || n != 0 || store.importCount != 0 {
		t.Fatalf("unchanged sync imported=%d count=%d err=%v", n, store.importCount, err)
	}
}
