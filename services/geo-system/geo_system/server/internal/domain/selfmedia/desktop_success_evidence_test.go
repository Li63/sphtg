package selfmedia

import "testing"

func TestNormalizeDesktopSuccessEvidencePlatformMatrix(t *testing.T) {
	tests := []struct {
		platform string
		rawURL   string
		wantID   string
		wantURL  string
	}{
		{"toutiao", "https://WWW.TOUTIAO.COM/article/123456#result", "123456", "https://www.toutiao.com/article/123456"},
		{"csdn", "https://blog.csdn.net/example/article/details/234567", "234567", "https://blog.csdn.net/example/article/details/234567"},
		{"baijiahao", "https://baijiahao.baidu.com/s?z=2&id=345678&a=1", "345678", "https://baijiahao.baidu.com/s?a=1&id=345678&z=2"},
		{"jianshu", "https://www.jianshu.com/p/abcDEF123", "abcDEF123", "https://www.jianshu.com/p/abcDEF123"},
		{"sohu", "https://www.sohu.com/a/456789_100001", "456789_100001", "https://www.sohu.com/a/456789_100001"},
		{"zhihu", "https://zhuanlan.zhihu.com/p/123456789", "123456789", "https://zhuanlan.zhihu.com/p/123456789"},
		{"eastmoney", "https://caifuhao.eastmoney.com/news/20261029123456789", "20261029123456789", "https://caifuhao.eastmoney.com/news/20261029123456789"},
	}
	for _, test := range tests {
		t.Run(test.platform, func(t *testing.T) {
			gotID, gotURL, err := normalizeDesktopSuccessEvidence(test.platform, "", test.rawURL)
			if err != nil || gotID != test.wantID || gotURL != test.wantURL {
				t.Fatalf("normalizeDesktopSuccessEvidence()=(%q,%q,%v), want (%q,%q,nil)", gotID, gotURL, err, test.wantID, test.wantURL)
			}
		})
	}
}

func TestNormalizeDesktopSuccessEvidenceUsesAuditableDirectURLFallback(t *testing.T) {
	const raw = "https://blog.csdn.net/example/article/details/review-token"
	gotID, gotURL, err := normalizeDesktopSuccessEvidence("csdn", "", raw)
	if err != nil || gotID != "url:"+raw || gotURL != raw {
		t.Fatalf("fallback=(%q,%q,%v)", gotID, gotURL, err)
	}
}

func TestNormalizeDesktopSuccessEvidenceRejectsEmptyUnsafeOrMismatchedEvidence(t *testing.T) {
	tests := []struct {
		name, platform, id, rawURL string
	}{
		{"empty", "csdn", "", ""},
		{"ID without URL", "csdn", "234567", ""},
		{"foreign URL", "csdn", "", "https://evil.test/article/details/123456"},
		{"management URL", "csdn", "234567", "https://blog.csdn.net/manage/article"},
		{"mismatched ID", "sohu", "other-id", "https://www.sohu.com/a/456789_100001"},
		{"forged URL fallback", "jianshu", "url:https://www.jianshu.com/p/other", "https://www.jianshu.com/p/abc123"},
		{"unbound opaque ID", "csdn", "unbound-id", "https://blog.csdn.net/example/article/details/review-token"},
		{"zhihu wrong host", "zhihu", "", "https://www.zhihu.com/p/123456789"},
		{"zhihu editor", "zhihu", "", "https://zhuanlan.zhihu.com/write/p/123456789"},
		{"zhihu trailing slash", "zhihu", "", "https://zhuanlan.zhihu.com/p/123456789/"},
		{"zhihu tracking query", "zhihu", "", "https://zhuanlan.zhihu.com/p/123456789?source=write"},
		{"zhihu nonnumeric ID", "zhihu", "", "https://zhuanlan.zhihu.com/p/draft-token"},
		{"zhihu mismatched ID", "zhihu", "987654321", "https://zhuanlan.zhihu.com/p/123456789"},
		{"eastmoney wrong host", "eastmoney", "", "https://mp.eastmoney.com/news/20261029123456789"},
		{"eastmoney nested path", "eastmoney", "", "https://caifuhao.eastmoney.com/editor/news/20261029123456789"},
		{"eastmoney mismatched ID", "eastmoney", "different-id", "https://caifuhao.eastmoney.com/news/20261029123456789"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, _, err := normalizeDesktopSuccessEvidence(test.platform, test.id, test.rawURL); err == nil {
				t.Fatal("unsafe success evidence was accepted")
			}
		})
	}
}

func TestDesktopNewPlatformReceiptRequiresCausalEvidence(t *testing.T) {
	for _, test := range []struct {
		platform, receipt string
		want              bool
	}{
		{"zhihu", "post_submit_navigation", true},
		{"zhihu", "publish_api_accepted", false},
		{"zhihu", "", false},
		{"zhihu", "scoped_success_ui", false},
		{"eastmoney", "publish_api_accepted", true},
		{"eastmoney", "", false},
		{"eastmoney", "post_submit_content_list", false},
		{"eastmoney", "scoped_success_ui", false},
	} {
		if got := validDesktopPlatformReceipt(test.platform, test.receipt); got != test.want {
			t.Errorf("platform=%s receipt=%q: got %t, want %t", test.platform, test.receipt, got, test.want)
		}
	}
}

func TestDesktopCompletionEvidenceAcceptsPlatformBoundIDLessSubmission(t *testing.T) {
	for _, test := range []struct {
		platform string
		receipt  string
	}{
		{"csdn", "publish_api_accepted"},
		{"baijiahao", "scoped_success_ui"},
		{"toutiao", "publish_api_accepted"},
		{"eastmoney", "publish_api_accepted"},
	} {
		t.Run(test.platform, func(t *testing.T) {
			id, publishedURL, err := desktopCompletionEvidence(test.platform, test.receipt, "", "")
			if err != nil || id != "" || publishedURL != "" {
				t.Fatalf("idless submission=(%q,%q,%v), want empty identity and no error", id, publishedURL, err)
			}
		})
	}
}

func TestDesktopCompletionEvidenceRejectsUnboundIDLessSubmission(t *testing.T) {
	for _, test := range []struct {
		name, platform, receipt, id, publishedURL string
	}{
		{"csdn missing receipt", "csdn", "", "", ""},
		{"csdn generic UI", "csdn", "scoped_success_ui", "", ""},
		{"baijiahao wrong API receipt", "baijiahao", "publish_api_accepted", "", ""},
		{"baijiahao list route", "baijiahao", "post_submit_content_list", "", ""},
		{"toutiao generic UI", "toutiao", "scoped_success_ui", "", ""},
		{"eastmoney list route", "eastmoney", "post_submit_content_list", "", ""},
		{"zhihu article navigation without ID", "zhihu", "post_submit_navigation", "", ""},
		{"sohu API receipt", "sohu", "publish_api_accepted", "", ""},
		{"csdn ID without URL", "csdn", "publish_api_accepted", "123456", ""},
		{"toutiao URL without ID and not a direct article", "toutiao", "publish_api_accepted", "", "https://mp.toutiao.com/profile_v4/index"},
		{"eastmoney whitespace ID", "eastmoney", "publish_api_accepted", " ", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			if id, publishedURL, err := desktopCompletionEvidence(test.platform, test.receipt, test.id, test.publishedURL); err == nil {
				t.Fatalf("unbound receipt accepted: id=%q url=%q", id, publishedURL)
			}
		})
	}
}
