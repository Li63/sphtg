package sohu

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/proto"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
)

// 1x1 透明 PNG,给假选择页的头像 img 一个有效 src(尺寸由 CSS .avatar 固定为 48px,
// matrixSelectJS 才能按"头像尺寸的 img"识别出子账号卡片)。
const tinyPNGDataURI = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg=="

// fakeAccountSelectHTML 复刻 2026-06-24 真站 accountSelect 页的真实 DOM 结构(见
// sohu-publisher-notes.md):section.select-login-title「选择账号登录」+ p.sub-title「我管理的」+
// 若干 div.account-item(内含 .account-img>img / .account-item-title-name / .account-item-desc /
// **div.login-btn「进入」=真正可点,卡片容器 cursor:auto 不可点**)。点「进入」记 sessionStorage
// (跨同源导航存活,供测试断言随机挑中谁)后跳到 /editor —— 锁住"点 .login-btn 而非整卡"这条命门。
const fakeAccountSelectHTML = `<!doctype html><html><head><meta charset="utf-8"><title>选择账号</title>
<style>
.account-item{display:flex;align-items:center;width:320px;height:72px;cursor:auto;border:1px solid #eee;margin:8px;padding:8px;box-sizing:border-box;}
.account-img img{width:48px;height:48px;border-radius:50%;margin-right:12px;}
.account-item-title-name{font-weight:bold;}
.account-item-desc{color:#888;font-size:12px;flex:1;}
/* 真站命门:「进入」默认 display:none(hover 才显示);合成 click 仍能点中。 */
.login-btn{cursor:pointer;color:#f60;padding:4px 10px;display:none;}
.account-item:hover .login-btn{display:block;}
</style></head><body>
<section class="select-login-title">选择账号登录</section>
<div class="company-block">
  <div class="company-title">陕西企来客科技有限公司</div>
  <p class="sub-title">我管理的</p>
  <div class="account-list">
    <div class="account-item solid-line" data-name="阿水啊多多">
      <section class="account-img"><img src="` + tinyPNGDataURI + `"/></section>
      <section class="account-item-title"><span class="account-item-title-name">阿水啊多多</span></section>
      <p class="account-item-desc">喜欢吃面食,大家喜欢吃的相互交流</p>
      <div class="login-btn">进入</div>
    </div>
    <div class="account-item solid-line" data-name="财源广进客满满">
      <section class="account-img"><img src="` + tinyPNGDataURI + `"/></section>
      <section class="account-item-title"><span class="account-item-title-name">财源广进客满满</span></section>
      <p class="account-item-desc">陕西本地软件,大家相互交流</p>
      <div class="login-btn">进入</div>
    </div>
  </div>
</div>
<script>
document.querySelectorAll('.login-btn').forEach(function(btn){
  btn.addEventListener('click', function(){
    var card = btn.closest('.account-item');
    try { sessionStorage.setItem('chosen', card.getAttribute('data-name')); } catch (e) {}
    location.href = '/editor';
  });
});
</script>
</body></html>`

// fakeMiniEditorHTML 极简编辑器页:只要标题框出现,openEditor 即判定已进编辑器。读
// sessionStorage 把选中的子账号名挂到 window.__chosen,供测试断言。
const fakeMiniEditorHTML = `<!doctype html><html><head><meta charset="utf-8"><title>editor</title></head>
<body><input type="text" class="title-input" placeholder="请输入标题（5-72字）"/>
<script>try{var c=sessionStorage.getItem('chosen'); if(c){window.__chosen=c;}}catch(e){}</script>
</body></html>`

func startAccountSelectServer(t *testing.T) *httptest.Server {
	return startAccountSelectServerWith(t, fakeAccountSelectHTML)
}

// startAccountSelectServerWith 用指定的选择页 HTML 起假站(/editor 固定是 fakeMiniEditorHTML)。
func startAccountSelectServerWith(t *testing.T, selectHTML string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch r.URL.Path {
		case "/account-select":
			_, _ = w.Write([]byte(selectHTML))
		case "/editor":
			_, _ = w.Write([]byte(fakeMiniEditorHTML))
		default:
			http.NotFound(w, r)
		}
	}))
}

// buildAccountSelectHTML 按给定子账号名拼一个仿真站 accountSelect 页(结构同 fakeAccountSelectHTML:
// .account-item/.account-item-title-name/.login-btn[display:none]),用来测兄弟号同子串等歧义场景。
func buildAccountSelectHTML(names ...string) string {
	var items strings.Builder
	for _, n := range names {
		items.WriteString(`<div class="account-item solid-line" data-name="` + n + `">` +
			`<section class="account-img"><img src="` + tinyPNGDataURI + `"/></section>` +
			`<section class="account-item-title"><span class="account-item-title-name">` + n + `</span></section>` +
			`<p class="account-item-desc">简介</p>` +
			`<div class="login-btn">进入</div></div>`)
	}
	return `<!doctype html><html><head><meta charset="utf-8"><title>选择账号</title>
<style>
.account-item{display:flex;align-items:center;width:320px;height:72px;cursor:auto;border:1px solid #eee;margin:8px;padding:8px;box-sizing:border-box;}
.account-img img{width:48px;height:48px;border-radius:50%;margin-right:12px;}
.account-item-title-name{font-weight:bold;}
.login-btn{cursor:pointer;color:#f60;padding:4px 10px;display:none;}
.account-item:hover .login-btn{display:block;}
</style></head><body>
<section class="select-login-title">选择账号登录</section>
<div class="account-list">` + items.String() + `</div>
<script>
document.querySelectorAll('.login-btn').forEach(function(btn){
  btn.addEventListener('click', function(){
    var card = btn.closest('.account-item');
    try { sessionStorage.setItem('chosen', card.getAttribute('data-name')); } catch (e) {}
    location.href = '/editor';
  });
});
</script></body></html>`
}

// TestSohuSelectMatrixAccount 验证企业号「选择账号登录」页:openEditor 能检测到该页、按
// 注入的随机数挑一张子账号卡片点进去、最终落到编辑器(标题框出现)。两个随机值分别断言
// 挑中第一/第二个子账号 —— 锁住"企业号随机选子账号"逻辑(hermetic 假站,未在真站验证;真站
// selector 校准跑 SOHU_PROBE_ACCOUNT)。
func TestSohuSelectMatrixAccount(t *testing.T) {
	bin := findBrowser()
	if bin == "" {
		t.Skip("未找到 Chrome/Edge,跳过账号选择集成测试")
	}
	srv := startAccountSelectServer(t)
	defer srv.Close()

	browser, _, cleanup := launchSmokeBrowser(t, bin, true)
	defer cleanup()

	cases := []struct {
		name string
		rand float64
		want string
	}{
		{"随机落第一个子账号", 0.0, "阿水啊多多"},
		{"随机落第二个子账号", 0.99, "财源广进客满满"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()

			page, err := browser.Page(proto.TargetCreateTarget{URL: "about:blank"})
			if err != nil {
				t.Fatalf("新建 page 失败: %v", err)
			}
			defer func() { _ = page.Close() }()
			page = page.Context(ctx)

			p := New(platform.Deps{})
			p.EditorURL = srv.URL + "/account-select"
			p.HomeURL = srv.URL + "/account-select"
			p.ManageURL = srv.URL + "/editor"
			p.accountRand = func() float64 { return tc.rand }

			if err := p.openEditor(page, ""); err != nil { // target="" → 随机选号
				t.Fatalf("openEditor 过选择页失败: %v", err)
			}
			// 落到了编辑器(标题框在)。
			if has, _, _ := page.Has(`input[placeholder*="请输入标题"]`); !has {
				t.Fatalf("过选择页后没到编辑器(标题框不在)")
			}
			chosen := ""
			if v, e := page.Eval(`() => window.__chosen || (function(){ try { return sessionStorage.getItem('chosen') || ''; } catch (e) { return ''; } })()`); e == nil && v != nil {
				chosen = strings.TrimSpace(v.Value.Str())
			}
			if chosen != tc.want {
				t.Fatalf("随机选号不符:rand=%.2f 期望选中 %q,实际 %q", tc.rand, tc.want, chosen)
			}
			t.Logf("✅ rand=%.2f 随机选中子账号=%q,并成功进入编辑器", tc.rand, chosen)
		})
	}
}

// TestSohuSelectMatrixAccount_Targeted 验证「定向选号」:绑定了目标子账号名时,无论随机数如何都选
// 中那个子账号(覆盖随机);目标子账号不在列表时明确报 ErrContentRejected 且不乱点别的号、不进编辑器。
func TestSohuSelectMatrixAccount_Targeted(t *testing.T) {
	bin := findBrowser()
	if bin == "" {
		t.Skip("未找到 Chrome/Edge,跳过")
	}
	srv := startAccountSelectServer(t)
	defer srv.Close()
	browser, _, cleanup := launchSmokeBrowser(t, bin, true)
	defer cleanup()

	newPage := func(t *testing.T) (*rod.Page, func()) {
		page, err := browser.Page(proto.TargetCreateTarget{URL: "about:blank"})
		if err != nil {
			t.Fatalf("新建 page 失败: %v", err)
		}
		return page, func() { _ = page.Close() }
	}

	t.Run("定向选中目标子账号(覆盖随机)", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		page, closePage := newPage(t)
		defer closePage()
		page = page.Context(ctx)

		p := New(platform.Deps{})
		p.EditorURL = srv.URL + "/account-select"
		p.HomeURL = srv.URL + "/account-select"
		p.ManageURL = srv.URL + "/editor"
		p.accountRand = func() float64 { return 0.0 } // 随机会落第一个(阿水啊多多),但目标是第二个

		if err := p.openEditor(page, "财源广进客满满"); err != nil {
			t.Fatalf("定向 openEditor 失败: %v", err)
		}
		if has, _, _ := page.Has(`input[placeholder*="请输入标题"]`); !has {
			t.Fatalf("定向选号后没到编辑器")
		}
		chosen := ""
		if v, e := page.Eval(`() => window.__chosen || (function(){ try { return sessionStorage.getItem('chosen') || ''; } catch (e) { return ''; } })()`); e == nil && v != nil {
			chosen = strings.TrimSpace(v.Value.Str())
		}
		if chosen != "财源广进客满满" {
			t.Fatalf("定向选号选错:期望「财源广进客满满」,实际 %q(随机本会选阿水啊多多,说明定向没生效)", chosen)
		}
		t.Logf("✅ 定向选中「财源广进客满满」(覆盖随机),并进入编辑器")
	})

	t.Run("目标子账号不存在则报错不乱选", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		page, closePage := newPage(t)
		defer closePage()
		page = page.Context(ctx)

		p := New(platform.Deps{})
		p.EditorURL = srv.URL + "/account-select"
		p.HomeURL = srv.URL + "/account-select"
		p.ManageURL = srv.URL + "/editor"
		p.accountRand = func() float64 { return 0.0 }

		err := p.openEditor(page, "幽灵子账号根本不存在")
		if err == nil {
			t.Fatalf("目标子账号不存在,应报错而非乱选")
		}
		// 卡片在、目标不在 = 凭证错(需重导子账号 cookie)→ ErrLoginRequired(派发层翻账号健康+提示)。
		if !errors.Is(err, platform.ErrLoginRequired) {
			t.Fatalf("应为 ErrLoginRequired(凭证/绑定错,需重导 cookie),实际: %v", err)
		}
		if has, _, _ := page.Has(`input[placeholder*="请输入标题"]`); has {
			t.Fatalf("目标不存在却进了编辑器(说明乱点了别的号)")
		}
		chosen := ""
		if v, e := page.Eval(`() => (function(){ try { return sessionStorage.getItem('chosen') || ''; } catch (e) { return ''; } })()`); e == nil && v != nil {
			chosen = strings.TrimSpace(v.Value.Str())
		}
		if chosen != "" {
			t.Fatalf("目标不存在却点中了 %q(绝不能乱选)", chosen)
		}
		t.Logf("✅ 目标子账号不存在:正确报 ErrLoginRequired,未乱点任何号(err=%v)", err)
	})

	t.Run("目标是多个兄弟号的子串则不猜(歧义报错)", func(t *testing.T) {
		// 两个子账号都含「测试」:target=「测试」包含命中不唯一 → 绝不在歧义里挑首个,报错。
		srv2 := startAccountSelectServerWith(t, buildAccountSelectHTML("测试一号", "测试二号"))
		defer srv2.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		page, closePage := newPage(t)
		defer closePage()
		page = page.Context(ctx)

		p := New(platform.Deps{})
		p.EditorURL = srv2.URL + "/account-select"
		p.HomeURL = srv2.URL + "/account-select"
		p.ManageURL = srv2.URL + "/editor"
		p.accountRand = func() float64 { return 0.0 }

		err := p.openEditor(page, "测试")
		if err == nil {
			t.Fatalf("歧义子串(测试一号/测试二号都含「测试」)应报错不猜")
		}
		if !errors.Is(err, platform.ErrLoginRequired) {
			t.Fatalf("歧义应报 ErrLoginRequired,实际: %v", err)
		}
		chosen := ""
		if v, e := page.Eval(`() => (function(){ try { return sessionStorage.getItem('chosen') || ''; } catch (e) { return ''; } })()`); e == nil && v != nil {
			chosen = strings.TrimSpace(v.Value.Str())
		}
		if chosen != "" {
			t.Fatalf("歧义却点中了 %q(绝不能在多候选里猜首个)", chosen)
		}
		t.Logf("✅ 歧义子串:正确报错未乱选(err=%v)", err)
	})

	t.Run("兄弟号同前缀时精确名仍能选对", func(t *testing.T) {
		// 「测试一号」「测试二号」并存,target 给全名「测试二号」→ 精确命中第二个,不受兄弟号干扰。
		srv2 := startAccountSelectServerWith(t, buildAccountSelectHTML("测试一号", "测试二号"))
		defer srv2.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		page, closePage := newPage(t)
		defer closePage()
		page = page.Context(ctx)

		p := New(platform.Deps{})
		p.EditorURL = srv2.URL + "/account-select"
		p.HomeURL = srv2.URL + "/account-select"
		p.ManageURL = srv2.URL + "/editor"
		p.accountRand = func() float64 { return 0.0 } // 随机会落第一个,但精确目标是第二个

		if err := p.openEditor(page, "测试二号"); err != nil {
			t.Fatalf("精确目标 openEditor 失败: %v", err)
		}
		chosen := ""
		if v, e := page.Eval(`() => window.__chosen || (function(){ try { return sessionStorage.getItem('chosen') || ''; } catch (e) { return ''; } })()`); e == nil && v != nil {
			chosen = strings.TrimSpace(v.Value.Str())
		}
		if chosen != "测试二号" {
			t.Fatalf("精确名应选「测试二号」,实际 %q", chosen)
		}
		t.Logf("✅ 同前缀兄弟号下精确名选对「测试二号」")
	})

	t.Run("在选择页但识别不到任何卡片=selector漂移报ErrPlatformDown", func(t *testing.T) {
		// 有「选择账号登录」文案但无 .account-item / 无头像 img → 卡片枚举不出(平台结构漂移)。
		// 即便绑了 target,也该报 ErrPlatformDown(校 selector)而非 ErrLoginRequired(误导去重导 cookie)。
		driftHTML := `<!doctype html><html><head><meta charset="utf-8"><title>选择账号</title></head><body>` +
			`<section class="select-login-title">选择账号登录</section><p class="sub-title">我管理的</p>` +
			`<div class="brand-new-card-class">某子账号(改版后的新结构,选择器认不出)</div></body></html>`
		srv2 := startAccountSelectServerWith(t, driftHTML)
		defer srv2.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		page, closePage := newPage(t)
		defer closePage()
		page = page.Context(ctx)

		p := New(platform.Deps{})
		p.EditorURL = srv2.URL + "/account-select"
		p.HomeURL = srv2.URL + "/account-select"
		p.ManageURL = srv2.URL + "/editor"
		p.accountRand = func() float64 { return 0.0 }

		err := p.openEditor(page, "财源广进客满满") // 即便有 target
		if err == nil {
			t.Fatalf("无卡片(selector漂移)应报错")
		}
		if !errors.Is(err, platform.ErrPlatformDown) {
			t.Fatalf("无卡片(漂移)应 ErrPlatformDown(校 selector),实际: %v", err)
		}
		t.Logf("✅ selector 漂移(枚举不到卡片):正确报 ErrPlatformDown 而非误导重导 cookie(err=%v)", err)
	})
}

// TestSohuSelectMatrixAccount_NotEnterprise 验证非企业号(无选择页,直达编辑器)时
// selectMatrixAccount 不误触发:openEditor 直接到编辑器,window.__chosen 应为空。
func TestSohuSelectMatrixAccount_NotEnterprise(t *testing.T) {
	bin := findBrowser()
	if bin == "" {
		t.Skip("未找到 Chrome/Edge,跳过")
	}
	srv := startAccountSelectServer(t)
	defer srv.Close()

	browser, _, cleanup := launchSmokeBrowser(t, bin, true)
	defer cleanup()

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	page, err := browser.Page(proto.TargetCreateTarget{URL: "about:blank"})
	if err != nil {
		t.Fatalf("新建 page 失败: %v", err)
	}
	defer func() { _ = page.Close() }()
	page = page.Context(ctx)

	p := New(platform.Deps{})
	// 个人号:直达就是编辑器,无「选择账号登录」页。
	p.EditorURL = srv.URL + "/editor"
	p.HomeURL = srv.URL + "/editor"
	p.ManageURL = srv.URL + "/editor"
	// 若误触发选号会读到 chosen;这里 accountRand 设个值确保即便误判也能暴露。
	p.accountRand = func() float64 { return 0.0 }

	if err := p.openEditor(page, ""); err != nil {
		t.Fatalf("个人号 openEditor 失败: %v", err)
	}
	if has, _, _ := page.Has(`input[placeholder*="请输入标题"]`); !has {
		t.Fatalf("个人号没到编辑器(标题框不在)")
	}
	if v, e := page.Eval(`() => window.__chosen || ''`); e == nil && v != nil && strings.TrimSpace(v.Value.Str()) != "" {
		t.Fatalf("个人号不应触发子账号选择,却选中了 %q", v.Value.Str())
	}
	t.Logf("✅ 个人号直达编辑器,未误触发子账号选择")
}
