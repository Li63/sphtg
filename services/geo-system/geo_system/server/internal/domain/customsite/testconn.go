// testconn.go 「测试连接」与「发测试稿」:配置保存前后的端到端自助验证,失败给确切报错。
package customsite

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// TestResult 测试连接结果。
type TestResult struct {
	ClusterSites []clusterChoice `json:"cluster_sites,omitempty"`
	OK           bool            `json:"ok"`
	Detail       string          `json:"detail"`
	// Categories 仅 WordPress:凭据验证通过后拉回远端分类,前端据此渲染「默认分类」下拉。
	Categories []WPCategory `json:"categories,omitempty"`
	// CMSCategories 仅 pbootcms/eyoucms:插件 ping 带回的远端栏目(id=Pboot scode / Eyou typeid),
	// 前端据此渲染「默认栏目」下拉(与 WP 的 Categories 分开:id 类型不同,字符串 vs 数字)。
	CMSCategories []CMSCategory `json:"cms_categories,omitempty"`
}

// TestConnection 按接入类型探活:WP=验证凭据+拉分类;webhook=签名 ping。结果留痕到配置行。
func (s *Service) TestConnection(ctx context.Context, tenantID, siteID int64) (*TestResult, error) {
	site, err := s.Get(tenantID, siteID)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	res := &TestResult{}
	switch site.SiteType {
	case TypeCluster:
		client, err := s.newClusterClient(site)
		if err != nil {
			return nil, err
		}
		defer client.http.CloseIdleConnections()
		info, err := client.info(ctx, site)
		if err != nil {
			s.markTestResult(site.ID, false, err.Error())
			return nil, err
		}
		res.OK = true
		var catalog struct{ Choices []clusterChoice }
		if err := client.request(ctx, "geo/sites?choices=1", "", "", nil, &catalog); err != nil {
			return nil, err
		}
		res.ClusterSites = catalog.Choices
		res.Detail = fmt.Sprintf("站群已连接 · %s · 企业 %s · %d 个站点", info.Environment, info.TenantID, info.Total)
	case TypeWordPress:
		password, derr := s.decryptWP(site)
		if derr != nil {
			s.markTestResult(site.ID, false, derr.Error())
			return nil, derr
		}
		wp := newWPClient(site.WPBaseURL, site.WPUsername, password, 20*time.Second)
		user, merr := wp.Me(ctx)
		if merr != nil {
			s.markTestResult(site.ID, false, merr.Error())
			return nil, fmt.Errorf("连接失败(%s):%w", hostOf(site.WPBaseURL), merr)
		}
		res.OK = true
		res.Detail = "凭据有效,当前用户:" + user.Name
		if cats, cerr := wp.Categories(ctx); cerr == nil {
			res.Categories = cats
		}
	case TypeWebhook:
		secret, derr := s.decryptWH(site)
		if derr != nil {
			s.markTestResult(site.ID, false, derr.Error())
			return nil, derr
		}
		wh := newWebhookClient(site.WHURL, secret, site.WHHeaders, time.Duration(site.WHTimeoutSec)*time.Second)
		pong, perr := wh.Ping(ctx)
		if perr != nil {
			s.markTestResult(site.ID, false, perr.Error())
			return nil, fmt.Errorf("连接失败(%s):%w", hostOf(site.WHURL), perr)
		}
		res.OK = true
		res.Detail = "接收端连通,签名校验通过"
		if len(pong.Categories) > 0 {
			res.CMSCategories = pong.Categories
			res.Detail += fmt.Sprintf(",拉取到 %d 个栏目,可回「编辑」里选择默认栏目", len(pong.Categories))
		}
	case TypePbootCMS, TypeEyouCMS:
		secret, derr := s.decryptWH(site)
		if derr != nil {
			s.markTestResult(site.ID, false, derr.Error())
			return nil, derr
		}
		wh := newWebhookClient(site.WHURL, secret, nil, time.Duration(site.WHTimeoutSec)*time.Second)
		pong, perr := wh.Ping(ctx)
		if perr != nil {
			s.markTestResult(site.ID, false, perr.Error())
			return nil, fmt.Errorf("连接失败(%s):%w(请确认插件已上传到网站根目录且密钥一致)", hostOf(site.WHURL), perr)
		}
		// 插件身份核对:装了 Pboot 插件却选了 EyouCMS(或反之)要在测试期就点破,别等发布才失败。
		if pong.CMS != "" && pong.CMS != site.SiteType {
			msg := fmt.Sprintf("插件类型不匹配:站点选择的是 %s,对方运行的是 %s 插件,请下载对应插件重新上传", cmsLabel(site.SiteType), cmsLabel(pong.CMS))
			s.markTestResult(site.ID, false, msg)
			return nil, permanentf("%s", msg)
		}
		res.OK = true
		res.Detail = "插件连通,签名校验通过"
		if pong.Version != "" {
			res.Detail += ",检测到 " + cmsLabel(site.SiteType) + " " + pong.Version
		}
		res.CMSCategories = pong.Categories
		if len(pong.Categories) == 0 {
			res.Detail += ";未拉取到可用栏目,请先到 CMS 后台创建文章栏目"
		} else {
			res.Detail += fmt.Sprintf(",拉取到 %d 个栏目,可回「编辑」里选择默认栏目", len(pong.Categories))
		}
		if pong.Limits != nil && pong.Limits.PostMaxSize != "" {
			res.Detail += ";对方 PHP post_max_size=" + pong.Limits.PostMaxSize + "(如需随文传大图,建议 ≥ 32M)"
		}
	default:
		return nil, permanentf("未知接入类型")
	}
	s.markTestResult(site.ID, true, "")
	return res, nil
}

// TestPublish 发一篇固定测试稿做端到端验证:WP 强制 draft(不污染正式内容);
// webhook 走正式协议但 publish_status=draft + 测试 source_id,客户端可识别丢弃或存草稿。
func (s *Service) TestPublish(ctx context.Context, tenantID, siteID int64) (*TestResult, error) {
	site, err := s.Get(tenantID, siteID)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()

	title := "【接入测试】GEO 系统连接测试(可删除)"
	body := "<p>这是一篇由 GEO 系统发出的接入测试稿,用于验证「自定义站点」发布链路。看到本文说明接入成功,可放心删除。</p>"

	switch site.SiteType {
	case TypeWordPress:
		password, derr := s.decryptWP(site)
		if derr != nil {
			return nil, derr
		}
		wp := newWPClient(site.WPBaseURL, site.WPUsername, password, 30*time.Second)
		postID, link, perr := wp.CreatePost(ctx, wpPostInput{
			Title: title, ContentHTML: body, Status: "draft", CategoryID: site.WPCategoryID,
		})
		if perr != nil {
			s.markTestResult(site.ID, false, perr.Error())
			return nil, fmt.Errorf("测试稿发送失败:%w", perr)
		}
		s.markTestResult(site.ID, true, "")
		detail := "测试稿已存入对方站草稿箱(ID " + strconv.FormatInt(postID, 10) + "),请到 WP 后台确认后删除"
		if strings.TrimSpace(link) != "" {
			detail += ":" + link
		}
		return &TestResult{OK: true, Detail: detail}, nil
	case TypeWebhook, TypePbootCMS, TypeEyouCMS:
		if IsCMSPlugin(site.SiteType) && strings.TrimSpace(site.CMSCategoryID) == "" {
			return nil, permanentf("未选择默认栏目:请先「测试连接」拉取栏目并在「编辑」里选定,再发测试稿")
		}
		secret, derr := s.decryptWH(site)
		if derr != nil {
			return nil, derr
		}
		wh := newWebhookClient(site.WHURL, secret, site.WHHeaders, time.Duration(site.WHTimeoutSec)*time.Second)
		payload := whArticle{
			Title:         title,
			ContentHTML:   body,
			Category:      strings.TrimSpace(site.CMSCategoryID),
			PublishStatus: "draft",
			SourceID:      "test-" + strconv.FormatInt(site.ID, 10) + "-" + strconv.FormatInt(time.Now().Unix(), 10),
			Cover:         whCover{Mode: "none"},
		}
		if site.WHFormat == "markdown" {
			payload.ContentHTML = ""
			payload.ContentMD = "这是一篇由 GEO 系统发出的接入测试稿,用于验证「自定义站点」发布链路。看到本文说明接入成功,可放心删除。"
		}
		resp, perr := wh.Publish(ctx, payload)
		if perr != nil {
			s.markTestResult(site.ID, false, perr.Error())
			return nil, fmt.Errorf("测试稿发送失败:%w", perr)
		}
		s.markTestResult(site.ID, true, "")
		detail := "测试稿已被接收端受理"
		if IsCMSPlugin(site.SiteType) {
			detail = "测试稿已写入对方站(隐藏/待审状态,不会出现在前台),请到 " + cmsLabel(site.SiteType) + " 后台确认后删除"
		}
		if strings.TrimSpace(resp.URL) != "" {
			detail += ":" + resp.URL
		}
		return &TestResult{OK: true, Detail: detail}, nil
	}
	return nil, permanentf("未知接入类型")
}

// cmsLabel 类型码 → 展示名。
func cmsLabel(t string) string {
	switch t {
	case TypePbootCMS:
		return "PbootCMS"
	case TypeEyouCMS:
		return "EyouCMS"
	case TypeWordPress:
		return "WordPress"
	}
	return t
}
