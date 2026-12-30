// article_resolver.go ArticleResolver 实现:把 ArticleList 区块的 collection_id
// 翻译成实际的文章列表(给 site renderer 的 Engine 用)。
package handlers

import (
	"encoding/json"
	"fmt"
	"time"

	domainarticle "github.com/yuanxujie/geo-system/internal/domain/article"
	domainsite "github.com/yuanxujie/geo-system/internal/domain/site"
	renderengine "github.com/yuanxujie/geo-system/internal/render/site"
)

// SiteArticleResolver 把 (tenantID, collectionID) 翻译成 ArticleSummary 列表。
//
// 实现策略:
//   - collectionID > 0:查 article_collections 表拿 filter + manual_ids,过滤后取最多 limit 条
//   - collectionID == 0:走"该 site 下最新已发布文章" 兜底
type SiteArticleResolver struct {
	Articles *domainarticle.Service
	Sites    *domainsite.Service
	SiteSlug string // 反查 site 用于拼 URL
}

// ResolveCollection 实现 renderengine.ArticleResolver。
func (r *SiteArticleResolver) ResolveCollection(tenantID, collectionID int64, limit int) ([]renderengine.ArticleSummary, error) {
	var filter domainarticle.CollectionFilter
	var manualIDs []int64
	sort := "newest"

	if collectionID > 0 && r.Sites != nil {
		col, err := r.Sites.GetCollection(tenantID, collectionID)
		if err == nil && col != nil {
			if len(col.Filter) > 0 {
				_ = json.Unmarshal(col.Filter, &filter)
			}
			if len(col.ManualIDs) > 0 {
				_ = json.Unmarshal(col.ManualIDs, &manualIDs)
			}
			if col.Sort != "" {
				sort = col.Sort
			}
		}
	}

	rows, err := r.Articles.ListPublic(tenantID, filter, manualIDs, sort, limit)
	if err != nil {
		return nil, err
	}
	out := make([]renderengine.ArticleSummary, 0, len(rows))
	for _, a := range rows {
		out = append(out, renderengine.ArticleSummary{
			ID:        a.ID,
			Title:     a.Title,
			Slug:      a.Slug,
			Summary:   a.Summary,
			CoverURL:  a.CoverURL,
			CreatedAt: formatYMD(a.CreatedAt),
			URL:       fmt.Sprintf("/s/%s/articles/%s", r.SiteSlug, a.Slug),
		})
	}
	return out, nil
}

func formatYMD(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format("2006-01-02")
}
