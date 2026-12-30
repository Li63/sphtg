package customsite

import (
	"encoding/json"
	"errors"
	"net/url"
	"strings"

	"github.com/yuanxujie/geo-system/internal/domain/publish"
)

// ArticleLink contains the confirmed website URL, never a GEO sharing token.
type ArticleLink struct {
	ID           int64  `json:"id"`
	ArticleID    int64  `json:"article_id"`
	SiteName     string `json:"site_name"`
	Status       string `json:"status"`
	PublishedURL string `json:"published_url"`
	Preview      bool   `json:"preview"`
}

type RecordWithTitle struct {
	publish.Record
	ArticleTitle string `json:"article_title"`
}

func articleLink(r publish.Record) ArticleLink {
	var extra recordExtra
	_ = json.Unmarshal(r.Extra, &extra)
	item := ArticleLink{ID: r.ID, ArticleID: r.ArticleID, SiteName: extra.SiteName, Status: r.Status}
	address := r.PublishedURL
	if c := extra.Cluster; c != nil {
		item.Preview = c.Environment == "preview"
		if c.SiteName != "" {
			item.SiteName = c.SiteName
		}
		if !item.Preview && c.Status == "success" && c.PublishedURL != "" {
			address = c.PublishedURL
		}
	}
	if r.Status == publish.StatusSuccess {
		addr := strings.TrimSpace(address)
		u, err := url.Parse(addr)
		if err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Hostname() != "" && u.User == nil {
			item.PublishedURL = addr
		}
	}
	return item
}

// ArticleLinks reads all website results for a page of articles in one tenant-scoped query.
func (s *Service) ArticleLinks(tenantID int64, ids []int64) ([]ArticleLink, error) {
	if tenantID <= 0 || len(ids) == 0 || len(ids) > 200 {
		return nil, errors.New("查询范围无效")
	}
	var records []publish.Record
	err := s.db.Table("publish_records AS p").
		Select("p.id,p.article_id,p.status,p.published_url,p.extra").
		Joins("JOIN articles a ON a.id=p.article_id AND a.tenant_id=p.tenant_id AND a.deleted_at IS NULL AND a.generation_status <> 'needs_review'").
		Where("p.tenant_id=? AND p.platform_code=? AND p.article_id IN ?", tenantID, PlatformCode, ids).
		Order("p.id DESC").Scan(&records).Error
	if err != nil {
		return nil, err
	}
	items := make([]ArticleLink, 0, len(records))
	for _, r := range records {
		items = append(items, articleLink(r))
	}
	return items, nil
}
