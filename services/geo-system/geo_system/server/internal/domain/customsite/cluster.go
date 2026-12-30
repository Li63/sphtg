package customsite

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/article"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
	"github.com/yuanxujie/geo-system/internal/pkg/safehttp"
	"gorm.io/gorm"
)

type clusterGenerator interface {
	GenerateTextWith(context.Context, int64, string, float64, int) (string, error)
}

func (s *Service) ConfigureCluster(ai clusterGenerator, devHosts []string) {
	s.clusterAI = ai
	s.clusterHosts = append([]string(nil), devHosts...)
}

type clusterDispatch struct {
	RecordID, TenantID, ArticleID                                int64
	Environment, Endpoint, Instance, CityCode, Industry, SiteKey string
	JobID                                                        int64
	Preferred                                                    json.RawMessage `gorm:"type:json"`
}

func (clusterDispatch) TableName() string { return "geo_cluster_dispatches" }

func clusterEligible(a *article.Article) bool {
	return (a.Status == article.StatusApproved || a.Status == article.StatusPublished) &&
		a.GenerationStatus != article.GenerationStatusBillingHold && a.GenerationStatus != article.GenerationStatusNeedsReview
}

func (s *Service) createDispatch(rec *publish.Record, site *SiteConfig) error {
	if site.SiteType != TypeCluster {
		return s.db.Create(rec).Error
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(rec).Error; err != nil {
			return err
		}
		return tx.Create(&clusterDispatch{RecordID: rec.ID, TenantID: rec.TenantID, ArticleID: rec.ArticleID,
			Endpoint: site.WHURL, Environment: site.ClusterEnvironment, Preferred: site.ClusterSites}).Error
	})
}

type clusterReceipt struct {
	SourceArticleID string `json:"sourceArticleId"`
	ArticleID       int64  `json:"articleId"`
	SiteKey         string `json:"siteKey"`
	SiteName        string `json:"siteName"`
	City            string `json:"city"`
	Industry        string `json:"industry"`
	JobID           int64  `json:"jobId"`
	Status          string `json:"status"`
	Reason          string `json:"matchReason"`
	Environment     string `json:"environment"`
	PreviewURL      string `json:"previewUrl,omitempty"`
	PublishedURL    string `json:"publishedUrl,omitempty"`
	ErrorMessage    string `json:"errorMessage,omitempty"`
}
type clusterChoice struct {
	Value string `json:"value"`
	Label string `json:"label"`
}
type clusterInfo struct {
	Instance    string `json:"instance"`
	TenantID    string `json:"tenantId"`
	Environment string `json:"environment"`
	Total       int    `json:"total"`
}
type clusterClient struct {
	platformTenant string
	base           string
	secret         string
	http           *http.Client
}

func (s *Service) clusterOptions(base, env string) (safehttp.Options, error) {
	opts := safehttp.Options{RequireHTTPS: true, Timeout: 15 * time.Second}
	if env == "preview" {
		opts.AllowedHosts = s.clusterHosts
	} else if env != "production" {
		return opts, errors.New("请选择预览或正式环境")
	}
	if err := safehttp.ValidateURL(base, opts); err != nil {
		return opts, err
	}
	u, err := url.Parse(base)
	if err != nil || u.Path != "" {
		return opts, errors.New("请填写服务根地址，不含路径")
	}
	return opts, nil
}

var siteKeyPattern = regexp.MustCompile(`^[a-z0-9-]{1,100}$`)

func (s *Service) validateCluster(in *SaveInput, create bool) error {
	if s.platform != nil {
		return errors.New("平台已统一接入站群，请直接选择网站分类")
	}
	in.WHURL = strings.TrimRight(strings.TrimSpace(in.WHURL), "/")
	if _, err := s.clusterOptions(in.WHURL, in.ClusterEnvironment); err != nil {
		return err
	}
	if create && strings.TrimSpace(in.WHSecret) == "" {
		return errors.New("需要填写站群专用令牌")
	}
	if len(in.ClusterSites) > 6237 {
		return errors.New("预设站点超出目录上限")
	}
	for _, k := range in.ClusterSites {
		if !siteKeyPattern.MatchString(k) {
			return errors.New("站点键格式不正确")
		}
	}
	in.PublishStatus = "publish"
	in.ImageMode = "upload"
	in.WHHeaders = nil
	in.WHFormat = "html"
	in.WHTimeoutSec = 15
	return nil
}

func (s *Service) newClusterClient(site *SiteConfig) (*clusterClient, error) {
	opts, err := s.clusterOptions(site.WHURL, site.ClusterEnvironment)
	if err != nil {
		return nil, permanentf("站群地址无效: %v", err)
	}
	var secret, tenant string
	if site.platformCategory != nil {
		if s.platform == nil || site.WHURL != s.platform.Base || site.ClusterEnvironment != s.platform.Environment || site.TenantID <= 0 {
			return nil, permanentf("平台站群服务未配置")
		}
		secret = s.platform.Secret
		tenant = strconv.FormatInt(site.TenantID, 10)
	} else {
		secret, err = s.decryptWH(site)
	}
	if err != nil {
		return nil, err
	}
	client := safehttp.NewClient(opts)
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &clusterClient{tenant, site.WHURL, secret, client}, nil
}

func (c *clusterClient) request(ctx context.Context, path, mime, key string, data []byte, out any) error {
	method := "GET"
	if data != nil {
		method = "POST"
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+"/api/v1/"+path, bytes.NewReader(data))
	if err != nil {
		return err
	}
	if c.platformTenant != "" {
		req.Header.Set("X-Geo-Tenant", c.platformTenant)
	}
	req.Header.Set("Authorization", "Bearer "+c.secret)
	if mime != "" {
		req.Header.Set("Content-Type", mime)
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == 404 && method == "GET" && strings.HasPrefix(path, "geo/publications/") {
		return errUnseen
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if resp.StatusCode >= 500 || resp.StatusCode == 429 {
			return fmt.Errorf("站群暂不可用 HTTP %d", resp.StatusCode)
		}
		var detail struct{ Error string }
		_ = json.NewDecoder(io.LimitReader(resp.Body, 2048)).Decode(&detail)
		return permanentf("站群拒绝操作 HTTP %d %s", resp.StatusCode, truncate(strings.ReplaceAll(detail.Error, c.secret, "***"), 150))
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(out)
}

var errUnseen = errors.New("未找到远端原稿")

func (c *clusterClient) info(ctx context.Context, site *SiteConfig) (clusterInfo, error) {
	var info clusterInfo
	if err := c.request(ctx, "geo/sites", "", "", nil, &info); err != nil {
		return info, err
	}
	if info.Environment != site.ClusterEnvironment || info.TenantID != strconv.FormatInt(site.TenantID, 10) || info.Instance == "" {
		return info, permanentf("站群连接与企业或环境不匹配")
	}
	return info, nil
}
func (s *Service) publishCluster(ctx context.Context, site *SiteConfig, a *article.Article, markup string, rec *publish.Record) (*publishOutcome, error) {
	if !clusterEligible(a) {
		return nil, permanentf("文章当前状态不可发布")
	}
	if err := s.EnsureEnabled(rec.TenantID); err != nil {
		return nil, err
	}
	var binding clusterDispatch
	if err := s.db.Where("record_id=? AND tenant_id=? AND article_id=?", rec.ID, rec.TenantID, a.ID).First(&binding).Error; err != nil {
		return nil, err
	}
	if binding.Environment != site.ClusterEnvironment || binding.Endpoint != site.WHURL {
		return nil, permanentf("站群环境已变更，已停止投递")
	}
	c, err := s.newClusterClient(site)
	if err != nil {
		return nil, err
	}
	defer c.http.CloseIdleConnections()
	info, err := c.info(ctx, site)
	if err != nil {
		return nil, err
	}
	if binding.Instance != "" && binding.Instance != info.Instance {
		return nil, permanentf("原稿已绑定至其他来源")
	}
	id := strconv.FormatInt(a.ID, 10)
	var r clusterReceipt
	err = c.request(ctx, "geo/publications/"+id, "", "", nil, &r)
	if errors.Is(err, errUnseen) {
		if binding.JobID != 0 {
			return nil, permanentf("原任务缺失，请检查原站点，已阻止再次提交")
		}
		if binding.Industry == "" {
			forced := ""
			if site.platformCategory != nil {
				forced = site.platformCategory.Slug
			}
			binding.CityCode, binding.Industry, err = s.classifyCluster(ctx, c, a, markup, forced)
			if err != nil {
				return nil, err
			}
		}
		if err = s.db.Model(&binding).Where("record_id=?", rec.ID).Updates(map[string]any{"city_code": binding.CityCode, "industry": binding.Industry, "instance": info.Instance}).Error; err != nil {
			return nil, err
		}
		data, buildErr := s.clusterPayload(ctx, c, a, markup, binding)
		if buildErr != nil {
			return nil, buildErr
		}
		err = c.request(ctx, "geo/publications", "application/json", "geo-"+info.TenantID+"-"+id, data, &r)
	}
	if err != nil {
		return nil, err
	}
	if r.SourceArticleID != id || r.Environment != binding.Environment || r.JobID <= 0 || r.ArticleID <= 0 || !siteKeyPattern.MatchString(r.SiteKey) ||
		(binding.JobID != 0 && (binding.JobID != r.JobID || binding.SiteKey != r.SiteKey)) {
		return nil, permanentf("站群回执与原发布任务不符")
	}
	if err = s.db.Model(&binding).Where("record_id=?", rec.ID).Updates(map[string]any{"instance": info.Instance, "job_id": r.JobID, "site_key": r.SiteKey}).Error; err != nil {
		return nil, err
	}
	out := &publishOutcome{Cluster: &r, PostID: strconv.FormatInt(r.ArticleID, 10)}
	switch r.Status {
	case "queued", "running":
		return out, nil
	case "failed":
		return out, permanentf("站群任务 %d 构建失败，请在发布中心重试原任务", r.JobID)
	case "success":
	default:
		return nil, permanentf("无效的站群状态")
	}
	if r.Environment == "preview" {
		if !strings.HasPrefix(r.PreviewURL, "/preview/"+r.SiteKey+"/article/") {
			return nil, permanentf("无效的站群预览路径")
		}
		out.PublishedURL = c.base + r.PreviewURL
	} else {
		if err := verifyClusterPage(ctx, r); err != nil {
			return out, err
		}
		out.PublishedURL = r.PublishedURL
	}
	return out, nil
}

func verifyClusterPage(ctx context.Context, r clusterReceipt) error {
	opts := safehttp.Options{RequireHTTPS: true, Timeout: 12 * time.Second}
	if err := safehttp.ValidateURL(r.PublishedURL, opts); err != nil {
		return err
	}
	u, err := url.Parse(r.PublishedURL)
	if err != nil || !strings.HasPrefix(u.Hostname(), r.SiteKey+".") || !strings.HasPrefix(u.Path, "/article/") {
		return permanentf("正式链接与站点不匹配")
	}
	req, err := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
	if err != nil {
		return err
	}
	client := safehttp.NewClient(opts)
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	defer client.CloseIdleConnections()
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil || resp.StatusCode != 200 || !bytes.Contains(body, []byte(fmt.Sprintf(`data-article-id="%d"`, r.ArticleID))) {
		return errors.New("正式文章尚未验证，请稍后复查原链接")
	}
	return nil
}
