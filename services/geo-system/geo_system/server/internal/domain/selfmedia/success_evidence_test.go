package selfmedia

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
)

type successEvidenceContract struct {
	Schema       string                                    `json:"schema"`
	Platforms    map[string]successEvidencePlatformFixture `json:"platforms"`
	TooShort     map[string]string                         `json:"too_short_urls"`
	Invalid      []string                                  `json:"global_invalid_urls"`
	Placeholders []string                                  `json:"placeholder_ids"`
	URLPolicy    successEvidenceURLPolicy                  `json:"url_policy"`
	IDPolicies   map[string]platformPostIDPolicy           `json:"id_policies"`
}

type successEvidenceURLPolicy struct {
	MaxLength     int  `json:"max_length"`
	AllowFragment bool `json:"allow_fragment"`
}

type successEvidencePlatformFixture struct {
	Hosts          []string `json:"hosts"`
	MinTokenLength int      `json:"min_token_length"`
	ValidURLs      []string `json:"valid_urls"`
	InvalidURLs    []string `json:"invalid_urls"`
}

func loadSuccessEvidenceContract(t *testing.T) successEvidenceContract {
	t.Helper()
	_, currentFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("resolve success evidence contract test path")
	}
	path := filepath.Join(filepath.Dir(currentFile), "..", "..", "..", "..", "..", "contracts", "selfmedia-success-evidence.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read success evidence contract: %v", err)
	}
	var contract successEvidenceContract
	if err := json.Unmarshal(raw, &contract); err != nil {
		t.Fatalf("decode success evidence contract: %v", err)
	}
	if contract.Schema != "geo/selfmedia-success-evidence@1" {
		t.Fatalf("unexpected success evidence contract schema %q", contract.Schema)
	}
	return contract
}

func TestPublishSuccessEvidenceAcceptsStableIDOrValidatedDirectURL(t *testing.T) {
	if id, _, ok := validatedPublishSuccessEvidence("toutiao", platform.PublishResult{PlatformPostID: "7399123456789012345"}); !ok || id == "" {
		t.Fatal("stable platform post id should be sufficient")
	}
	direct := "https://blog.csdn.net/example/article/details/143210987"
	id, gotURL, ok := validatedPublishSuccessEvidence("csdn", platform.PublishResult{
		PlatformPostID: "url:" + direct, URL: direct,
	})
	if !ok || id != "" || gotURL != direct {
		t.Fatalf("validated direct URL evidence rejected: id=%q url=%q ok=%v", id, gotURL, ok)
	}
	if _, gotURL, ok = validatedPublishSuccessEvidence("weixin_mp", platform.PublishResult{
		PreviewURL: "https://mp.weixin.qq.com/s/AbCdEfGhIjKl",
	}); !ok || gotURL == "" {
		t.Fatalf("validated preview article URL rejected: url=%q ok=%v", gotURL, ok)
	}
}

func TestPublishSuccessEvidenceAcceptsExplicitSubmissionReceiptWithoutLink(t *testing.T) {
	for _, receipt := range []string{"publish_api_accepted", "scoped_success_ui", "post_submit_content_list"} {
		id, articleURL, ok := validatedPublishSuccessEvidence("sohu", platform.PublishResult{
			SubmissionReceipt: receipt,
			URL:               "https://mp.sohu.com/mpfe/v4/contentManagement/first/page",
		})
		if !ok || id != "" || articleURL != "" {
			t.Fatalf("receipt %q: id=%q url=%q ok=%v", receipt, id, articleURL, ok)
		}
	}
	for _, tc := range []platform.PublishResult{
		{SubmissionReceipt: ""},
		{SubmissionReceipt: "navigation_only"},
		{SubmissionReceipt: "draft_saved"},
	} {
		if _, _, ok := validatedPublishSuccessEvidence("sohu", tc); ok {
			t.Fatalf("untrusted receipt %q accepted", tc.SubmissionReceipt)
		}
	}
	if _, _, ok := validatedPublishSuccessEvidence("unsupported", platform.PublishResult{SubmissionReceipt: "publish_api_accepted"}); ok {
		t.Fatal("unsupported platform receipt accepted")
	}
}

func TestPublishSuccessEvidenceAcceptsValidatedPostSubmitNavigation(t *testing.T) {
	for _, kind := range []string{"article", "submitted_list", "success_page"} {
		for _, source := range []string{"same_tab", "new_tab"} {
			_, _, ok := validatedPublishSuccessEvidence("sohu", platform.PublishResult{
				SubmissionReceipt: "post_submit_navigation", NavigationTargetKind: kind,
				NavigationPageSource: source,
			})
			if !ok {
				t.Fatalf("validated navigation rejected: %s %s", kind, source)
			}
		}
	}
	for _, res := range []platform.PublishResult{
		{SubmissionReceipt: "post_submit_navigation"},
		{SubmissionReceipt: "post_submit_navigation", NavigationTargetKind: "draft", NavigationPageSource: "same_tab"},
		{SubmissionReceipt: "post_submit_navigation", NavigationTargetKind: "article", NavigationPageSource: "old_tab"},
	} {
		if _, _, ok := validatedPublishSuccessEvidence("sohu", res); ok {
			t.Fatalf("invalid navigation accepted: %#v", res)
		}
	}
}

func TestBaijiahaoReviewPageNavigationQualifiesAsPublishSuccess(t *testing.T) {
	result := platform.PublishResult{
		SubmissionReceipt:    "post_submit_navigation",
		NavigationTargetKind: "success_page",
		NavigationPageSource: "same_tab",
	}
	postID, articleURL, ok := validatedPublishSuccessEvidence("baijiahao", result)
	if !ok || postID != "" || articleURL != "" || !validatedPostSubmitNavigationReceipt(result) {
		t.Fatalf("accepted Baijiahao review navigation rejected: %#v", result)
	}
}

func TestOnlineSuccessGateRequiresFinalClickOrValidNavigation(t *testing.T) {
	for _, result := range []platform.PublishResult{
		{},
		{SubmissionReceipt: "final_click_started"},
		{SubmissionReceipt: "final_click_timeout"},
		{PlatformPostID: "7399123456789012345"},
		{URL: "https://www.toutiao.com/article/7399123456789012345"},
		{SubmissionReceipt: "publish_api_accepted"},
		{SubmissionReceipt: "scoped_success_ui"},
		{SubmissionReceipt: "post_submit_content_list"},
		{SubmissionReceipt: "post_submit_navigation", NavigationTargetKind: "draft", NavigationPageSource: "same_tab"},
		{SubmissionReceipt: "post_submit_navigation", NavigationTargetKind: "article", NavigationPageSource: "old_tab"},
	} {
		if validatedOnlinePublishSuccessReceipt(result) {
			t.Fatalf("online gate accepted insufficient receipt: %#v", result)
		}
	}
	if !validatedOnlinePublishSuccessReceipt(platform.PublishResult{
		SubmissionReceipt: "post_submit_navigation", NavigationTargetKind: "article", NavigationPageSource: "new_tab",
	}) {
		t.Fatal("online gate rejected loaded navigation")
	}
}

func TestFinalClickReceiptSanitizesOptionalMetadata(t *testing.T) {
	const direct = "https://blog.csdn.net/example/article/details/143210987"
	for _, tc := range []struct{ postID, url, wantID, wantURL string }{
		{},
		{"published", "https://mp.csdn.net/mp_blog/manage/article", "", ""},
		{"", direct, "143210987", direct},
		{" 143210987 ", " " + direct + " ", "143210987", direct},
		{"123456", direct, "123456", ""},
	} {
		result := platform.PublishResult{SubmissionReceipt: "final_click_submitted", PlatformPostID: tc.postID, URL: tc.url}
		postID, link, ok := validatedPublishSuccessEvidence("csdn", result)
		if !validatedOnlinePublishSuccessReceipt(result) || !ok || postID != tc.wantID || link != tc.wantURL {
			t.Fatalf("%+v: got %q, %q, %v", tc, postID, link, ok)
		}
	}
}

func TestPublishSuccessEvidenceRejectsGenericAndMismatchedURLs(t *testing.T) {
	for _, tc := range []struct {
		name string
		code string
		res  platform.PublishResult
	}{
		{name: "placeholder", code: "toutiao", res: platform.PublishResult{PlatformPostID: "published"}},
		{name: "management home", code: "csdn", res: platform.PublishResult{URL: "https://mp.csdn.net/mp_blog/manage/article"}},
		{name: "editor", code: "toutiao", res: platform.PublishResult{URL: "https://mp.toutiao.com/profile_v4/graphic/publish"}},
		{name: "wrong platform", code: "csdn", res: platform.PublishResult{URL: "https://www.toutiao.com/article/7399123456789012345"}},
		{name: "url marker mismatch", code: "csdn", res: platform.PublishResult{
			PlatformPostID: "url:https://blog.csdn.net/example/article/details/111111",
			URL:            "https://blog.csdn.net/example/article/details/222222",
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, ok := validatedPublishSuccessEvidence(tc.code, tc.res); ok {
				t.Fatal("unsafe success evidence was accepted")
			}
		})
	}
}

func TestCanonicalArticleURLContractMatchesOnlinePublisherRoutes(t *testing.T) {
	contract := loadSuccessEvidenceContract(t)
	if len(contract.Platforms) != len(All()) || len(contract.TooShort) != len(All()) {
		t.Fatalf("success evidence contract coverage platforms=%d short=%d want=%d", len(contract.Platforms), len(contract.TooShort), len(All()))
	}
	for _, spec := range All() {
		code := spec.Code
		fixture, ok := contract.Platforms[code]
		if !ok {
			t.Errorf("contract missing platform %s", code)
			continue
		}
		t.Run(code, func(t *testing.T) {
			if fixture.MinTokenLength < 3 {
				t.Fatalf("unsafe min token length %d", fixture.MinTokenLength)
			}
			if !reflect.DeepEqual(successArticleURLDomains[code], fixture.Hosts) {
				t.Fatalf("host contract drift: go=%v fixture=%v", successArticleURLDomains[code], fixture.Hosts)
			}
			for _, value := range fixture.ValidURLs {
				if got := validatedCanonicalArticleURL(code, value); got == "" {
					t.Errorf("direct article URL rejected: %s", value)
				}
			}
			for _, value := range fixture.InvalidURLs {
				if got := validatedCanonicalArticleURL(code, value); got != "" {
					t.Errorf("unsafe URL accepted: %s => %s", value, got)
				}
			}
			short, ok := contract.TooShort[code]
			if !ok || short == "" {
				t.Fatal("contract missing too-short URL")
			}
			if got := validatedCanonicalArticleURL(code, short); got != "" {
				t.Errorf("too-short token accepted: %s => %s", short, got)
			}
		})
	}
	for _, value := range contract.Invalid {
		for code := range contract.Platforms {
			if got := validatedCanonicalArticleURL(code, value); got != "" {
				t.Errorf("global invalid URL accepted by %s: %s => %s", code, value, got)
			}
		}
	}
}

func TestSuccessEvidenceRuntimePolicyMatchesSharedContract(t *testing.T) {
	contract := loadSuccessEvidenceContract(t)
	if !reflect.DeepEqual(platformPostIDPolicies, contract.IDPolicies) {
		t.Fatalf("platform ID policy drift:\nGo=%+v\ncontract=%+v", platformPostIDPolicies, contract.IDPolicies)
	}
	if contract.URLPolicy.MaxLength != successEvidenceURLMaxLength ||
		contract.URLPolicy.AllowFragment != successEvidenceURLAllowFragment {
		t.Fatalf("URL policy drift: go=%d/%v contract=%d/%v",
			successEvidenceURLMaxLength, successEvidenceURLAllowFragment,
			contract.URLPolicy.MaxLength, contract.URLPolicy.AllowFragment)
	}
	contractPlaceholders := make(map[string]struct{}, len(contract.Placeholders))
	for _, value := range contract.Placeholders {
		contractPlaceholders[value] = struct{}{}
	}
	if !reflect.DeepEqual(platformPostIDPlaceholders, contractPlaceholders) {
		t.Fatalf("placeholder policy drift: go=%v contract=%v", platformPostIDPlaceholders, contractPlaceholders)
	}

	for code, policy := range contract.IDPolicies {
		code, policy := code, policy
		t.Run("id/"+code, func(t *testing.T) {
			unit := "a"
			if policy.Pattern == `[0-9]+` {
				unit = "1"
			}
			for _, value := range []string{strings.Repeat(unit, policy.MinLength), strings.Repeat(unit, policy.MaxLength)} {
				if !validStablePlatformPostID(code, value) {
					t.Errorf("contract-valid boundary ID rejected: len=%d", len(value))
				}
			}
			if policy.MinLength > 1 && validStablePlatformPostID(code, strings.Repeat(unit, policy.MinLength-1)) {
				t.Error("below-minimum ID accepted")
			}
			if validStablePlatformPostID(code, strings.Repeat(unit, policy.MaxLength+1)) {
				t.Error("above-maximum ID accepted")
			}
			for _, value := range []string{"文章123", "abc.def", "abc:def", "abc def"} {
				if validStablePlatformPostID(code, value) {
					t.Errorf("invalid-character ID accepted: %q", value)
				}
			}
			for _, value := range contract.Placeholders {
				if validStablePlatformPostID(code, value) {
					t.Errorf("placeholder ID accepted: %q", value)
				}
			}
		})
	}
	if validStablePlatformPostID("baijiahao", "abcdef") {
		t.Fatal("baijiahao non-numeric ID accepted")
	}

	prefix := "https://www.topnews.cn/article/"
	atLimit := prefix + strings.Repeat("a", contract.URLPolicy.MaxLength-len(prefix))
	if len(atLimit) != contract.URLPolicy.MaxLength || validatedCanonicalArticleURL("topnews", atLimit) == "" {
		t.Fatal("URL at contract max length rejected")
	}
	if validatedCanonicalArticleURL("topnews", atLimit+"a") != "" {
		t.Fatal("URL above contract max length accepted")
	}
	if validatedCanonicalArticleURL("topnews", "https://www.topnews.cn/article/abc#detail") != "" {
		t.Fatal("fragment URL accepted despite contract policy")
	}
}

func TestCanonicalArticleURLUsesSharedEscapedPathSemantics(t *testing.T) {
	if got := validatedCanonicalArticleURL("topnews", "https://www.topnews.cn/article/%61bc"); got != "" {
		t.Fatalf("percent-encoded path must be rejected before route matching: %s", got)
	}
	if got := validatedCanonicalArticleURL("topnews", "https://www.topnews.cn/article/draft123"); got == "" {
		t.Fatal("route-valid token containing draft must not be rejected by rules absent from the contract")
	}
	if got := validatedCanonicalArticleURL("lieju", "https://www.lieju.com/1/98765432.html/"); got == "" {
		t.Fatal("lieju trailing slash after .html must match the shared route contract")
	}
}

func TestTonghuashunArticleEvidence(t *testing.T) {
	for _, link := range []string{
		"https://t.10jqka.com.cn/pid_123456789.shtml",
		"https://t.10jqka.com.cn/pid_123456789.shtml?from=share",
		"https://t.10jqka.com.cn/m/post/articleShare/articleshare.html?from=share&pid=123456789",
	} {
		id, canonical, ok := validatedPublishSuccessEvidence("tonghuashun", platform.PublishResult{URL: link})
		if !ok || canonical != link || id != "123456789" {
			t.Fatalf("unexpected article evidence: %q %q %v", id, canonical, ok)
		}
	}
	for _, link := range []string{
		"https://t.10jqka.com.cn/newcircle/creation/?pid=123",
		"https://t.10jqka.com.cn/pid_123.shtml.fake",
		"https://upass.10jqka.com.cn/pid_123.shtml",
		"https://t.10jqka.com.cn/m/post/articleShare/articleshare.html?pid=123&pid=456",
	} {
		if validatedCanonicalArticleURL("tonghuashun", link) != "" {
			t.Fatalf("unsafe article evidence: %q", link)
		}
	}
}

func TestCanonicalArticleURLRequiresExactContractHost(t *testing.T) {
	for code, value := range map[string]string{
		"csdn":    "https://evil.blog.csdn.net/user/article/details/123456",
		"toutiao": "https://x.www.toutiao.com/item/735000003/",
	} {
		if got := validatedCanonicalArticleURL(code, value); got != "" {
			t.Errorf("%s accepted non-contract subdomain: %s", code, got)
		}
	}
	if got := validatedCanonicalArticleURL("csdn", "https://BLOG.CSDN.NET./user/article/details/123456"); got == "" {
		t.Fatal("case-insensitive exact host with trailing dot should normalize")
	}
}

func TestStableIDDoesNotPersistUnsafeManagementURL(t *testing.T) {
	id, gotURL, ok := validatedPublishSuccessEvidence("topnews", platform.PublishResult{
		PlatformPostID: "response-id-123",
		URL:            "https://mp.topnews.cn/#/article/detail/response-id-123",
	})
	if !ok || id != "response-id-123" || gotURL != "" {
		t.Fatalf("stable ID should remain valid without persisting unsafe URL: id=%q url=%q ok=%v", id, gotURL, ok)
	}
}

func TestStableIDDiscardsConflictingArticleURL(t *testing.T) {
	id, gotURL, ok := validatedPublishSuccessEvidence("csdn", platform.PublishResult{
		PlatformPostID: "111111",
		URL:            "https://blog.csdn.net/example/article/details/222222",
	})
	if !ok || id != "111111" || gotURL != "" {
		t.Fatalf("stable ID must survive while conflicting URL is discarded: id=%q url=%q ok=%v", id, gotURL, ok)
	}

	id, gotURL, ok = validatedPublishSuccessEvidence("csdn", platform.PublishResult{
		PlatformPostID: "111111",
		URL:            "https://blog.csdn.net/example/article/details/111111",
	})
	if !ok || id != "111111" || gotURL == "" {
		t.Fatalf("matching stable ID and URL rejected: id=%q url=%q ok=%v", id, gotURL, ok)
	}
}

func TestURLOnlyEvidenceMustFitPublishedURLColumn(t *testing.T) {
	prefix := "https://www.topnews.cn/article/"
	atLimit := prefix + strings.Repeat("a", persistedPublishedURLMaxLength-len(prefix))
	if len(atLimit) != persistedPublishedURLMaxLength {
		t.Fatal("test URL length mismatch")
	}
	if id, gotURL, ok := validatedPublishSuccessEvidence("topnews", platform.PublishResult{URL: atLimit}); !ok || id != "" || gotURL != atLimit {
		t.Fatalf("persistable URL-only evidence rejected: id=%q url_len=%d ok=%v", id, len(gotURL), ok)
	}
	overLimit := atLimit + "a"
	if id, gotURL, ok := validatedPublishSuccessEvidence("topnews", platform.PublishResult{URL: overLimit}); ok || id != "" || gotURL != "" {
		t.Fatalf("over-width URL-only evidence accepted: id=%q url_len=%d ok=%v", id, len(gotURL), ok)
	}

	if id, gotURL, ok := validatedPublishSuccessEvidence("topnews", platform.PublishResult{
		PlatformPostID: "response-id-123", URL: overLimit,
	}); !ok || id != "response-id-123" || gotURL != "" {
		t.Fatalf("stable ID should survive over-width URL: id=%q url_len=%d ok=%v", id, len(gotURL), ok)
	}
}
