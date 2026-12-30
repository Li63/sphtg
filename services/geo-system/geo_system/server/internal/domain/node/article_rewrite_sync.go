package node

import (
	"errors"

	"github.com/yuanxujie/geo-system/internal/domain/prompt"
)

// ArticleRewritePromptFetcher is implemented by FedClient. The version-aware
// response avoids retransmitting the protected prompt body every minute.
type ArticleRewritePromptFetcher interface {
	FetchArticleRewritePrompt(knownVersion int, out any) error
}

// ArticleRewritePromptStore is the node-local cache boundary.
type ArticleRewritePromptStore interface {
	GetArticleRewritePrompt() (*prompt.Template, error)
	ImportArticleRewritePrompt(prompt.Template) (*prompt.Template, error)
}

type articleRewritePromptSyncResponse struct {
	Changed bool             `json:"changed"`
	Prompt  *prompt.Template `json:"prompt"`
}

// SyncArticleRewritePrompt performs one startup/periodic synchronization.
// A fetch failure never mutates the store, which is what preserves the last
// successful cache while the node is offline.
func SyncArticleRewritePrompt(fetcher ArticleRewritePromptFetcher, store ArticleRewritePromptStore) (bool, error) {
	if fetcher == nil || store == nil {
		return false, errors.New("article rewrite prompt sync unavailable")
	}
	knownVersion := 0
	if cached, err := store.GetArticleRewritePrompt(); err == nil && cached != nil && cached.SourceSystemID > 0 {
		knownVersion = cached.Version
	}
	var resp articleRewritePromptSyncResponse
	if err := fetcher.FetchArticleRewritePrompt(knownVersion, &resp); err != nil {
		return false, err
	}
	if !resp.Changed {
		return false, nil
	}
	if resp.Prompt == nil {
		return false, errors.New("article rewrite prompt sync returned empty config")
	}
	if _, err := store.ImportArticleRewritePrompt(*resp.Prompt); err != nil {
		return false, err
	}
	return true, nil
}
