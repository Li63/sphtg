package node

import (
	"errors"

	"github.com/yuanxujie/geo-system/internal/domain/prompt"
)

// ArticleConversionPromptFetcher is implemented by FedClient. Versions are
// keyed by the stable enterprise template key, never by local database IDs.
type ArticleConversionPromptFetcher interface {
	FetchArticleConversionPrompts(knownVersions map[string]int, out any) error
}

type ArticleConversionPromptStore interface {
	GetArticleConversionPrompts() ([]prompt.Template, error)
	ImportArticleConversionPrompt(prompt.Template) (*prompt.Template, error)
	RemoveNodeArticleConversionPromptCache(string) error
}

type articleConversionPromptSyncResponse struct {
	Changed     bool              `json:"changed"`
	Prompts     []prompt.Template `json:"prompts"`
	DeletedKeys []string          `json:"deleted_keys"`
}

// SyncArticleConversionPrompts performs one incremental center-to-node sync.
// A transport failure happens before any local mutation, preserving the last
// successful cache for offline generation.
func SyncArticleConversionPrompts(fetcher ArticleConversionPromptFetcher, store ArticleConversionPromptStore) (int, error) {
	if fetcher == nil || store == nil {
		return 0, errors.New("article conversion prompt sync unavailable")
	}
	known := make(map[string]int)
	if cached, err := store.GetArticleConversionPrompts(); err == nil {
		for i := range cached {
			if cached[i].SourceSystemID <= 0 {
				continue
			}
			if key, ok := prompt.ArticleConversionPromptKey(cached[i].Code); ok {
				known[key] = cached[i].Version
			}
		}
	}
	var resp articleConversionPromptSyncResponse
	if err := fetcher.FetchArticleConversionPrompts(known, &resp); err != nil {
		return 0, err
	}
	if !resp.Changed {
		return 0, nil
	}
	if len(resp.Prompts) == 0 && len(resp.DeletedKeys) == 0 {
		return 0, errors.New("article conversion prompt sync returned empty config")
	}
	imported := 0
	for i := range resp.Prompts {
		if _, err := store.ImportArticleConversionPrompt(resp.Prompts[i]); err != nil {
			return imported, err
		}
		imported++
	}
	for _, key := range resp.DeletedKeys {
		if err := store.RemoveNodeArticleConversionPromptCache(key); err != nil {
			return imported, err
		}
	}
	return imported, nil
}
