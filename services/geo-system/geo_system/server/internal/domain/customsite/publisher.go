// publisher.go 单条发布记录的执行:解密凭据 → 装配内容/图片 → 按接入类型 HTTP 直发。
//
// 错误分永久/可重试两类:permanentError(凭据错/站点删停/业务拒绝)直接 failed 不再重试;
// 其余(网络抖动/5xx/超时)由 reconciler 按退避排程重试。
package customsite

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/article"
	"github.com/yuanxujie/geo-system/internal/domain/keywordgroup"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
)

// permanentError 永久失败(重试也不会好):凭据/权限/配置/业务拒绝类。
type permanentError struct{ err error }

func (e permanentError) Error() string { return e.err.Error() }
func (e permanentError) Unwrap() error { return e.err }

func permanentf(format string, a ...any) error {
	return permanentError{err: fmt.Errorf(format, a...)}
}

func isPermanent(err error) bool {
	var p permanentError
	return errors.As(err, &p)
}

// 单图/整包体积护栏:webhook base64 内联会膨胀 ~33%,超限图降级为外链 URL,不拦整篇。
const (
	maxInlineImageBytes = 5 << 20  // 单图 5MB
	maxPayloadImageSum  = 20 << 20 // 一篇累计 20MB
)

// imagesWaitCap 配图门禁最久等多久:自动任务开「正文自动插图」时,派发那一刻正文还带
// inline://N 占位符(imagejob 异步替换)。超过仍未齐(生图卡死/失败)就剥掉残留占位符照发,
// 宁可少图也别永远 pending(口径对齐 batchpublish.imageWaitCap)。
const imagesWaitCap = 30 * time.Minute

// errImagesNotReady 等待型哨兵:配图未齐 → reconciler 翻回 pending 短退避,不消耗失败重试次数。
var errImagesNotReady = errors.New("配图生成中,补图完成后自动发布")

// publishOutcome 发布成功的回执。
type publishOutcome struct {
	Cluster      *clusterReceipt
	PublishedURL string
	PostID       string
}

// executeRecord 执行一条 pending→running 的发布记录。调用方(reconciler)负责状态机流转。
func (s *Service) executeRecord(ctx context.Context, rec *publish.Record) (*publishOutcome, error) {
	// 认证域二次门禁:发出第一个外部请求前复查(堵「派发后认证被驳回」的窗口)。
	// 归永久失败:重试也不会好;认证通过后由用户重新派发/点重试。
	if err := s.tenants.EnsureCertVerified(rec.TenantID); err != nil {
		return nil, permanentf("企业认证未通过,发布已拦截:%v", err)
	}
	site, err := s.dispatchSite(rec.TenantID, rec.AccountID, false)
	if err != nil {
		return nil, permanentf("站点配置已删除,无法发布")
	}
	if site.Enabled != 1 {
		return nil, permanentf("站点已停用,发布终止(重新启用后可到发布记录点「重试」)")
	}
	art, err := s.articles.Get(rec.TenantID, rec.ArticleID)
	if err != nil {
		return nil, permanentf("文章不存在或已删除")
	}
	html := articleHTML(art)
	if html == "" {
		return nil, permanentf("文章正文为空,无法发布")
	}
	// 配图门禁:正文还带 inline:// 占位符 = 插图仍在异步生成,发出去是坏文本。
	// 记录创建后 30min 内等待型重挂(不吃重试次数);超时兜底剥掉残留占位符照发。
	if strings.Contains(html, article.InlinePlaceholderPrefix) ||
		(site.WHFormat == "markdown" && strings.Contains(art.ContentMD, article.InlinePlaceholderPrefix)) {
		if time.Since(rec.CreatedAt) < imagesWaitCap {
			return nil, errImagesNotReady
		}
		if site.SiteType == TypeCluster {
			return nil, permanentf("正文配图尚未就绪，请补齐后重试")
		}
		html = stripInlinePlaceholders(html)
	}

	switch site.SiteType {
	case TypeCluster:
		return s.publishCluster(ctx, site, art, html, rec)
	case TypeWordPress:
		return s.publishWordPress(ctx, site, art, html, rec.ID)
	case TypeWebhook, TypePbootCMS, TypeEyouCMS:
		// CMS 插件走同一签名协议;接收端是我方官方插件,按 category 挂栏目入库。
		return s.publishWebhook(ctx, site, art, html, rec.ID, false)
	default:
		return nil, permanentf("未知接入类型 %s", site.SiteType)
	}
}

// decryptWP 解出 WP 应用密码。
func (s *Service) decryptWP(site *SiteConfig) (string, error) {
	if site.WPAppPasswordCipher == "" {
		return "", permanentf("WordPress 应用密码未配置")
	}
	plain, err := s.cipher.DecryptWithAAD(site.WPAppPasswordCipher, []byte(cipherAAD))
	if err != nil {
		return "", permanentf("凭据解密失败,请重新填写应用密码")
	}
	return string(plain), nil
}

// decryptWH 解出 webhook 签名密钥。
func (s *Service) decryptWH(site *SiteConfig) (string, error) {
	if site.WHSecretCipher == "" {
		return "", permanentf("Webhook 签名密钥未配置")
	}
	plain, err := s.cipher.DecryptWithAAD(site.WHSecretCipher, []byte(cipherAAD))
	if err != nil {
		return "", permanentf("凭据解密失败,请重新填写签名密钥")
	}
	return string(plain), nil
}

// publishWordPress 发布到 WordPress:upload 模式先把正文图逐张传媒体库并改写 URL、封面设 featured。
func (s *Service) publishWordPress(ctx context.Context, site *SiteConfig, art *article.Article, html string, recID int64) (*publishOutcome, error) {
	password, err := s.decryptWP(site)
	if err != nil {
		return nil, err
	}
	// 上传多图可能慢,客户端超时给足;整体仍受 reconciler 的执行超时兜底。
	wp := newWPClient(site.WPBaseURL, site.WPUsername, password, 60*time.Second)

	var featuredID int64
	if site.ImageMode == "upload" {
		imgs, ierr := s.collectLocalImages(ctx, recID, html, strings.TrimSpace(art.CoverURL))
		if ierr == nil {
			defer imgs.cleanup()
			uploaded := map[string]string{} // 本地路径 → WP source_url(封面与正文同图只传一次)
			for _, origURL := range imgs.Order {
				local := imgs.Inline[origURL]
				if local == "" {
					continue
				}
				srcURL, has := uploaded[local]
				if !has {
					data, rerr := os.ReadFile(local)
					if rerr != nil || len(data) == 0 {
						continue
					}
					_, srcURL, err = wp.UploadMedia(ctx, local, data)
					if err != nil {
						// 单图失败不拦整篇:该图降级为绝对外链。凭据类永久错误除外(后续必然全败,直接返回)。
						if isPermanent(err) {
							return nil, err
						}
						continue
					}
					uploaded[local] = srcURL
				}
				html = strings.ReplaceAll(html, origURL, srcURL)
			}
			if imgs.CoverPath != "" {
				if data, rerr := os.ReadFile(imgs.CoverPath); rerr == nil && len(data) > 0 {
					if id, _, uerr := wp.UploadMedia(ctx, imgs.CoverPath, data); uerr == nil {
						featuredID = id
					}
				}
			}
		}
		// 未被上传替换的残余相对路径,绝对化兜底(对方至少能显示外链图)。
		html = s.absolutizeRefs(html)
	} else {
		html = s.absolutizeRefs(html)
	}

	var tagIDs []int64
	if site.WPTags != "" {
		tagIDs = wp.ensureTags(ctx, splitTags(site.WPTags))
	}
	postID, link, err := wp.CreatePost(ctx, wpPostInput{
		Title:       strings.TrimSpace(art.Title),
		ContentHTML: html,
		Excerpt:     buildPlainSummary(art, html),
		Status:      site.PublishStatus,
		// 稳定远端标识(与 webhook 的 source_id 同物):对方成功但响应丢失时,
		// 重试按 slug 查重收敛到同一篇,不再重复建文。
		Slug:          "geo-art-" + strconv.FormatInt(art.ID, 10),
		CategoryID:    site.WPCategoryID,
		TagIDs:        tagIDs,
		FeaturedMedia: featuredID,
	})
	if err != nil {
		return nil, err
	}
	return &publishOutcome{PublishedURL: link, PostID: strconv.FormatInt(postID, 10)}, nil
}

// publishWebhook 推送到客户站点接收端。isTest=true 时强制 draft 并打测试 source_id。
func (s *Service) publishWebhook(ctx context.Context, site *SiteConfig, art *article.Article, html string, recID int64, isTest bool) (*publishOutcome, error) {
	secret, err := s.decryptWH(site)
	if err != nil {
		return nil, err
	}
	timeout := time.Duration(site.WHTimeoutSec) * time.Second
	wh := newWebhookClient(site.WHURL, secret, site.WHHeaders, timeout)

	title := strings.TrimSpace(art.Title)
	summary := buildPlainSummary(art, html)
	payload := whArticle{
		Title:          title,
		Summary:        summary,
		SEOTitle:       title,
		SEODescription: summary,
		Keywords:       resolveArticleKeywords(art, html, s.articleGroupKeywords(ctx, art)),
		Category:       strings.TrimSpace(site.CMSCategoryID),
		PublishStatus:  site.PublishStatus,
		SourceID:       "art-" + strconv.FormatInt(art.ID, 10),
		Cover:          whCover{Mode: "none"},
	}
	// CMS 插件类站点无栏目不发(Dispatch 已拦,这里兜底防绕过;插件端同样会拒)。
	if IsCMSPlugin(site.SiteType) && payload.Category == "" {
		return nil, permanentf("未选择默认栏目:请到「自定义站点」先「测试连接」拉取栏目,再编辑站点选定")
	}
	if isTest {
		payload.PublishStatus = "draft"
		payload.SourceID = "test-" + strconv.FormatInt(site.ID, 10) + "-" + strconv.FormatInt(time.Now().Unix(), 10)
	}

	if site.WHFormat == "markdown" && strings.TrimSpace(art.ContentMD) != "" {
		payload.ContentMD = stripInlinePlaceholders(art.ContentMD)
	} else {
		payload.ContentHTML = s.absolutizeRefs(html)
	}

	coverURL := strings.TrimSpace(art.CoverURL)
	if site.ImageMode == "upload" {
		imgs, ierr := s.collectLocalImages(ctx, recID, html, coverURL)
		if ierr == nil {
			defer imgs.cleanup()
			var sum int
			for _, origURL := range imgs.Order {
				local := imgs.Inline[origURL]
				if local == "" {
					continue
				}
				data, rerr := os.ReadFile(local)
				if rerr != nil || len(data) == 0 {
					continue
				}
				placeholder := origURL
				if payload.ContentHTML != "" {
					placeholder = s.absolutizeOne(origURL)
				}
				// 体积护栏:超限图降级外链,绝不无限膨胀请求体。
				if len(data) > maxInlineImageBytes || sum+len(data) > maxPayloadImageSum {
					payload.Images = append(payload.Images, whArticleImage{
						PlaceholderURL: placeholder, Mode: "url", URL: s.absolutizeOne(origURL),
					})
					continue
				}
				sum += len(data)
				payload.Images = append(payload.Images, whArticleImage{
					PlaceholderURL: placeholder,
					Mode:           "base64",
					Data:           base64.StdEncoding.EncodeToString(data),
					MIME:           mimeByExt(local),
				})
			}
			if imgs.CoverPath != "" {
				if data, rerr := os.ReadFile(imgs.CoverPath); rerr == nil && len(data) > 0 && len(data) <= maxInlineImageBytes {
					payload.Cover = whCover{Mode: "base64", Data: base64.StdEncoding.EncodeToString(data), MIME: mimeByExt(imgs.CoverPath)}
				}
			}
		}
		if payload.Cover.Mode == "none" && coverURL != "" {
			payload.Cover = whCover{Mode: "url", URL: s.absolutizeOne(coverURL)}
		}
	} else if coverURL != "" {
		payload.Cover = whCover{Mode: "url", URL: s.absolutizeOne(coverURL)}
	}

	resp, err := wh.Publish(ctx, payload)
	if err != nil {
		return nil, err
	}
	return &publishOutcome{PublishedURL: strings.TrimSpace(resp.URL), PostID: strings.TrimSpace(resp.ID)}, nil
}

func (s *Service) articleGroupKeywords(ctx context.Context, art *article.Article) []string {
	if art.KeywordGroupID <= 0 || s.db == nil {
		return nil
	}
	group, err := keywordgroup.NewService(s.db.WithContext(ctx)).Get(art.TenantID, art.KeywordGroupID)
	if err != nil {
		return nil
	}
	words := []string{group.Name}
	dims := keywordgroup.ParseDimensions(group.Dimensions)
	if dims != nil {
		words = append(words, dims.Core...)
	} else {
		words = append(words, parseKeywords(group.PrimaryKeywords)...)
	}
	switch group.ExpandMode {
	case keywordgroup.ExpandModeManual:
		words = append(words, parseKeywords(group.ManualKeywords)...)
	case keywordgroup.ExpandModeAI, "":
		words = append(words, parseKeywords(group.AIKeywords)...)
	}
	if dims != nil {
		words = append(words, dims.Industry...)
		words = append(words, dims.Region...)
	} else {
		words = append(words, parseKeywords(group.SubKeywords)...)
	}
	return words
}

// splitTags 逗号(中英)分隔的标签串 → 去空去重列表。
func splitTags(s string) []string {
	fields := strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == '，' })
	seen := map[string]bool{}
	var out []string
	for _, f := range fields {
		f = strings.TrimSpace(f)
		if f == "" || seen[f] {
			continue
		}
		seen[f] = true
		out = append(out, f)
	}
	return out
}

// keywordsOf 文章 keywords JSON(["a","b"])→ 字符串列表;解析失败返回空。
func keywordsOf(art *article.Article) []string {
	return parseKeywords(art.Keywords)
}

func parseKeywords(raw json.RawMessage) []string {
	var ks []string
	if len(raw) == 0 || json.Unmarshal(raw, &ks) != nil {
		return nil
	}
	return ks
}
