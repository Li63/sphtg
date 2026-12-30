package selfmedia

import (
	"strings"
	"testing"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
)

// TestPythonOnlyConsistency 防引擎路由漂移:
//   - PythonOnly 平台必须【没有】Go publisher(否则 selfmedia_default=go 时会误落 platform.Build 成功而绕过 Python);
//   - 非 PythonOnly 的【开放】平台必须【有】Go publisher(否则默认 go 路由直接 ErrUnsupported,发布开箱即败)。
//
// 任一方向不符即说明 spec.go 的 PythonOnly 标记与 platforms_import.go 的 Go 注册不一致,会导致路由错配。
func TestPythonOnlyConsistency(t *testing.T) {
	registered := map[string]bool{}
	for _, c := range platform.Known() {
		registered[c] = true
	}
	for _, s := range All() {
		switch {
		case s.PythonOnly && registered[s.Code]:
			t.Errorf("平台 %s 标 PythonOnly,但 Go 注册表里存在 publisher(应当无)", s.Code)
		case !s.PythonOnly && s.Enabled && !registered[s.Code]:
			t.Errorf("平台 %s 开放且非 PythonOnly,但 Go 注册表无 publisher → 默认 go 路由会 ErrUnsupported", s.Code)
		}
	}
}

func TestPublishRepairPlatformsSupportSafeDryRun(t *testing.T) {
	for _, spec := range All() {
		if !spec.SafeDryRun {
			t.Errorf("平台 %s 未启用 SafeDryRun", spec.Code)
		}
		if !spec.Enabled {
			t.Errorf("平台 %s 正式发布门禁不应被 dry-run 变更关闭", spec.Code)
		}
	}
}

// TestSpecCoverage 平台规则齐全且开放状态符合预期:
func TestSpecCoverage(t *testing.T) {
	want := map[string]bool{ // code → 是否开放
		"baijiahao": true, "toutiao": true, "zhihu": true,
		"csdn": true, "jianshu": true,
		"sohu": true, "netease": true, "bilibili": true,
		// 新接入(浏览器操作走 Python geo-pybrowser):
		"weixin_mp": true, "xiaohongshu": true, "smzdm": true,
		"qiehao": true, "douyin": true, "douyin_article": true,
		"taojianghu": true, "eastmoney": true, "topnews": true,
		"lieju": true, "yidian": true, "tonghuashun": true,
	}
	if len(All()) != len(want) {
		t.Fatalf("平台数量=%d,期望=%d", len(All()), len(want))
	}
	enabledCount := 0
	for code, wantEnabled := range want {
		s, ok := Get(code)
		if !ok {
			t.Errorf("平台 %s 缺失", code)
			continue
		}
		if s.Enabled != wantEnabled {
			t.Errorf("平台 %s enabled=%v,期望 %v", code, s.Enabled, wantEnabled)
		}
		if s.Name == "" || s.LoginURL == "" || s.HomeURL == "" {
			t.Errorf("平台 %s 元数据不全: %+v", code, s)
		}
		if s.Enabled {
			enabledCount++
		}
	}
	if enabledCount != 20 {
		t.Errorf("开放平台数=%d,期望 20", enabledCount)
	}
}

func TestNewPlatformsAllowLoginAndPublish(t *testing.T) {
	for _, code := range []string{"taojianghu", "eastmoney", "topnews", "lieju", "yidian", "tonghuashun"} {
		s, ok := Get(code)
		if !ok {
			t.Fatalf("平台 %s 缺失", code)
		}
		if !s.CanLogin() || !IsLoginEnabled(code) || !s.Enabled || !IsEnabled(code) {
			t.Errorf("已开放的平台 %s 应同时允许登录和发布", code)
		}
	}
}

func TestTonghuashunPublishingSpec(t *testing.T) {
	spec, ok := Get("tonghuashun")
	if !ok || spec.Name != "同花顺" || spec.LoginURL != "https://t.10jqka.com.cn/newcircle/creation/" ||
		spec.HomeURL != spec.LoginURL || spec.AuthCookieNames != nil || !spec.PythonOnly || !spec.LoginEnabled ||
		spec.TitleMin != 1 || spec.TitleMax != 60 || spec.ContentMin != 50 || spec.CoverRequired || spec.RequireInlineImage {
		t.Fatalf("同花顺平台规格不匹配: %+v", spec)
	}
}

func TestTaojianghuUsesVerifiedTopicAsHome(t *testing.T) {
	spec, ok := Get("taojianghu")
	if !ok {
		t.Fatal("淘江湖平台规格缺失")
	}
	if spec.HomeURL != "https://jianghu.taobao.com/topicId/122601" {
		t.Fatalf("淘江湖登录收尾必须回到已验收板块，got %q", spec.HomeURL)
	}
}

func TestSohuDesktopLoginUsesCreatorConsole(t *testing.T) {
	spec, ok := Get("sohu")
	if !ok {
		t.Fatal("搜狐号平台规格缺失")
	}
	const creator = "https://mp.sohu.com/mpfe/v4/contentManagement/first/page"
	if spec.LoginURL != creator || spec.HomeURL != creator {
		t.Fatalf("搜狐号桌面登录必须直达创作中心，login=%q home=%q", spec.LoginURL, spec.HomeURL)
	}
}

func TestLiejuAnonymousCookieDoesNotCountAsLogin(t *testing.T) {
	spec, ok := Get("lieju")
	if !ok {
		t.Fatal("列举网平台规格缺失")
	}
	if len(spec.RequiredCookieNames) != 0 {
		t.Fatalf("列举网当前真站 Cookie 名尚未校准，人工确认不应被猜测的必需 Cookie 阻塞: %v", spec.RequiredCookieNames)
	}
	for _, name := range spec.AuthCookieNames {
		if name == "USR" {
			t.Fatal("列举网匿名态也会设置 USR，不能用于登录态判定")
		}
	}
	for _, want := range []string{"lieju_passport", "token_secret"} {
		found := false
		for _, name := range spec.AuthCookieNames {
			if name == want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("列举网登录态判定缺少 %s", want)
		}
	}
}

func TestTableModeCoverage(t *testing.T) {
	want := map[string]TableMode{
		"baijiahao": TableModeNative,
		"toutiao":   TableModeNative,
		"csdn":      TableModeNative,
		"weixin_mp": TableModeNative,
		"topnews":   TableModeNative,

		"zhihu":          TableModeReadable,
		"jianshu":        TableModeReadable,
		"sohu":           TableModePassthrough,
		"netease":        TableModeReadable,
		"bilibili":       TableModeReadable,
		"xiaohongshu":    TableModeReadable,
		"smzdm":          TableModeReadable,
		"qiehao":         TableModeReadable,
		"douyin":         TableModeReadable,
		"douyin_article": TableModeReadable,
		"taojianghu":     TableModeReadable,
		"eastmoney":      TableModeReadable,
		"lieju":          TableModeReadable,
		"yidian":         TableModeReadable,
		"tonghuashun":    TableModeReadable,
	}
	if len(All()) != len(want) {
		t.Fatalf("平台数量=%d,表格策略数量=%d", len(All()), len(want))
	}
	for _, spec := range All() {
		mode, ok := want[spec.Code]
		if !ok {
			t.Errorf("平台 %s 未纳入表格策略断言", spec.Code)
			continue
		}
		if spec.TableMode != mode {
			t.Errorf("平台 %s TableMode=%q,期望 %q", spec.Code, spec.TableMode, mode)
		}
	}
}

func TestValidate(t *testing.T) {
	bjh, _ := Get("baijiahao") // 封面必须 + 标题 4-30 + 正文≥50
	tt, _ := Get("toutiao")    // 标题 2-30

	long := strings.Repeat("正", 60)

	cases := []struct {
		name        string
		spec        Spec
		title       string
		content     string
		cover       string
		hasInline   bool
		wantBlocked bool // 是否应被拦(有原因)
	}{
		{"百家号无封面无插图被拦", bjh, "一个合格的标题", long, "", false, true},
		{"百家号有封面通过", bjh, "一个合格的标题", long, "https://x/c.jpg", false, false},
		{"百家号无独立封面但有正文插图通过", bjh, "一个合格的标题", long, "", true, false},
		{"百家号标题过短被拦", bjh, "短", long, "https://x/c.jpg", false, true},
		{"百家号正文过短被拦", bjh, "一个合格的标题", "太短", "https://x/c.jpg", false, true},
		{"头条标题过长被拦", tt, strings.Repeat("长", 40), long, "", false, true},
		{"头条短标题(2字)通过", tt, "你好", long, "", false, false},
		{"空标题被拦", tt, "", long, "", false, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			reasons := c.spec.Validate(c.title, c.content, c.cover, c.hasInline)
			if blocked := len(reasons) > 0; blocked != c.wantBlocked {
				t.Errorf("Validate=%v(reasons=%v),期望 blocked=%v", blocked, reasons, c.wantBlocked)
			}
		})
	}
}

func TestAllPlatformsExplicitlyEnableSafeDryRun(t *testing.T) {
	if len(All()) != 20 {
		t.Fatalf("平台数量=%d, want 20", len(All()))
	}
	for _, spec := range All() {
		if !spec.SafeDryRun {
			t.Errorf("平台 %s 未显式启用安全 dry-run", spec.Code)
		}
	}
}

func TestTopnewsUsesAutomaticMediaStrategyWithoutAccountParameters(t *testing.T) {
	spec, ok := Get("topnews")
	if !ok {
		t.Fatal("缺少顶端新闻平台配置")
	}
	if len(spec.AccountConfigFields) != 0 {
		t.Fatalf("顶端新闻不得显示发布参数:%+v", spec.AccountConfigFields)
	}
	if spec.CoverRequired {
		t.Fatal("顶端新闻封面应由文章图片和发布器策略自动决定")
	}
	for _, media := range []struct {
		cover  string
		inline bool
	}{{}, {cover: "https://example.test/cover.jpg"}, {inline: true}} {
		if reasons := spec.ValidateMediaForAccount(media.cover, media.inline, nil); len(reasons) != 0 {
			t.Fatalf("自动封面策略不应被账号参数预检阻塞:%v", reasons)
		}
	}
}

func TestCoverModeNoneDoesNotDisableOtherPlatformCoverRules(t *testing.T) {
	for _, code := range []string{"baijiahao", "douyin_article"} {
		t.Run(code, func(t *testing.T) {
			spec, ok := Get(code)
			if !ok {
				t.Fatalf("缺少平台配置 %q", code)
			}
			if !spec.CoverRequired {
				t.Fatalf("测试前提失效:%s 不再要求封面", code)
			}
			if reasons := spec.ValidateMediaForAccount("", false, map[string]string{"cover_mode": "none"}); len(reasons) == 0 {
				t.Fatal("非顶端新闻平台不得通过伪造 cover_mode=none 绕过封面规则")
			}
		})
	}
}

func TestDedupIDs(t *testing.T) {
	got := dedupIDs([]int64{3, 3, 0, 1, 2, 1, -1})
	want := []int64{3, 1, 2}
	if len(got) != len(want) {
		t.Fatalf("dedupIDs=%v,期望 %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("dedupIDs=%v,期望 %v", got, want)
		}
	}
}
