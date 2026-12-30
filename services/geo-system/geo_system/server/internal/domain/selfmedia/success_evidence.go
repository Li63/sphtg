package selfmedia

import (
	"net/url"
	"regexp"
	"strings"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
)

var (
	directArticleTokenRE = regexp.MustCompile(`^[A-Za-z0-9_-]{3,}$`)
	directNumericIDRE    = regexp.MustCompile(`^\d{3,}$`)
	directNumericID6RE   = regexp.MustCompile(`^\d{6,}$`)
)

const (
	finalClickSubmitted             = "final_click_submitted"
	successEvidenceURLMaxLength     = 2048
	successEvidenceURLAllowFragment = false
	// publish_records.published_url is VARCHAR(500). Keep this invariant close
	// to evidence normalization so a URL-only success can never be silently
	// truncated by MySQL into evidence that no longer identifies an article.
	persistedPublishedURLMaxLength = 500
)

var platformPostIDPlaceholders = map[string]struct{}{
	"": {}, "0": {}, "true": {}, "false": {}, "success": {}, "succeeded": {},
	"successful": {}, "published": {}, "draft": {}, "unknown": {}, "dry-run": {},
	"accepted": {}, "ok": {}, "done": {}, "submitted": {},
}

var successArticleURLDomains = map[string][]string{
	"baijiahao": {"baijiahao.baidu.com"}, "bilibili": {"www.bilibili.com"},
	"csdn": {"blog.csdn.net"}, "douyin": {"www.douyin.com"}, "douyin_article": {"www.douyin.com"},
	"eastmoney": {"caifuhao.eastmoney.com"}, "jianshu": {"www.jianshu.com"}, "lieju": {"www.lieju.com"},
	"netease": {"www.163.com"}, "qiehao": {"new.qq.com"}, "smzdm": {"post.smzdm.com"},
	"sohu": {"www.sohu.com"}, "taojianghu": {"jianghu.taobao.com"},
	"topnews": {"www.topnews.cn"}, "toutiao": {"www.toutiao.com"},
	"tonghuashun": {"t.10jqka.com.cn"},
	"weixin_mp":   {"mp.weixin.qq.com"}, "xiaohongshu": {"www.xiaohongshu.com"},
	"yidian": {"www.yidianzixun.com"}, "zhihu": {"zhuanlan.zhihu.com"},
}

var successArticleURLIDPatterns = map[string][]*regexp.Regexp{
	"baijiahao":      {regexp.MustCompile(`[?&](?:id|nid)=([0-9]+)(?:&|$)`)},
	"bilibili":       {regexp.MustCompile(`(?i)/(?:opus/|read/cv)([A-Za-z0-9_-]+)(?:/|$)`)},
	"csdn":           {regexp.MustCompile(`(?i)/article/details/([0-9]+)(?:/|$)`)},
	"douyin":         {regexp.MustCompile(`(?i)/note/([A-Za-z0-9_-]+)(?:/|$)`)},
	"douyin_article": {regexp.MustCompile(`(?i)/note/([A-Za-z0-9_-]+)(?:/|$)`)},
	"eastmoney":      {regexp.MustCompile(`(?i)/news/([A-Za-z0-9_-]+)(?:/|$)`)},
	"jianshu":        {regexp.MustCompile(`(?i)/p/([A-Za-z0-9_-]+)(?:/|$)`)},
	"lieju": {
		regexp.MustCompile(`[?&](?:id|infoid|info_id|postid|post_id|aid)=([0-9]+)(?:&|$)`),
		regexp.MustCompile(`(?i)/([0-9]+)\.html(?:/|$)`),
	},
	"netease":    {regexp.MustCompile(`(?i)/(?:dy/)?article/([A-Za-z0-9_-]+)(?:\.html|/|$)`)},
	"qiehao":     {regexp.MustCompile(`(?i)/rain/a/([A-Za-z0-9_-]+)(?:/|$)`)},
	"smzdm":      {regexp.MustCompile(`(?i)/p/([A-Za-z0-9_-]+)(?:/|$)`)},
	"sohu":       {regexp.MustCompile(`(?i)/a/([A-Za-z0-9_-]+)(?:/|$)`)},
	"taojianghu": {regexp.MustCompile(`(?i)/detail/[A-Za-z0-9_-]+_([A-Za-z0-9_-]+)(?:/|$)`)},
	"topnews":    {regexp.MustCompile(`(?i)/(?:article|content|detail)/([A-Za-z0-9_-]+)(?:/|$)`)},
	"tonghuashun": {
		regexp.MustCompile(`(?i)/pid_([0-9]+)\.shtml(?:/|$)`),
		regexp.MustCompile(`[?&]pid=([0-9]+)(?:&|$)`),
	},
	"toutiao": {
		regexp.MustCompile(`(?i)/(?:article|item)/([0-9]+)(?:/|$)`),
		regexp.MustCompile(`[?&]pgc_id=([0-9]+)(?:&|$)`),
	},
	"weixin_mp": {
		regexp.MustCompile(`(?i)/s/([A-Za-z0-9_-]+)(?:/|$)`),
		regexp.MustCompile(`[?&]mid=([0-9]+)(?:&|$)`),
		regexp.MustCompile(`[?&]__biz=([A-Za-z0-9_-]+)(?:&|$)`),
	},
	"xiaohongshu": {regexp.MustCompile(`(?i)/explore/([A-Za-z0-9_-]+)(?:/|$)`)},
	"yidian":      {},
	"zhihu":       {regexp.MustCompile(`(?i)/p/([A-Za-z0-9_-]+)(?:/|$)`)},
}

// validatedCanonicalArticleURL accepts only an HTTPS article/detail URL on the
// expected platform. Domain-only, creator-management, editor, draft and generic
// list links are rejected even when they use an allowed platform hostname.
func validatedCanonicalArticleURL(platformCode, value string) string {
	raw := strings.TrimSpace(value)
	if raw == "" || len(raw) > successEvidenceURLMaxLength {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Hostname() == "" ||
		u.User != nil || u.Port() != "" || (!successEvidenceURLAllowFragment && u.Fragment != "") {
		return ""
	}
	if !hostMatchesSuccessEvidenceContract(u.Hostname(), successArticleURLDomains[strings.TrimSpace(platformCode)]) {
		return ""
	}
	// Python urlsplit keeps percent escapes in path. Use the escaped form here
	// too, and reject encoded paths so both runtimes apply the same route regex
	// to the same bytes instead of Go accepting a decoded token.
	path := strings.TrimSpace(u.EscapedPath())
	if strings.Contains(path, "%") {
		return ""
	}
	lowerPath := strings.ToLower(path)
	pathMatches := func(pattern string) bool { return regexp.MustCompile(pattern).MatchString(path) }

	valid := false
	switch strings.TrimSpace(platformCode) {
	case "baijiahao":
		valid = lowerPath == "/s" && (directNumericID6RE.MatchString(u.Query().Get("id")) || directNumericID6RE.MatchString(u.Query().Get("nid")))
	case "bilibili":
		valid = pathMatches(`(?i)^/(?:opus/[A-Za-z0-9_-]{3,}|read/cv[A-Za-z0-9_-]{3,})(?:/|$)`)
	case "csdn":
		valid = pathMatches(`(?i)^/[^/]+/article/details/[A-Za-z0-9_-]{3,}(?:/|$)`)
	case "douyin", "douyin_article":
		valid = pathMatches(`(?i)^/note/[A-Za-z0-9_-]{3,}(?:/|$)`)
	case "eastmoney":
		valid = pathMatches(`(?i)^/news/[A-Za-z0-9_-]{3,}(?:/|$)`)
	case "jianshu":
		valid = pathMatches(`(?i)^/p/[A-Za-z0-9_-]{3,}(?:/|$)`)
	case "lieju":
		valid = pathMatches(`(?i)^/(?:[^/]+/)*\d{5,}\.html(?:/|$)`)
	case "netease":
		valid = pathMatches(`(?i)^/(?:dy/)?article/[A-Za-z0-9_-]{3,}(?:\.html|/|$)`)
	case "qiehao":
		valid = pathMatches(`(?i)^/rain/a/[A-Za-z0-9_-]{3,}(?:/|$)`)
	case "smzdm":
		valid = pathMatches(`(?i)^/p/[A-Za-z0-9_-]{3,}(?:/|$)`)
	case "sohu":
		valid = pathMatches(`(?i)^/a/[A-Za-z0-9_-]{3,}(?:/|$)`)
	case "taojianghu":
		valid = pathMatches(`(?i)^/detail/[A-Za-z0-9_-]{3,}(?:/|$)`)
	case "topnews":
		valid = pathMatches(`(?i)^/(?:article|content|detail)/[A-Za-z0-9_-]{3,}(?:/|$)`)
	case "tonghuashun":
		pids := u.Query()["pid"]
		valid = (pathMatches(`(?i)^/pid_[0-9]{3,40}\.shtml$`) && len(pids) == 0) ||
			(lowerPath == "/m/post/articleshare/articleshare.html" && len(pids) == 1 && validStablePlatformPostID("tonghuashun", pids[0]))
	case "toutiao":
		valid = pathMatches(`(?i)^/(?:article|item)/[A-Za-z0-9_-]{3,}(?:/|$)`)
	case "weixin_mp":
		valid = strings.EqualFold(u.Hostname(), "mp.weixin.qq.com") &&
			(pathMatches(`(?i)^/s/[A-Za-z0-9_-]{3,}/?$`) || (lowerPath == "/s" &&
				(directNumericIDRE.MatchString(u.Query().Get("mid")) || directArticleTokenRE.MatchString(u.Query().Get("__biz")))))
	case "xiaohongshu":
		valid = pathMatches(`(?i)^/explore/[A-Za-z0-9_-]{3,}(?:/|$)`)
	case "yidian":
		valid = pathMatches(`(?i)^/article/(?:detail/)?[A-Za-z0-9_-]{3,}(?:/|$)`)
	case "zhihu":
		valid = pathMatches(`(?i)^/p/[A-Za-z0-9_-]{3,}(?:/|$)`)
	}
	if !valid {
		return ""
	}
	u.Scheme = "https"
	u.Host = strings.ToLower(u.Host)
	return u.String()
}

func hostMatchesSuccessEvidenceContract(host string, allowed []string) bool {
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	for _, expected := range allowed {
		if host == strings.TrimSuffix(strings.ToLower(strings.TrimSpace(expected)), ".") {
			return true
		}
	}
	return false
}

func persistedCanonicalArticleURL(platformCode, value string) string {
	canonical := validatedCanonicalArticleURL(platformCode, value)
	if canonical == "" || len(canonical) > persistedPublishedURLMaxLength {
		return ""
	}
	return canonical
}

func stablePostIDFromCanonicalArticleURL(platformCode, canonical string) string {
	if canonical == "" || validatedCanonicalArticleURL(platformCode, canonical) != canonical {
		return ""
	}
	if strings.TrimSpace(platformCode) == "tonghuashun" && strings.HasPrefix(strings.ToLower(canonical), "https://t.10jqka.com.cn/pid_") {
		canonical, _, _ = strings.Cut(canonical, "?")
	}
	for _, pattern := range successArticleURLIDPatterns[strings.TrimSpace(platformCode)] {
		match := pattern.FindStringSubmatch(canonical)
		if len(match) > 1 && validStablePlatformPostID(platformCode, match[1]) {
			return match[1]
		}
	}
	return ""
}

func validatedOnlinePublishSuccessReceipt(result platform.PublishResult) bool {
	return strings.TrimSpace(result.SubmissionReceipt) == finalClickSubmitted || validatedPostSubmitNavigationReceipt(result)
}

func validatedPostSubmitNavigationReceipt(result platform.PublishResult) bool {
	if strings.TrimSpace(result.SubmissionReceipt) != "post_submit_navigation" {
		return false
	}
	switch strings.TrimSpace(result.NavigationTargetKind) {
	case "article", "submitted_list", "success_page":
	default:
		return false
	}
	switch strings.TrimSpace(result.NavigationPageSource) {
	case "same_tab", "new_tab":
		return true
	default:
		return false
	}
}

func validatedPublishSuccessEvidence(platformCode string, result platform.PublishResult) (string, string, bool) {
	postID := strings.TrimSpace(result.PlatformPostID)
	if validStablePlatformPostID(platformCode, postID) {
		// A stable response ID is independently sufficient, but an unrelated
		// management/editor URL, an over-width URL, or a direct URL carrying a
		// different stable ID must never be persisted as the public article link.
		for _, candidate := range []string{result.URL, result.PreviewURL} {
			canonical := persistedCanonicalArticleURL(platformCode, candidate)
			if canonical == "" {
				continue
			}
			if extracted := stablePostIDFromCanonicalArticleURL(platformCode, canonical); extracted != "" && extracted != postID {
				continue
			}
			return postID, canonical, true
		}
		return postID, "", true
	}
	for _, candidate := range []string{result.URL, result.PreviewURL} {
		canonical := persistedCanonicalArticleURL(platformCode, candidate)
		if canonical == "" {
			continue
		}
		if strings.HasPrefix(postID, "url:") {
			if postID != "url:"+canonical {
				continue
			}
			return "", canonical, true
		} else if postID != "" && !placeholderPlatformPostID(postID) {
			continue
		}
		if extracted := stablePostIDFromCanonicalArticleURL(platformCode, canonical); extracted != "" {
			return extracted, canonical, true
		}
		return "", canonical, true
	}
	// A platform may accept a submission for review before assigning a public
	// article URL or an exposed post ID. Only a publisher's explicit, scoped
	// receipt from this final submission can establish success without either.
	if _, supported := successArticleURLDomains[strings.TrimSpace(platformCode)]; supported {
		switch strings.TrimSpace(result.SubmissionReceipt) {
		case "publish_api_accepted", "scoped_success_ui", "post_submit_content_list", finalClickSubmitted:
			return "", "", true
		case "post_submit_navigation":
			if validatedPostSubmitNavigationReceipt(result) {
				return "", "", true
			}
		}
	}
	return "", "", false
}

func placeholderPlatformPostID(value string) bool {
	_, found := platformPostIDPlaceholders[strings.ToLower(strings.TrimSpace(value))]
	return found
}
