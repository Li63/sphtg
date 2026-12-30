// seed.go 内置平台规则的默认数据。
//
// 改动须知:
//  1. 每次豆包/DeepSeek/千问/元宝改版后,在这里更新对应 selector 数组,然后发版
//  2. 服务端启动会幂等 Seed:用户没改过的规则会被覆盖到最新版本
//  3. 用户在 admin 端改过的规则(updated_at - created_at > 5min)保留,避免反复盖
package rule

import (
	"encoding/json"
)

// composerScopeExclusions keeps otherwise calibrated editor selectors out of
// historical turns, search controls and modal editors. These containers can stay
// mounted and visible in SPAs, so visibility/editability checks alone are not enough.
const composerScopeExclusions = `:not([data-message-id]):not([data-message-id] *):not([role="dialog"] *):not([aria-modal="true"] *):not([role="searchbox"]):not([type="search"])`

// BuiltinRules 返回八个平台的默认内置规则：豆包、DeepSeek、千问、腾讯元宝、
// Kimi、文心一言、Z.ai 和纳米 AI。
func BuiltinRules() []Rule {
	return []Rule{
		buildDoubaoRule(),
		buildDeepseekRule(),
		buildQianwenRule(),
		buildTencentYuanbaoRule(),
		buildKimiRule(),
		buildWenxinRule(),
		buildZhipuRule(),
		buildNanoAIRule(),
	}
}

func buildDoubaoRule() Rule {
	// 豆包同时灰度 textarea 与 contenteditable 编辑器。选择器必须带一方稳定语义
	// (testid / textbox role + 消息占位文案)，不能退回裸 textarea/contenteditable：
	// 页面里的隐藏旧编辑器、搜索框和历史消息编辑器都可能满足裸选择器。
	doubaoComposerSelectors := []string{
		`textarea[data-testid="chat_input_input"]:not([disabled]):not([readonly]):not([hidden]):not([aria-hidden="true"])` + composerScopeExclusions,
		`[data-testid="chat_input_input"][contenteditable="true"]:not([hidden]):not([aria-hidden="true"])` + composerScopeExclusions,
		`textarea[placeholder*="发消息"][autocomplete="off"]:not([disabled]):not([readonly]):not([hidden]):not([aria-hidden="true"])` + composerScopeExclusions,
		`textarea[placeholder="发消息或按住空格说话..."]:not([disabled]):not([readonly]):not([hidden]):not([aria-hidden="true"])` + composerScopeExclusions,
		`[contenteditable="true"][role="textbox"][data-placeholder*="发送消息"]:not([hidden]):not([aria-hidden="true"])` + composerScopeExclusions,
		`[contenteditable="true"][role="textbox"][aria-label*="发送消息"]:not([hidden]):not([aria-hidden="true"])` + composerScopeExclusions,
		`[contenteditable="true"][role="textbox"][data-placeholder*="发消息"]:not([hidden]):not([aria-hidden="true"])` + composerScopeExclusions,
		`[contenteditable="true"][role="textbox"][aria-label*="发消息"]:not([hidden]):not([aria-hidden="true"])` + composerScopeExclusions,
		`[contenteditable="true"][role="textbox"]:has([data-placeholder="发消息或按住空格说话..."]):not([hidden]):not([aria-hidden="true"])` + composerScopeExclusions,
		`[contenteditable="true"][data-placeholder="发消息或按住空格说话..."]:not([hidden]):not([aria-hidden="true"])` + composerScopeExclusions,
		`[contenteditable="true"]:has([data-placeholder="发消息或按住空格说话..."]):not([hidden]):not([aria-hidden="true"])` + composerScopeExclusions,
		`[contenteditable="plaintext-only"][role="textbox"][data-placeholder*="发消息"]:not([hidden]):not([aria-hidden="true"])` + composerScopeExclusions,
		`[contenteditable="plaintext-only"][role="textbox"][aria-label*="发消息"]:not([hidden]):not([aria-hidden="true"])` + composerScopeExclusions,
		`[contenteditable="plaintext-only"][role="textbox"]:has([data-placeholder="发消息或按住空格说话..."]):not([hidden]):not([aria-hidden="true"])` + composerScopeExclusions,
		`[contenteditable=""][role="textbox"][data-placeholder*="发消息"]:not([hidden]):not([aria-hidden="true"])` + composerScopeExclusions,
		`[contenteditable=""][role="textbox"][aria-label*="发消息"]:not([hidden]):not([aria-hidden="true"])` + composerScopeExclusions,
		`[contenteditable=""][role="textbox"]:has([data-placeholder="发消息或按住空格说话..."]):not([hidden]):not([aria-hidden="true"])` + composerScopeExclusions,
	}
	captcha := CaptchaConfig{
		Selectors: []string{
			`iframe[src*="captcha"]`,
			".vc-captcha-verify-visibility",
			".captcha_verify_bar",
			".vc-captcha-verify-img-prompt",
			".captcha-prompt-bar",
			".vc-captcha-refresh",
			"#captcha_verify_image",
			`[class*="vc-captcha"]`,
			`[class*="captcha_verify"]`,
			`[class^="captcha-"]`,
			`[id*="captcha"]`,
		},
		Keywords: []string{
			"请选择所有", "拖拽到这里", "拖拽到下方", "滑块验证",
			"完成安全验证", "存在于古代", "城市中能看到", "安全检测",
			"Verify you are human",
		},
	}
	// 豆包流式完成检测:监视输入框右侧"发送/停止"按钮的 svg path 切换。
	//   - 流式期间:按钮显示停止键(方形),svg path 不是箭头开头
	//   - 完成后:按钮恢复成发送箭头,2026-05 新版 path d 开头 "M4.93934 10.2598"
	// 旧版麦克风 path "M19.8628 9.29346" 留作兼容,某些 A/B 灰度可能还在用。
	doneJS := `(function(){
		try {
			// 新版:#flow-end-msg-send 内 svg 第一个 path d 开头是发送箭头
			var btn = document.querySelector('#flow-end-msg-send');
			if (btn) {
				var ariaDisabled = btn.getAttribute('aria-disabled') || '';
				var dataDisabled = btn.getAttribute('data-disabled') || '';
				var path = btn.querySelector('svg path');
				if (path) {
					var d = path.getAttribute('d') || '';
					// 箭头(发送图标)d 起始 "M4.93934 10.2598"。停止图标用别的 path。
					// 加 aria-disabled='false' 守卫:发送瞬间按钮可能短暂 disabled 但 path 已是箭头,
					// 跟 everReachedMin 双门槛配合避免误判。
					if (d.indexOf('M4.93934') === 0 && ariaDisabled !== 'true' && dataDisabled !== 'true') {
						return true;
					}
				}
			}
			// 老版麦克风 svg 兜底
			var paths = document.querySelectorAll('svg path[d^="M19.8628 9.29346"]');
			for (var i = 0; i < paths.length; i++) {
				var svg = paths[i].closest('svg');
				if (!svg) continue;
				var r = svg.getBoundingClientRect();
				if (r.width > 0 && r.height > 0) return true;
			}
			return false;
		} catch(e) { return false; }
	})()`
	// 豆包生成门禁(GeneratingJS):覆盖生成的【两个阶段】,任一为真即「仍在生成」。
	//
	// ⚠ 2026-06-06 cmd/shotdbg 有头全生命周期实测取证(豆包已登录,/prep→/send 联网搜索长问题,逐选择器+信号每秒采样):
	//   - 信号1【答案流式期】:发送键 #flow-end-msg-send 存在但被隐藏(rect 0×0 / visibility:hidden / display:none /
	//     opacity:0)= 停止键占位、仍在生成;答完后发送键移除或复位可见。
	//   - 信号2【思考/联网搜索期(答案尚未开始)】:底部 loading 旋转容器 [class*="loading-container"] 可见。
	//     实测此阶段【发送键可能尚未渲染(absent)】——仅靠信号1 会漏判,故必须叠加 loading 信号。
	//
	// 早停真因(本次实测彻底定位,推翻"仅联网搜索期静止"的旧判断):豆包答案【开始前】有一段思考/联网搜索期
	// (实测 4~17s 不等),期间纯答案容器 .md-box-root 为空,但旧的长度探针选择器 [data-target-id="message-box-target-id"]
	// 【同时命中用户问题气泡】→ 探到用户问题本身(~48-61字)且静止 ≥4500ms → content_stable 误判答完 → 抽到残文/分享在
	// 真答案前跑(分享流程出现却取不到链接)。这正是用户报障"豆包没等回复完成就分享"的真因。
	//
	// 根治:① StableSelectors 收窄到【纯答案容器 .md-box-root】(实测 count=1、思考期恒 0 不达 MinLength → everReachedMin
	//        永不在答案前置真 → content_stable 无法早停);② GeneratingJS 双信号补强中途停顿;③ HardStableForMs=30000 兜底。
	// HardStableForMs 兜底:信号失真时最坏多等 30s 凭"内容彻底静止"强制完成(拿到完整正文),不空耗到总超时(240s)。
	doubaoGeneratingJS := `(function(){
		try {
			// 信号1:答案流式期 —— 发送键存在但被隐藏。
			var btn = document.querySelector('#flow-end-msg-send');
			if (btn) {
				var r = btn.getBoundingClientRect();
				if (r.width <= 0 || r.height <= 0) return true;
				var cs = window.getComputedStyle(btn);
				if (cs.visibility === 'hidden' || cs.display === 'none' || parseFloat(cs.opacity || '1') === 0) return true;
			}
			// 信号2:思考/联网搜索期 —— 底部 loading 旋转容器可见(此阶段发送键可能尚未渲染)。
			var lc = document.querySelectorAll('[class*="loading-container"]');
			for (var i = 0; i < lc.length; i++) {
				var rr = lc[i].getBoundingClientRect();
				if (rr.width > 0 && rr.height > 0) return true;
			}
			return false; // 发送键可见/移除 且 无 loading → idle/答完
		} catch(e) { return false; }
	})()`
	done := DoneDetection{
		Mode:        "both",
		StableForMs: 4500,
		IntervalMs:  1200,
		MinLength:   20,
		ExtraJS:     doneJS,
		// StableSelectors 仅用于【完成检测的长度探针】(正文抽取仍走完整 ResponseSelectors)。收窄到纯答案容器
		// .md-box-root(实测唯一只命中助手答案、不含用户问题气泡的容器),根治"思考期把用户问题当答案"的早停。
		// ⚠ 抗改名兜底:第三条 `[data-message-id] [class*="md-box"]` 用 md-box 前缀模糊匹配 —— 若豆包把 .md-box-root
		// 改名(如 .md-box-XXXX),前两条精确类失配会让长度探针恒 0、everReachedMin 永假、连 HardStableFor 也无法触发
		// → 每个 query 走满 240s 超时。前缀兜底在改名后仍命中助手答案(用户气泡无 md-box 后代,不会误入)。
		StableSelectors: []string{`.md-box-root`, `div[data-message-id] .md-box-root`, `[data-message-id] [class*="md-box"]`},
		GeneratingJS:    doubaoGeneratingJS,
		HardStableForMs: 30000,
	}
	// 豆包截图:虚拟列表(scroller 类名带 v_list_scroller),页面本身不滚,回复在内层滚动容器。
	// 用 tall_element 路径:把 CDP viewport 撑高 → flex 滚动容器长到容纳全文 + 触发虚拟列表
	// IntersectionObserver mount 所有 row → captureViewport(CDP 直接裁,不等元素稳定)裁到
	// scroller 矩形(天然排除左侧 sidebar + 顶部)。
	//
	// 替代旧的 long_expand + anchorDoubaoMainScroller + flattenSPALayout 启发式:那套在豆包
	// 2026-06 改版后测错主区高度 → 截断到输入框 + 下方大片空白(实测复现)。tall_element 不依赖
	// 易变的 message 节点锚定/flatten,只靠"撑高 viewport + 裁 scroller",实测稳定。
	// CropSelector 用 [class*="v_list_scroller"]:豆包 scroller 类名前缀稳定,只有 -XXXX 哈希变。
	shot := ScreenshotConfig{
		Mode:         "tall_element",
		CropSelector: `[class*="v_list_scroller"]`,
		// 真站校准(2026-06-26):截图前隐藏遮挡答复的浮层——促销弹窗「任务模式上线」(Semi modal)
		// 与模式下拉「快速/专家/任务」(radix popover)。expand_css 仅注入到截图期、截后即还原。
		ExpandCSS: `.semi-modal-mask,.semi-modal-wrap,[class*="semi-modal"],[data-radix-popper-content-wrapper],[class*="menu-container-"],[class*="banner-"]{display:none !important;}`,
	}
	// HealthCheck 跟 LoginCheck DSL **完全一致** — 扫码成功的判定标准
	// 等于健康检查的标准。老的"单 selector 命中即 healthy"误判严重:
	// 豆包主页旧编辑器未登录时也可能留在 DOM 里(被 login modal 盖住),会标 healthy。
	// 用 all_of 组合("没'登录'按钮 AND 有可见且具消息语义的 composer")杜绝误报。
	hc := HealthCheck{
		URL: "https://www.doubao.com/chat",
		AllOf: []LoginCheckRule{
			{Kind: "no_text", Texts: []string{"登录", "登入"}, MinWidth: 1, MinHeight: 1},
			{Kind: "has_visible", Selectors: doubaoComposerSelectors, MinWidth: 100, MinHeight: 10},
		},
		// SuccessSelector 留作回退路径(DSL 解析失败兜底);线上路径走 DSL
		SuccessSelector: doubaoComposerSelectors[0],
	}
	// 豆包扫码登录流程(对齐真实 DOM 结构):
	//   1. 访问 /chat 主页(豆包没有独立 /login 页)
	//   2. 点 <button class="...login-btn-header-XXX">登录</button>
	//      → 弹 modal,modal 内 <div class="qrcode-XXX"><svg width="168" height="168">
	//        circle 拼接的二维码</svg></div> + 兄弟 div"打开 豆包 App - 点击扫一扫"
	//   3. 扫码后 modal 关闭、textarea 渲染、"登录"按钮消失
	//
	// LoginPrepareSteps 双保险:
	//   - 先用 selector(class 前缀 login-btn-header- 是固定的,后缀哈希会变),
	//     rod 用 CDP 输入事件,对 React/Semi UI 触发最稳
	//   - 再用 click_by_text 兜底(class 名万一改了的话)
	loginPrep := []PrepareStep{
		{Action: "click", Selector: `button[class*="login-btn-header"]`},
		{Action: "wait_ms", Value: 800},
		{Action: "click_by_text", Texts: []string{"登录", "登入"}},
		{Action: "wait_ms", Value: 1200},
	}
	// 豆包二维码抓取:策略链先 selector(命中 .qrcode-* 容器内的 svg,
	// captureBySelectors 自动序列化),其次文本锚点("打开 豆包 App - 点击扫一扫"
	// 这段文本归一化后含"豆包App",上溯找兄弟 svg),最后兜底 svg_circles。
	// SVGMinCircles 提到 200:豆包 168×168 二维码实测 circle 数远超 200,
	// 提高阈值能过滤掉网页里其它带 circle 的装饰 svg。
	qrCapture := QRCaptureConfig{
		TextAnchors: [][]string{
			{"豆包App"},
			{"豆包", "扫一扫"},
			{"打开", "豆包"},
		},
		SizeMin:        80,
		SizeMax:        420,
		Strategies:     []string{"selector", "text_anchor", "svg_circles"},
		SVGMinCircles:  200,
		AncestorLookup: 6,
	}
	// 登录态判定:DSL 表达"无可见'登录'按钮 AND 有较大可见消息编辑器"。
	// 完全替代旧版手写的 JS;新平台来了基本不再需要写 JS,改 DSL 即可。
	loginCheck := LoginCheckConfig{
		AllOf: []LoginCheckRule{
			{Kind: "no_text", Texts: []string{"登录", "登入"}, MinWidth: 1, MinHeight: 1},
			{Kind: "has_visible", Selectors: doubaoComposerSelectors, MinWidth: 100, MinHeight: 10},
		},
	}
	return Rule{
		PlatformCode: "doubao",
		PlatformName: "豆包",
		Enabled:      1,
		IsSystem:     1,
		HomeURL:      "https://www.doubao.com/chat",
		// 豆包没有独立登录页,直接用 chat URL,prepare 步骤会点"登录"按钮触发 modal
		LoginURL:       "https://www.doubao.com/chat",
		InputSelectors: mustJSON(doubaoComposerSelectors),
		// 2026-05 豆包改版:发送按钮从 data-testid 改成 id=flow-end-msg-send + data-dbx-name=button。
		// 老 selector (chat_input_send_button / aria-label="发送") 全部失效 → click 找不到元素 →
		// 兜底 PressEnter 在 textarea 触发换行而非发送 → 4 分钟超时 response 为空。
		// 新 selectors 按"最具体到最通用"排序,并显式过滤 aria-disabled=true。
		SendSelectors: mustJSON([]string{
			`button#flow-end-msg-send[aria-disabled="false"]:not([disabled]):not([hidden]):not([aria-hidden="true"])`,
		}),
		ResponseSelectors: mustJSON([]string{`.md-box-root`, `[data-testid="message-content"]`, `[data-testid="receive_message"]`, `[data-target-id="message-box-target-id"]`}),
		LoggedInSelectors: mustJSON(doubaoComposerSelectors), // fallback,新 LoginCheck 走 DSL
		LoginPrepareSteps: mustJSON(loginPrep),
		LoginCheck:        mustJSON(loginCheck),
		QRCapture:         mustJSON(qrCapture),
		// 豆包二维码 selector 列表(配合 captureBySelectors 的 SVG 自动序列化能力):
		// 命中 div[class*="qrcode"] 容器或里面的 svg → trySelectorSVG 直接序列化矢量,
		// 比 bitmap 截图清晰且体积小。后面留 canvas/img 兜底应对豆包改版。
		QRCodeSelectors: mustJSON([]string{
			`div[class*="qrcode"] svg`,
			`div[class*="qrcode"]`,
			`svg[width="168"]`,
			`canvas[class*="qrcode"]`,
			`img[src*="qrcode"]`,
			`img[alt*="二维码"]`,
			`div[class*="qrcode"] canvas`,
			`div[class*="qrcode"] img`,
			`div[class*="login-qrcode"]`,
		}),
		CaptchaConfig: mustJSON(captcha),
		// 豆包发问前先点侧栏"新对话"开一个全新会话:否则复用同账号常驻上下文时,
		// 本轮问题可能被追加进上一次监测会话,造成上下文污染 + 分享链接"全选"打包整段历史。
		// 登录流程本身只做被动检测,不会发送测试问题。文案候选按 DOM 顺序(侧栏按钮在历史项
		// 之前)优先命中按钮;不开任何 toggle 保持测评一致性。
		PrepareSteps: mustJSON([]PrepareStep{
			{Action: "click_by_text", Texts: []string{"新对话", "新建对话", "开启新对话"}},
			{Action: "wait_ms", Value: 900},
		}),
		DoneDetection:    mustJSON(done),
		ScreenshotConfig: mustJSON(shot),
		// 豆包分享:分享图标在每条消息的 hover 工具栏里(data-trigger-type=hover,未 hover
		// 不挂载 DOM),故必须先用真实鼠标 hover 最新回复让工具栏出现,再点分享图标
		// (svg path d 起始 "M11.052")→ 全选 → 复制链接,链接进剪贴板(clipboardHookJS 抓回)。
		ShareConfig: mustJSON(ShareConfig{
			Enabled: true,
			Steps: []PrepareStep{
				{Action: "hover", Selector: `[data-target-id="message-box-target-id"]`},
				{Action: "wait_ms", Value: 700},
				{Action: "eval", Script: `(function(){try{var ps=document.querySelectorAll('svg path');for(var i=0;i<ps.length;i++){var d=ps[i].getAttribute('d')||'';if(d.indexOf('M11.052')===0){var c=ps[i].closest('button,div[role="button"],[data-dbx-name="button"]')||ps[i].parentElement;if(c){c.click();return true;}}}return false;}catch(e){return false;}})()`},
				{Action: "wait_ms", Value: 1000},
				// 全选默认就是勾选态,用 ensure_active 幂等保证勾选(再点会取消选择→复制空)。
				{Action: "click_by_text", Texts: []string{"全选"}, EnsureActive: true},
				{Action: "wait_ms", Value: 400},
				{Action: "click_by_text", Texts: []string{"复制链接"}},
			},
			FromClipboard: true,
			// 专属正则:只认豆包 thread 分享链接,防剪贴板读空时误抓答案正文里的外链。
			LinkRegex: `https?://[^\s"'<>]*doubao\.com/thread/[^\s"'<>]+`,
			WaitMs:    1800,
		}),
		// 联网搜索信源(2026-06-26 真站校准):豆包把信源做成正文内 <a title="autolink">,href 是
		// link.wtturl.cn/?target=<真实URL> 跳转;ExtractCitations 解 target 还原真实文章 URL(autohome/雪球/中青网等)。
		CitationSelectors: mustJSON([]string{`a[title="autolink"]`}),
		// 账号显示名(2026-06-26 真站攻克):豆包昵称不在 DOM,在 profile API(带鉴权裸 fetch 404)→ 被动捕获
		// /alice/profile/self 响应取 data.profile_brief.nickname(实测「vulgar-sir」)。
		AccountNameAPI: mustJSON(AccountNameAPIConfig{URLPattern: "/alice/profile/self", NamePath: "data.profile_brief.nickname"}),
		HealthCheck:    mustJSON(hc),
		AskTimeoutSec:  240,
	}
}

func buildDeepseekRule() Rule {
	deepseekComposerSelectors := []string{
		`textarea[placeholder*="DeepSeek"][placeholder*="发送消息"]:not([disabled]):not([readonly]):not([hidden]):not([aria-hidden="true"])` + composerScopeExclusions,
		`div[contenteditable="true"][role="textbox"][aria-label*="发送消息"]:not([hidden]):not([aria-hidden="true"])` + composerScopeExclusions,
		`div[contenteditable="true"][role="textbox"][aria-label*="DeepSeek"]:not([hidden]):not([aria-hidden="true"])` + composerScopeExclusions,
		`div[contenteditable="true"][role="textbox"][data-placeholder*="发送消息"]:not([hidden]):not([aria-hidden="true"])` + composerScopeExclusions,
		`div[contenteditable="true"][role="textbox"][data-placeholder*="DeepSeek"]:not([hidden]):not([aria-hidden="true"])` + composerScopeExclusions,
		`div[contenteditable="true"][role="textbox"]:has([data-placeholder*="发送消息"]):not([hidden]):not([aria-hidden="true"])` + composerScopeExclusions,
		`textarea#chat-input:not([disabled]):not([readonly]):not([hidden]):not([aria-hidden="true"])` + composerScopeExclusions,
	}
	// DeepSeek 完成检测/生成门禁:监视 composer 右下角的【圆形主按钮】(发送/停止键同一元素切换图标)。
	//
	// ⚠ 2026-06-06 cmd/shotdbg 有头实测(deepseek 已登录,/send 长问题高频探测,生成中 len 62→1093 增长全程取证):
	//   - 旧 doneJS 依赖的 `.ds-icon-button--sizing-container` 在当前 DeepSeek DOM 中【已不存在】(querySelectorAll
	//     命中数=0),且新按钮【不再用 aria-disabled 属性】(恒 null)→ 旧 doneJS 恒返回 false、完全失效,
	//     完成检测只能靠 content_stable 5s 静止兜底 → R1 深度思考/联网搜索的【中途停顿】里被早停 →
	//     正文抽到残文、分享在生成中跑(分享流程出现但取链接落空)。这正是用户报障的两个症状根因。
	//   - 实测信号(圆形主按钮 .ds-button--primary.ds-button--filled.ds-button--circle):
	//       生成中 → 显示【停止方块图标】path d 起始 "M2 4.88",className 不含 disabled;
	//       答完/idle → 复位【发送箭头图标】path d 起始 "M8.3125",空输入时附 ds-button--disabled。
	//     path 的 d 是矢量几何、不随 CSS-module 哈希漂移,是最稳的图标签名。
	deepseekSendBtnFinder := `var b = document.querySelector('.ds-button--primary.ds-button--filled.ds-button--circle')
				|| document.querySelector('.ds-button--primary.ds-button--filled');`
	doneJS := `(function(){
		try {
			` + deepseekSendBtnFinder + `
			if (b) {
				var p = b.querySelector('svg path');
				// 归一化 path 分隔符:SVG moveto 可序列化为 "M2 4.88"/"M2,4.88"/"M2  4.88",统一成单空格再前缀匹配,
				// 防 DeepSeek 换打包(SVGO 逗号分隔)使签名失配 → 门禁/完成判定整体失效。
				var d = (p ? (p.getAttribute('d') || '') : '').replace(/[,\s]+/g, ' ');
				if (d.indexOf('M8.3125') === 0) return true;   // 发送箭头复位 = 答完
				if (d.indexOf('M2 4.88') === 0) return false;  // 停止方块图标 = 仍在生成
			}
			// 老版兜底(DeepSeek 改版前 textarea + sizing-container 形态,留作向后兼容):
			var ta = document.querySelector('textarea#chat-input')
				|| document.querySelector('textarea[placeholder*="发消息"]');
			if (ta) {
				var root = null, pp = ta;
				for (var i = 0; i < 10 && pp; i++) {
					if (pp.querySelector && pp.querySelector('.ds-icon-button--sizing-container')) { root = pp; break; }
					pp = pp.parentElement;
				}
				if (root) {
					var btns = root.querySelectorAll('.ds-icon-button--sizing-container');
					if (btns.length) return (btns[btns.length - 1].getAttribute('aria-disabled') || '') === 'true';
				}
			}
			return false;
		} catch(e) { return false; }
	})()`
	// 生成门禁:圆形主按钮显示【停止方块图标(path "M2 4.88")】且未禁用 = 仍在生成。生成中绝不判完成
	// (重置软计时器+清零 doneJS 连击,跨 R1 思考期 / 联网搜索期 / 答案流式期 / 中途停顿全程恒真,实测零误报)。
	// 答完图标复位发送箭头(path "M8.3125")、或空输入时按钮带 disabled 类 → 返回 false。
	deepseekGeneratingJS := `(function(){
		try {
			` + deepseekSendBtnFinder + `
			if (!b) return false;
			var r = b.getBoundingClientRect();
			if (r.width <= 0 || r.height <= 0) return false;
			if ((b.className || '').toString().indexOf('disabled') >= 0) return false; // 禁用 = idle/答完
			var p = b.querySelector('svg path');
			var d = (p ? (p.getAttribute('d') || '') : '').replace(/[,\s]+/g, ' '); // 归一化分隔符(见 doneJS 注释)
			return d.indexOf('M2 4.88') === 0; // 停止方块图标 = 仍在生成
		} catch(e) { return false; }
	})()`
	done := DoneDetection{
		Mode:            "both",
		StableForMs:     5000,
		IntervalMs:      1500,
		MinLength:       20,
		ExtraJS:         doneJS,
		GeneratingJS:    deepseekGeneratingJS,
		HardStableForMs: 30000,
	}
	// DeepSeek 必须开 EmulatePrint:DeepSeek 的 ds-virtual-list--printable 类
	// 在 @media print 下展开虚拟列表把所有历史消息渲染出来。否则只 inject CSS 没用,
	// 虚拟列表 row 仍只 mount 当前可视区那几条,长截图被压缩成可视区那一屏。
	shot := ScreenshotConfig{
		Mode:          "long_expand",
		ScrollRepeats: 4,
		EmulatePrint:  true,
		ExpandCSS: strJoin(
			"*, *::before, *::after { transition: none !important; animation: none !important; }",
			"html, body { overflow: visible !important; height: auto !important; max-height: none !important; }",
			`[class*="scroll"], [class*="Scroll"] { overflow: visible !important; max-height: none !important; height: auto !important; }`,
			".ds-scroll-area, .ds-virtual-list, .ds-virtual-list-items, .ds-virtual-list-visible-items { overflow: visible !important; max-height: none !important; height: auto !important; min-height: 0 !important; }",
			`[data-observe-row], .v_list_row { position: relative !important; transform: none !important; top: auto !important; }`,
		),
	}
	// 先点"开启新对话"开全新会话(同豆包,避免上下文污染),再设深度思考/联网 toggle
	// (新会话会把 toggle 重置回默认,故先开会话后设 toggle 顺序正确)。
	prepare := []PrepareStep{
		{Action: "click_by_text", Texts: []string{"开启新对话", "New chat", "新对话"}},
		{Action: "wait_ms", Value: 900},
		{Action: "click_by_text", Texts: []string{"深度思考", "DeepThink", "R1"}, EnsureActive: true},
		{Action: "wait_ms", Value: 300},
		{Action: "click_by_text", Texts: []string{"智能搜索", "联网搜索", "联网", "Web Search"}, EnsureActive: true},
		{Action: "wait_ms", Value: 400},
	}
	// HealthCheck DSL 跟 LoginCheck 完全一致 — 同一份"是否真登录"判定逻辑。
	// 不在 /sign_in + 已挂载语义化消息编辑器才算 healthy;DeepSeek 登出后会被 redirect
	// 回 /sign_in,not_on_url 一条就足以否定;两条 AND 比单 selector 命中稳得多。
	hc := HealthCheck{
		URL: "https://chat.deepseek.com/",
		AllOf: []LoginCheckRule{
			{Kind: "not_on_url", URLPrefix: "/sign_in"},
			{Kind: "has_visible", Selectors: deepseekComposerSelectors, MinWidth: 100, MinHeight: 10},
		},
		// 老路径回退兜底,DSL 解析失败时用
		SuccessSelector: deepseekComposerSelectors[1],
	}
	// DeepSeek 登录态:URL 不在 /sign_in + 语义化消息编辑器可见。旧版 textarea
	// 只保留带稳定 id/双关键词占位的兼容项，不允许裸 textarea/contenteditable。
	loginCheck := LoginCheckConfig{
		AllOf: []LoginCheckRule{
			{Kind: "not_on_url", URLPrefix: "/sign_in"},
			{Kind: "has_visible", Selectors: deepseekComposerSelectors, MinWidth: 100, MinHeight: 10},
		},
	}
	// DeepSeek 二维码抓取:微信扫码在跨域 iframe 内,优先 selector 命中 iframe[src*=weixin],
	// 然后走 iframe_traverse 进入 iframe 找 img,最后 iframe_rect 把 iframe 元素本身截下来。
	// SVG 走最后兜底 — DeepSeek 也用了一些图标 svg,SVGMinCircles 留 0 容易误识别,这里不参与。
	qrCapture := QRCaptureConfig{
		SizeMin:        100,
		SizeMax:        500,
		Strategies:     []string{"selector", "iframe_traverse", "iframe_rect", "canvas", "img_base64"},
		SVGMinCircles:  0,
		AncestorLookup: 6,
	}
	return Rule{
		PlatformCode: "deepseek",
		PlatformName: "DeepSeek",
		Enabled:      1,
		IsSystem:     1,
		HomeURL:      "https://chat.deepseek.com/",
		LoginURL:     "https://chat.deepseek.com/sign_in",
		// DeepSeek 改版:输入框 textarea → contenteditable div。
		// 新 selector 在前(改版后的常见形态),老 textarea selector 留作兼容兜底,
		// 哪天 DeepSeek 又改回 textarea 不会让规则瞬间失效。
		InputSelectors: mustJSON(deepseekComposerSelectors),
		// 发送按钮是输入框右下角带 ds 主按钮语义的圆形 role=button；禁止通用 submit 兜底。
		SendSelectors: mustJSON([]string{
			`div[role="button"].ds-button--primary.ds-button--circle:not(.ds-button--disabled):not([aria-disabled="true"]):not([hidden]):not([aria-hidden="true"])`,
		}),
		// 回复容器:DeepSeek 自家 class 习惯用 `ds-` 前缀,即使改版也大概率保留命名空间。
		// 留旧的精准 selector 在前,通用模糊匹配在后兜底。
		ResponseSelectors: mustJSON([]string{
			`.ds-assistant-message-main-content`,
			`.ds-markdown`,
			`[class*="ds-assistant"]`,
		}),
		// fallback 路径与 LoginCheck 使用同一组受限 composer。
		LoggedInSelectors: mustJSON(deepseekComposerSelectors),
		LoginCheck:        mustJSON(loginCheck),
		QRCapture:         mustJSON(qrCapture),
		// DeepSeek 二维码在 open.weixin.qq.com 跨域 iframe 里。
		// **iframe[src*="weixin"] 必须在第一位** — 主 frame 直接能命中 iframe 元素,
		// element.Screenshot() 截 iframe 的可视区域即可拿到完整二维码视觉效果。
		// 后面是 fallback:站点改版或者 SPA 不用 iframe 时,走 canvas/img 兜底。
		QRCodeSelectors: mustJSON([]string{
			`iframe[src*="weixin"]`,
			`iframe[src*="login"]`,
			`canvas[class*="qrcode"]`,
			`img[class*="qrcode"]`,
			`div[class*="qrcode"] canvas`,
			`div[class*="qrcode"] img`,
		}),
		CaptchaConfig: mustJSON(CaptchaConfig{
			Selectors: []string{`iframe[src*="captcha"]`, `[class*="captcha"]`},
			Keywords:  []string{"请完成验证", "滑块验证", "安全检测", "Verify you are human"},
		}),
		PrepareSteps:     mustJSON(prepare),
		DoneDetection:    mustJSON(done),
		ScreenshotConfig: mustJSON(shot),
		// DeepSeek 分享:点分享图标(svg path d 起始 "M7.95889")→ 全选 →
		// 创建分享链接 → 创建并复制,链接显示在弹窗 footer 的 ._6e657a3 元素里。
		ShareConfig: mustJSON(ShareConfig{
			Enabled: true,
			Steps: []PrepareStep{
				{Action: "eval", Script: `(function(){try{var ps=document.querySelectorAll('svg path');for(var i=0;i<ps.length;i++){var d=ps[i].getAttribute('d')||'';if(d.indexOf('M7.95889')===0){var c=ps[i].closest('div[role="button"],button,[class*="ds-button"],[class*="ds-icon"]')||ps[i].parentElement;if(c){c.click();return true;}}}return false;}catch(e){return false;}})()`},
				{Action: "wait_ms", Value: 1000},
				{Action: "click_by_text", Texts: []string{"全选"}, EnsureActive: true}, // 默认已勾,幂等保证勿取消
				{Action: "wait_ms", Value: 400},
				{Action: "click_by_text", Texts: []string{"创建分享链接"}},
				{Action: "wait_ms", Value: 1000},
				{Action: "click_by_text", Texts: []string{"创建并复制"}},
			},
			LinkSelector: `._6e657a3`,
			LinkRegex:    `https://chat\.deepseek\.com/share/[^\s"'<>]+`,
			WaitMs:       1800,
		}),
		// 联网搜索信源(2026-06-26 真站校准):DeepSeek 把信源做成答复内带编号的外链(<a target=_blank
		// rel=noreferrer>),实测捕获澎湃/ofweek/news18a 等真实源 URL。
		CitationSelectors: mustJSON([]string{`[class*="markdown"] a[target="_blank"]`}),
		// 账号显示名(真站攻克):昵称在 profile API → 被动捕获 /api/v0/users/current 取 data.biz_data.id_profile.name。
		AccountNameAPI: mustJSON(AccountNameAPIConfig{URLPattern: "/api/v0/users/current", NamePath: "data.biz_data.id_profile.name"}),
		HealthCheck:    mustJSON(hc),
		AskTimeoutSec:  240,
	}
}

func buildQianwenRule() Rule {
	qianwenComposerSelectors := []string{
		`div[data-chat-input-shell="true"] div[data-slate-editor="true"][contenteditable="true"]:not([hidden]):not([aria-hidden="true"])` + composerScopeExclusions,
		`div[data-slate-editor="true"][contenteditable="true"][role="textbox"]:not([hidden]):not([aria-hidden="true"])` + composerScopeExclusions,
	}
	// 千问目前未观察到验证码触发,只放通用关键词作前置兜底,
	// 未来上风控时改 admin 端配置即可,不必发版改 seed。
	captcha := CaptchaConfig{
		Selectors: []string{
			`iframe[src*="captcha"]`,
			`[class*="captcha"]`,
			`[id*="captcha"]`,
		},
		Keywords: []string{
			"请完成验证", "滑块验证", "安全检测",
			"Verify you are human",
		},
	}
	// 千问流式完成检测:改用「生成门禁 GeneratingJS + content_stable」,弃用按钮 doneJS。
	//
	// ⚠ 2026-06-06 cmd/shotdbg 实测(两次独立复现中途停顿 15~16s,内容静止后又续写):
	//   ① 旧的「停止键 button[aria-label="停止回答"]」已失效——生成中它根本不渲染(无 aria-label,
	//      停止控件是无语义纯图标,全页扫不到 停/stop)。
	//   ② 旧的「发送键 button[aria-label="发送消息"] 恢复+disabled = 答完」严重不可靠——发送键在
	//      生成进行到约 40% 处(t+11s,内容仍在涨)就提前恢复并 disabled,doneJS 据此会【在答案没写完时
	//      就误判答完】→ 正是 task29 q78「答案表格中途断」的截断真因。
	//   ③ 千问有【中途停顿】(内容静止 15~16s 后才续写),content_stable 5s 在停顿里也会误判答完。
	//
	// 唯一在「生成期(含中途停顿)恒为真、答完即假」的干净信号:右下「滚动到底」按钮内的旋转圈在生成期带
	// loading-* 类(class 形如 "rotate-circle-XXXX rotate-circle loading-YYYY",后缀 CSS-module 哈希,故双
	// contains 匹配),答完该 loading 类移除。两次停顿实测全程命中、答完即灭(详见会话取证)。
	// 故配 GeneratingJS=该 loading 圈可见 + HardStableForMs=30000 兜底,与 Kimi/文心同构;Mode 收为
	// content_stable(丢弃不可靠的按钮 doneJS,避免发送键提前恢复触发早停)。
	// InputClearsOnSend 显式 true:千问 slate 发送后【会清空】,保留原 both 模式下的发送确认行为(防改 Mode
	// 后 inputClearsForDone 默认翻成 false 导致发送逻辑回归)。
	qianwenGeneratingJS := `(function(){
		try {
			var els = document.querySelectorAll('[class*="rotate-circle"][class*="loading"]');
			for (var i = 0; i < els.length; i++) {
				var r = els[i].getBoundingClientRect();
				if (r.width > 0 && r.height > 0) return true;
			}
			return false;
		} catch(e) { return false; }
	})()`
	// StableForMs 取 8000(>默认 5000):实测 loading 圈会在「真正写完前 ~5-6s」就熄灭(收尾增长期 gen=false 但
	// 内容仍会续写一波),5000 在该尾隙里险些误判(实测计时到 4947ms 时内容才续写、仅差 53ms)。8000 给足余量
	// 覆盖该尾隙;长停顿(实测 26s)由 GeneratingJS 门禁兜住、与此正交。
	done := DoneDetection{
		Mode:              "content_stable",
		StableForMs:       8000,
		IntervalMs:        1500,
		MinLength:         20,
		InputClearsOnSend: boolPtr(true),
		GeneratingJS:      qianwenGeneratingJS,
		HardStableForMs:   30000,
	}
	// 千问:回复在内层 h-full 滚动容器 .message-list-scroll-container(可见 ~636px,
	// 但 scrollHeight 是全文),页面本身不滚。改用 tall_element 路径:把 CDP viewport 撑高到
	// 容器全文高度 → height:100% 的容器自然长到容纳全文 → 元素级截到该容器(天然排除左侧 sidebar)。
	//
	// 不再用 long_expand:旧方案 CropSelector 选了 #message-list-scroller(实为 740px 内层 wrapper,
	// 太短),且 ExpandCSS 的 height:auto 把 flex h-full 容器压成 0 → 截出底部输入框窄带。
	// 实测 2026-06-03:tall_element 撑高 viewport 截出完整右侧内容区。
	// 不设 ExpandCSS(撑高即够;height:auto 反而压塌容器),不开 EmulatePrint。
	shot := ScreenshotConfig{
		Mode:         "tall_element",
		CropSelector: ".message-list-scroll-container",
	}
	// 千问 LoginPrepareSteps:与豆包同模式(主页 + modal 登录,无独立 /login)。
	//   1. 点未登录态右上"登录"按钮(class 含 bg-black-button 黑底按钮)
	//   2. 等 modal 渲染
	//   3. click_by_text 兜底,防 class 改名
	loginPrep := []PrepareStep{
		{Action: "click", Selector: `button.bg-black-button`},
		{Action: "wait_ms", Value: 800},
		{Action: "click_by_text", Texts: []string{"登录", "登入"}},
		{Action: "wait_ms", Value: 1200},
	}
	// 千问二维码:svg 用 <path> 拼(viewBox 0 0 37 37,176×176),不是 circle 数组
	// → svg_circles 不再是主路径。selector 命中 StyledQRCodeWrapper 容器内 svg,
	// text_anchor 抓"用千问APP扫码登录"附近 svg 兜底。SVGMinCircles 留 50 防纯装饰 svg。
	qrCapture := QRCaptureConfig{
		TextAnchors: [][]string{
			{"千问APP", "扫码"},
			{"千问App"},
			{"用千问APP扫码"},
		},
		SizeMin:        120,
		SizeMax:        300,
		Strategies:     []string{"selector", "text_anchor", "svg_circles"},
		SVGMinCircles:  50,
		AncestorLookup: 6,
	}
	// 登录态 DSL:无"登录"按钮 AND 有较大可见 slate 富文本输入框。
	// 跟豆包结构一致,只是 has_visible 走 slate 富文本而不是 textarea。
	loginCheck := LoginCheckConfig{
		AllOf: []LoginCheckRule{
			{Kind: "no_text", Texts: []string{"登录", "登入"}, MinWidth: 1, MinHeight: 1},
			{
				Kind:      "has_visible",
				Selectors: qianwenComposerSelectors,
				MinWidth:  200, MinHeight: 20,
			},
		},
	}
	hc := HealthCheck{
		URL:             "https://www.qianwen.com/chat",
		AllOf:           loginCheck.AllOf,
		SuccessSelector: qianwenComposerSelectors[0],
	}
	return Rule{
		PlatformCode: "qianwen",
		PlatformName: "通义千问",
		Enabled:      1,
		IsSystem:     1,
		// 千问主页 = 新对话页 = 登录入口,无独立 /login(同豆包模式)
		HomeURL:  "https://www.qianwen.com/chat",
		LoginURL: "https://www.qianwen.com/chat",
		// 千问是 slate 富文本(不是 textarea),只接受 slate 标记或 textbox 语义。
		InputSelectors: mustJSON(qianwenComposerSelectors),
		// 三态共用 aria-label="发送消息",:not([disabled]) 排除空闲态;
		// 流式态 aria-label="停止回答" 由 doneJS 检测,不在此列。
		SendSelectors: mustJSON([]string{
			`button[type="button"][aria-label="发送消息"]:not([disabled]):not([aria-disabled="true"]):not([hidden]):not([aria-hidden="true"])`,
		}),
		// 千问答复 markdown 必须位于 answer wrapper 内，排除思考块、历史编辑器和推荐卡片。
		ResponseSelectors: mustJSON([]string{
			`[data-chat-answers-wrap] #qk-markdown-react.qk-markdown.qk-markdown-react`,
			`[data-chat-answers-wrap] .qk-markdown.qk-markdown-react`,
			`.chat-answers-card-wrap .answer-common-card .qk-markdown`,
		}),
		// fallback 路径,新 LoginCheck DSL 走 has_visible/no_text
		LoggedInSelectors: mustJSON(qianwenComposerSelectors),
		LoginPrepareSteps: mustJSON(loginPrep),
		LoginCheck:        mustJSON(loginCheck),
		QRCapture:         mustJSON(qrCapture),
		// 容器 class 后缀(如 tongyi-login-8096)是 CSS Modules 哈希,用前缀模糊匹配。
		// 176×176 + viewBox 0 0 37 37 是千问 QR 独有签名。
		QRCodeSelectors: mustJSON([]string{
			`div[class*="StyledQRCodeWrapper-tongyi-login"] svg`,
			`div[class*="QRCodeWrapper"] svg`,
			`svg[width="176"][viewBox="0 0 37 37"]`,
			`svg[viewBox="0 0 37 37"]`,
			`div[class*="qrcode"] svg`,
			`canvas[class*="qrcode"]`,
			`img[src*="qrcode"]`,
		}),
		CaptchaConfig: mustJSON(captcha),
		// 千问发问前先点"新对话"开全新会话(同豆包,避免上下文污染);不开"思考/研究"等
		// toggle 以保持测评结果一致性。文案待本地有头浏览器实测核实(可能是"新对话"或"+")。
		PrepareSteps: mustJSON([]PrepareStep{
			{Action: "click_by_text", Texts: []string{"新对话", "新建对话"}},
			// 真站会在新会话创建后异步重挂 Slate composer；900ms 时开始输入会撞上
			// 节点替换并在派发前失配。等待首轮会话初始化稳定后再定位编辑器。
			{Action: "wait_ms", Value: 2500},
		}),
		DoneDetection:    mustJSON(done),
		ScreenshotConfig: mustJSON(shot),
		// 千问分享:点分享图标(svg path d 起始 "M512 119.168")→ 全选 → 分享,
		// 链接显示在弹窗 footer 的 .content-footer-link-syxdaP 元素里。
		ShareConfig: mustJSON(ShareConfig{
			Enabled: true,
			Steps: []PrepareStep{
				{Action: "eval", Script: `(function(){try{var ps=document.querySelectorAll('svg path');for(var i=0;i<ps.length;i++){var d=ps[i].getAttribute('d')||'';if(d.indexOf('M512 119.168')===0){var c=ps[i].closest('div[class*="cursor-pointer"],button,div[role="button"]')||ps[i].parentElement;if(c){c.click();return true;}}}return false;}catch(e){return false;}})()`},
				{Action: "wait_ms", Value: 1000},
				{Action: "click_by_text", Texts: []string{"全选"}, EnsureActive: true}, // 默认已勾,幂等保证勿取消
				{Action: "wait_ms", Value: 400},
				// 真站校准(2026-06-26):面板动作按钮是「复制链接」(非「分享」),链接复制进剪贴板由钩子抓回。
				{Action: "click_by_text", Texts: []string{"复制链接", "复制"}},
				{Action: "wait_ms", Value: 1200},
			},
			// 链接进剪贴板:CLIPBOARD_HOOK 拦截复制兜底(原哈希类 .content-footer-link-syxdaP 随发版变动已失效,清空)。
			FromClipboard: true,
			LinkSelector:  ``,
			LinkRegex:     `https://www\.qianwen\.com/share/[^\s"'<>]+`,
			WaitMs:        1800,
		}),
		// 联网搜索信源(2026-06-26 真站校准):答复内外链,实测捕获腾讯新闻/央广网/21世纪经济等真实源 URL。
		CitationSelectors: mustJSON([]string{`[class*="markdown"] a[target="_blank"]`, `[class*="answer"] a[target="_blank"]`, `[class*="message"] a[target="_blank"]`}),
		HealthCheck:       mustJSON(hc),
		AskTimeoutSec:     240,
	}
}

func buildTencentYuanbaoRule() Rule {
	// 元宝当前未观察到 captcha,留通用关键词作前置兜底。
	captcha := CaptchaConfig{
		Selectors: []string{
			`iframe[src*="captcha"]`,
			`[class*="captcha"]`,
			`[id*="captcha"]`,
		},
		Keywords: []string{
			"请完成验证", "滑块验证", "安全检测",
			"Verify you are human",
		},
	}
	// 元宝流式完成检测:发送按钮 <a> 的状态切换。
	//   - 流式中:<a class="style__send-btn___RwTm5">(**无 id**)内含 svg
	//     <rect width="8.57143" height="8.57143"> 方形停止图标
	//   - 完成后:<a id="yuanbao-send-btn"> 重新出现,输入框空时附
	//     style__send-btn--disabled___XXX(class 含 "disabled")
	doneJS := `(function(){
		try {
			function effectiveVisible(el){
				if(!el || !el.isConnected)return false;
				var r=el.getBoundingClientRect(),left=Math.max(0,r.left),top=Math.max(0,r.top);
				var right=Math.min(window.innerWidth||document.documentElement.clientWidth,r.right);
				var bottom=Math.min(window.innerHeight||document.documentElement.clientHeight,r.bottom);
				if(r.width<=0||r.height<=0||right<=left||bottom<=top)return false;
				for(var n=el;n&&n.nodeType===1;n=n.parentElement){
					var cs=getComputedStyle(n),opacity=parseFloat(cs.opacity||'1');
					if(cs.display==='none'||cs.visibility==='hidden'||cs.visibility==='collapse'||opacity<=0.01||n.hidden||n.getAttribute('aria-hidden')==='true')return false;
					if(n!==el){
						var clips=/(hidden|clip|auto|scroll)/.test(String(cs.overflowX||''))+/(hidden|clip|auto|scroll)/.test(String(cs.overflowY||''));
						if(clips){var ar=n.getBoundingClientRect();left=Math.max(left,ar.left);top=Math.max(top,ar.top);right=Math.min(right,ar.right);bottom=Math.min(bottom,ar.bottom);if(right<=left||bottom<=top)return false;}
					}
				}
				return true;
			}
			var stops=document.querySelectorAll('a[class*="send-btn"] svg rect[width="8.57143"]');
			for(var i=0;i<stops.length;i++){if(effectiveVisible(stops[i]))return false;}
			var sendBtns=document.querySelectorAll('a#yuanbao-send-btn');
			for(var j=0;j<sendBtns.length;j++){
				if(effectiveVisible(sendBtns[j])&&String(sendBtns[j].className||'').indexOf('disabled')>=0)return true;
			}
			return false;
		} catch(e) { return false; }
	})()`
	// 元宝开了联网搜索:答案中途会有"模型二次检索/生成"的停顿,若无"生成中"门禁,content_stable
	// 兜底路径会在停顿≥StableForMs 处早停 → 抓到半截答案 → 品牌名在后半段则误判未提及、可见度偏低/0。
	// GeneratingJS 复用 doneJS 同一可靠信号的反向(发送键显示为方形「停止」图标即在流式中),只要还在
	// 生成就重置软计时器、压住兜底早停。HardStableForMs=30000 仅在停止信号已经解除后兜底；
	// RequireStableResponse 会禁止“停止键仍可见但正文静止”被硬兜底误判为完成。
	// 保守只取"停止按钮可见"这一已被 doneJS 验证的信号,不臆测未经真站验证的 loading 选择器(避免误判
	// 恒"生成中"导致每条 query 空耗满 240s)。
	yuanbaoGeneratingJS := `(function(){
		try {
			function effectiveVisible(el){
				if(!el || !el.isConnected)return false;
				var r=el.getBoundingClientRect(),left=Math.max(0,r.left),top=Math.max(0,r.top);
				var right=Math.min(window.innerWidth||document.documentElement.clientWidth,r.right);
				var bottom=Math.min(window.innerHeight||document.documentElement.clientHeight,r.bottom);
				if(r.width<=0||r.height<=0||right<=left||bottom<=top)return false;
				for(var n=el;n&&n.nodeType===1;n=n.parentElement){
					var cs=getComputedStyle(n),opacity=parseFloat(cs.opacity||'1');
					if(cs.display==='none'||cs.visibility==='hidden'||cs.visibility==='collapse'||opacity<=0.01||n.hidden||n.getAttribute('aria-hidden')==='true')return false;
					if(n!==el){
						var clips=/(hidden|clip|auto|scroll)/.test(String(cs.overflowX||''))+/(hidden|clip|auto|scroll)/.test(String(cs.overflowY||''));
						if(clips){var ar=n.getBoundingClientRect();left=Math.max(left,ar.left);top=Math.max(top,ar.top);right=Math.min(right,ar.right);bottom=Math.min(bottom,ar.bottom);if(right<=left||bottom<=top)return false;}
					}
				}
				return true;
			}
			var stops=document.querySelectorAll('a[class*="send-btn"] svg rect[width="8.57143"]');
			for(var i=0;i<stops.length;i++){
				if(effectiveVisible(stops[i]))return true;
			}
			return false;
		} catch(e) { return false; }
	})()`
	done := DoneDetection{
		Mode:        "both",
		StableForMs: 5000,
		IntervalMs:  1500,
		MinLength:   20,
		ExtraJS:     doneJS,
		// 元宝发送锚点曾连续出现 receive-events/覆盖层问题；Quill 自身明确提示
		// Shift+Enter 换行，因此用唯一一次可信 Enter 作为原生提交手势。
		SendStrategy:    "cdp_enter",
		GeneratingJS:    yuanbaoGeneratingJS,
		HardStableForMs: 30000,
		// 超时后即使 selector 偶然抓到局部段落也必须失败，禁止把碎片投影到总览。
		RequireStableResponse: true,
	}
	// 元宝:回复在内层滚动容器 .agent-chat__list__content-wrapper(可见 ~594px,scrollHeight 全文),
	// 页面本身不滚,sidebar 是 .yb-nav__content(独立)。同千问/豆包,用 tall_element 路径:
	// 撑高 viewport → 容器长到容纳全文 → captureViewport 裁到该容器(排除左侧 sidebar)。
	// 旧的 long_expand fullpage 截出来近空白(实测仅 ~6KB)。
	shot := ScreenshotConfig{
		Mode:         "tall_element",
		CropSelector: ".agent-chat__list__content-wrapper",
	}
	// 元宝 LoginPrepareSteps:
	//   1. 点右上 .yb-common-nav__ft 区域(显示"未登录"+头像)触发 login modal
	//   2. click_by_text 兜底:文本"未登录"/"登录"/"登入"
	loginPrep := []PrepareStep{
		{Action: "click", Selector: `.yb-common-nav__ft`},
		{Action: "wait_ms", Value: 600},
		{Action: "click_by_text", Texts: []string{"未登录", "登录", "登入"}},
		{Action: "wait_ms", Value: 1200},
	}
	// 元宝微信扫码:跨域 iframe(open.weixin.qq.com/connect/qrconnect),
	// 跟 DeepSeek 微信扫码同构 → iframe[src*=weixin] 主路径,
	// iframe_traverse / iframe_rect 兜底跨域不可访问场景。
	// SVGMinCircles=0:iframe 内是 img/canvas,不参与 svg_circles 判定。
	qrCapture := QRCaptureConfig{
		SizeMin:        100,
		SizeMax:        500,
		Strategies:     []string{"selector", "iframe_traverse", "iframe_rect", "canvas", "img_base64"},
		SVGMinCircles:  0,
		AncestorLookup: 6,
	}
	// 元宝游客页同样渲染 Quill 编辑器，不能拿 composer 当登录证据。
	// 新建对话可能是普通 div/span，由元宝专用的 has_nav_text 识别。
	loginCheck := LoginCheckConfig{AllOf: []LoginCheckRule{
		{Kind: "no_text", Texts: []string{"未登录"}, MinWidth: 1, MinHeight: 1},
		{Kind: "no_text", Texts: []string{"登录", "登入"}, MinWidth: 1, MinHeight: 1},
		{Kind: "has_nav_text", Texts: []string{"新建对话", "新对话"}, MinWidth: 1, MinHeight: 1},
	}}
	hc := HealthCheck{
		URL:             "https://yuanbao.tencent.com/",
		AllOf:           loginCheck.AllOf,
		SuccessSelector: `.yb-common-nav__ft__avatar img`,
	}
	// 先点"新对话"开全新会话(同豆包,避免上下文污染),再开"联网搜索"(在"工具"下拉里):
	// 先点"工具"展开 dropdown,再点"联网搜索"item。点失败只 warn 不致命(回退默认模型,
	// 不阻塞测评)。新对话文案待本地实测核实(可能是"新对话"或"+")。
	prepare := []PrepareStep{
		// 元宝"新建对话"是顶栏图标(.icon-yb-ic_newchat_20)非文字按钮,用 pointer 派发点它开新会话。
		{Action: "eval", Script: `(function(){try{var e=document.querySelector('.icon-yb-ic_newchat_20')||document.querySelector('[class*="icon-yb-ic_newchat"]');if(!e)return false;var c=e.closest('[class*="nav__trigger"],a,button')||e;var r=c.getBoundingClientRect();var o={bubbles:true,cancelable:true,view:window,clientX:r.left+r.width/2,clientY:r.top+r.height/2,button:0,pointerId:1,pointerType:'mouse',isPrimary:true};['pointerover','pointerdown','mousedown','pointerup','mouseup','click'].forEach(function(tp){try{c.dispatchEvent(new(tp.indexOf('pointer')===0?PointerEvent:MouseEvent)(tp,o));}catch(ev){}});return true;}catch(e){return false;}})()`},
		{Action: "wait_ms", Value: 800},
		{Action: "click_by_text", Texts: []string{"工具"}},
		{Action: "wait_ms", Value: 400},
		{Action: "click_by_text", Texts: []string{"联网搜索"}, EnsureActive: true},
		{Action: "wait_ms", Value: 400},
	}
	return Rule{
		PlatformCode: "tencent_yuanbao",
		PlatformName: "腾讯元宝",
		Enabled:      1,
		IsSystem:     1,
		// 元宝主页 = 登录入口,根路径会自动 redirect/创建 chat 会话
		HomeURL:  "https://yuanbao.tencent.com/",
		LoginURL: "https://yuanbao.tencent.com/",
		// Quill 富文本编辑器 .ql-editor;外层 .chat-input-editor / #search-bar
		// 是稳定的语义化 wrapper,加上属性 data-placeholder*="shift+enter" 最准。
		InputSelectors: mustJSON([]string{
			`.chat-input-editor .ql-editor[contenteditable="true"]:not([hidden]):not([aria-hidden="true"])` + composerScopeExclusions,
			`#searchbar-editor .ql-editor[contenteditable="true"]:not([hidden]):not([aria-hidden="true"])` + composerScopeExclusions,
			`#search-bar .ql-editor[contenteditable="true"]:not([hidden]):not([aria-hidden="true"])` + composerScopeExclusions,
		}),
		// 可发送态 = #yuanbao-send-btn + 明确发送名称 + 无 disabled 状态，兼容 a/div 两种壳。
		// 流式态停止键无稳定 id，绝不能作为发送候选；空闲禁用控件也不兜底命中。
		// 当前发送策略走可信 Enter，这组选择器仍保留给按钮状态诊断。
		SendSelectors: mustJSON([]string{
			`#yuanbao-send-btn[aria-label="发送"]:not([class*="disabled"]):not([aria-disabled="true"]):not([hidden]):not([aria-hidden="true"])`,
		}),
		// 只取元宝校准过的答案 Markdown 根，避免 AI turn 外层混入检索/思考状态。
		ResponseSelectors: mustJSON([]string{
			`.hyc-common-markdown`,
		}),
		// 老 fallback 只保留账号头像；主路径走上面的负向文本+导航文案 DSL。
		LoggedInSelectors: mustJSON([]string{
			`.yb-common-nav__ft__avatar img`,
		}),
		LoginPrepareSteps: mustJSON(loginPrep),
		LoginCheck:        mustJSON(loginCheck),
		QRCapture:         mustJSON(qrCapture),
		// iframe[src*="weixin"] 必须靠前 —— 主 frame 命中 iframe 元素,
		// el.Screenshot() 截 iframe 可视区域即可拿完整 QR 视觉。
		// 后续 canvas/img 是改版 fallback。
		QRCodeSelectors: mustJSON([]string{
			`.hyc-wechat-login iframe[src*="open.weixin.qq.com"]`,
			`.hyc-wechat-login iframe[src*="qrconnect"]`,
			`iframe[src*="weixin"]`,
			`iframe[src*="qrconnect"]`,
			`.hyc-login-v2 iframe`,
			`.hyc-login__content iframe`,
			`iframe[src*="login"]`,
			`canvas[class*="qrcode"]`,
			`img[src*="qrcode"]`,
		}),
		CaptchaConfig:    mustJSON(captcha),
		PrepareSteps:     mustJSON(prepare),
		DoneDetection:    mustJSON(done),
		ScreenshotConfig: mustJSON(shot),
		// 元宝分享:分享图标(.icon-yb-ic_share_2504)在每条消息的 hover 工具栏里,需先真鼠标
		// hover 最新回复让工具栏挂载,再用真实 CDP 点击分享图标(触发 pointer 事件)进入分享模式
		// → 全选(默认已勾,幂等)→ 复制链接(用 pointer 序列点击)。链接(yb.tencent.com/s/...)
		// 进剪贴板,焦点模拟后由 readText 读回(剪贴板内容是"问题"+标题+URL 多行,正则提取 URL)。
		ShareConfig: mustJSON(ShareConfig{
			Enabled: true,
			Steps: []PrepareStep{
				{Action: "hover", Selector: `.hyc-common-markdown`},
				{Action: "wait_ms", Value: 700},
				// 用合成 pointer 派发点分享图标(不用 click action 的 rod 真实点击 —— 它会移动真鼠标
				// 离开消息导致 hover 工具栏瞬间消失,点空)。pointer 序列触发元宝 onPointerDown。
				{Action: "eval", Script: `(function(){try{var e=document.querySelector('.icon-yb-ic_share_2504');if(!e)return false;var c=e.closest('[class*="Toolbar_icon"]')||e.closest('div')||e;var r=c.getBoundingClientRect();var o={bubbles:true,cancelable:true,view:window,clientX:r.left+r.width/2,clientY:r.top+r.height/2,button:0,pointerId:1,pointerType:'mouse',isPrimary:true};['pointerover','pointerdown','mousedown','pointerup','mouseup'].forEach(function(tp){try{c.dispatchEvent(new(tp.indexOf('pointer')===0?PointerEvent:MouseEvent)(tp,o));}catch(ev){}});try{c.click();}catch(ev){}return true;}catch(e){return false;}})()`},
				{Action: "wait_ms", Value: 1000},
				{Action: "click_by_text", Texts: []string{"全选"}, EnsureActive: true}, // 默认已勾,幂等保证勿取消
				{Action: "wait_ms", Value: 400},
				// 元宝"复制链接"的复制处理器绑在 __logo 子元素上(事件只向上冒泡,派发在父 item 不触发),
				// 故用 eval 精确在 __logo 上派发 pointer 序列。link 进剪贴板,readText 读回。
				{Action: "eval", Script: `(function(){try{var items=document.querySelectorAll('.agent-chat__share-bar__item');for(var i=0;i<items.length;i++){if((items[i].innerText||'').replace(/\s+/g,'').indexOf('复制链接')>=0){var tg=items[i].querySelector('.agent-chat__share-bar__item__logo')||items[i];var r=tg.getBoundingClientRect();var o={bubbles:true,cancelable:true,view:window,clientX:r.left+r.width/2,clientY:r.top+r.height/2,button:0,pointerId:1,pointerType:'mouse',isPrimary:true};['pointerover','pointerdown','mousedown','pointerup','mouseup'].forEach(function(tp){try{tg.dispatchEvent(new(tp.indexOf('pointer')===0?PointerEvent:MouseEvent)(tp,o));}catch(ev){}});try{tg.click();}catch(ev){}return true;}}return false;}catch(e){return false;}})()`},
			},
			FromClipboard: true,
			// 专属正则:只认元宝分享短链 yb.tencent.com/s/{id},带 /s/ 路径约束,防误抓答案里的 yb.tencent.com/about 等。
			LinkRegex: `https?://yb\.tencent\.com/s/[^\s"'<>]+`,
			WaitMs:    1800,
		}),
		// 联网搜索信源(网络层抽取,真站攻克 2026-06-26):元宝信源真实 URL 不在 DOM(ref-list 只渲染源名/图标),
		// 但走对话流 SSE:data:{"type":"searchGuid","docs":[{url,title,...}]}。citation_api 抓该流解析 docs 出信源。
		// 实测捕获 10 条真实信源(易车/同花顺/证券时报/懂车帝/网易等,带完整文章标题)。联网搜索由上方 PrepareSteps「工具→联网搜索」开启。
		CitationAPI: mustJSON(CitationAPIConfig{
			URLPattern: "/api/chat/",
			Format:     "sse",
			TypePath:   "type",
			TypeValue:  "searchGuid",
			DocsPath:   "docs",
			URLField:   "url",
			TitleField: "title",
		}),
		HealthCheck:   mustJSON(hc),
		AskTimeoutSec: 240,
	}
}

// buildKimiRule Kimi(Moonshot,kimi.moonshot.cn→302→kimi.com)。selector/新建对话/分享流程均已本地
// shotdbg 实测定稿:输入 .chat-input-editor、发送 [class*=send-button]、回复 .markdown、新建对话「新建会话」;
// 分享走顶栏分享图标→底部栏"复制链接"→剪贴板,链接格式 www.kimi.com/share/{id}(故 LinkRegex 用 kimi.com)。
func buildKimiRule() Rule {
	kimiComposerSelectors := []string{
		`.chat-input-editor[contenteditable="true"]:not([hidden]):not([aria-hidden="true"])` + composerScopeExclusions,
	}
	// ⚠ InputClearsOnSend 显式置 false:Kimi 的 contenteditable 发送后【不清空】,prober 据此首次派发即停手
	// (见 prober.inputClearsForDone / trySendWithFallback)。与 Mode 解耦,日后即便改 Mode(如补 doneJS 改
	// both)也不会回归到「重复发送/误点停止键」的 bug。
	// 完成检测双保险(均经 cmd/shotdbg 实测复现验证 2026-06-06):
	//  1) GeneratingJS:Kimi 生成中发送键容器带 .stop 类(停止图标 path M331.946667...),答完该类移除变回发送箭头
	//     (path M705.536...)。`.send-button-container.stop` 可见即「仍在生成」——实测联网搜索期+答案流式全程 true、
	//     答完瞬间 false,零误报。这是最可靠主信号,覆盖『联网搜索期』与『答案中途停顿』所有平台期。
	//  2) StableSelectors:把内容稳定长度探针收窄到纯答案 .markdown。实测搜索期搜索卡片「搜索网页\n…」在
	//     .chat-content-item 里 len 平台期(66 字静止 4.5s+),而 .markdown 仍为 0 不达 MinLength → 双重防早停。
	// 正文抽取仍用完整 ResponseSelectors(ExtractCleanText 优先级首命中 .markdown=纯答案 1048 字,排除 .chat-content-item 的搜索卡片)。
	kimiGeneratingJS := `(function(){
		try {
			var el = document.querySelector('.send-button-container.stop, [class*="send-button"][class*="stop"]');
			if (!el) return false;
			var r = el.getBoundingClientRect();
			return r.width > 0 && r.height > 0;
		} catch(e) { return false; }
	})()`
	done := DoneDetection{Mode: "content_stable", StableForMs: 4500, IntervalMs: 1200, MinLength: 20, InputClearsOnSend: boolPtr(false),
		StableSelectors: []string{
			`.chat-content-item-assistant .segment-content-box > .markdown-container > .markdown`,
			`.chat-content-item-assistant .markdown-container`,
			`[data-message-role="assistant"] [data-testid="message-content"]`,
			`.chat-content-item-assistant .markdown`,
		},
		GeneratingJS:    kimiGeneratingJS,
		HardStableForMs: 45000}
	loginCheck := LoginCheckConfig{
		AllOf: []LoginCheckRule{
			{Kind: "no_text", Texts: []string{"登录", "登入"}, MinWidth: 1, MinHeight: 1},
			{Kind: "has_visible", Selectors: kimiComposerSelectors, MinWidth: 100, MinHeight: 10},
		},
	}
	hc := HealthCheck{URL: "https://www.kimi.com/", AllOf: loginCheck.AllOf, SuccessSelector: kimiComposerSelectors[0]}
	return Rule{
		PlatformCode: "kimi",
		PlatformName: "Kimi",
		Enabled:      1,
		IsSystem:     1,
		HomeURL:      "https://www.kimi.com/",
		LoginURL:     "https://www.kimi.com/",
		// 输入框与发送键都限定到当前 composer 状态；答复限定到 assistant turn，
		// 不再让历史/思考 Markdown 或整个 chat-content-item 参与正文抽取。
		InputSelectors: mustJSON(kimiComposerSelectors),
		SendSelectors:  mustJSON([]string{`.send-button-container:not(.stop):not(.disabled):not(.loading):not([hidden]):not([aria-hidden="true"])`}),
		ResponseSelectors: mustJSON([]string{
			`.chat-content-item-assistant .segment-content-box > .markdown-container > .markdown`,
			`.chat-content-item-assistant .markdown-container`,
			`.chat-content-item-assistant .segment-content-box`,
			`[data-message-role="assistant"] [data-testid="message-content"]`,
			`.chat-content-item-assistant .markdown`,
		}),
		LoggedInSelectors: mustJSON(kimiComposerSelectors),
		LoginPrepareSteps: mustJSON([]PrepareStep{{Action: "click_by_text", Texts: []string{"登录", "登入"}}, {Action: "wait_ms", Value: 1200}}),
		LoginCheck:        mustJSON(loginCheck),
		QRCapture:         mustJSON(QRCaptureConfig{SizeMin: 100, SizeMax: 420, AncestorLookup: 6, Strategies: []string{"selector", "text_anchor", "canvas", "svg_circles", "img_base64", "iframe_traverse", "iframe_rect"}}),
		QRCodeSelectors:   mustJSON([]string{`div[class*="qrcode"] svg`, `div[class*="qrcode"]`, `canvas[class*="qrcode"]`, `img[src*="qrcode"]`, `iframe[src*="weixin"]`}),
		CaptchaConfig: mustJSON(CaptchaConfig{
			Selectors: []string{`iframe[src*="captcha"]`, `[class*="captcha"]`},
			Keywords:  []string{"请完成验证", "滑块验证", "安全检测", "Verify you are human"},
		}),
		PrepareSteps:     mustJSON([]PrepareStep{{Action: "click_by_text", Texts: []string{"新建会话", "新对话", "新建对话"}}, {Action: "wait_ms", Value: 900}}),
		DoneDetection:    mustJSON(done),
		ScreenshotConfig: mustJSON(ScreenshotConfig{Mode: "fullpage"}),
		// Kimi 分享:点顶栏分享图标(svg name="Share_a",path d 起始 "M386.218667")→ 弹底部分享栏
		// → 点"复制链接"(无需全选),链接进剪贴板,焦点模拟后 readText/钩子读回。
		ShareConfig: mustJSON(ShareConfig{
			Enabled: true,
			Steps: []PrepareStep{
				{Action: "eval", Script: `(function(){try{var e=document.querySelector('svg[name="Share_a"]');if(!e){var ps=document.querySelectorAll('svg path');for(var i=0;i<ps.length;i++){if((ps[i].getAttribute('d')||'').indexOf('M386.218667')===0){e=ps[i];break;}}}if(!e)return false;var c=e.closest('.chat-header-actions .icon')||e.closest('.icon,[class*="action"],button,[role="button"]')||e.parentElement;c.click();return true;}catch(e){return false;}})()`},
				{Action: "wait_ms", Value: 1200},
				{Action: "click_by_text", Texts: []string{"复制链接"}},
			},
			FromClipboard: true,
			// 专属正则:只认 kimi.com/share/ 分享链接,防剪贴板读空时 scanShareURLInDOM 误抓答案正文里的外链。
			LinkRegex: `https?://[^\s"'<>]*kimi\.com/share/[^\s"'<>]+`,
			WaitMs:    1800,
		}),
		// 联网搜索信源(2026-06-26 真站校准):Kimi 把信源做成答复内外链(.markdown/.chat-content-item 里
		// <a target=_blank>),实测捕获新浪财经/汽车之家/新华网/易车/marklines 等真实源 URL。
		CitationSelectors: mustJSON([]string{`[class*="markdown"] a[target="_blank"]`, `.chat-content-item a[target="_blank"]`}),
		HealthCheck:       mustJSON(hc),
		AskTimeoutSec:     240,
	}
}

// buildWenxinRule 文心一言。旧入口 chat.baidu.com 当前重定向到 canonical
// wenxin.baidu.com；规则直接访问 canonical，并沿用已校准的登录/输入发送侧选择器:
//   - 输入框 textarea#chat-textarea.ci-textarea
//   - 模型选择器 div.model-network-select.ci-model-button(默认 DS-V4 Pro)→ PrepareSteps 切到「文心 5.1」
//   - 登录入口右上「登录」文本按钮(LoginPrepareSteps 点开登录弹窗)
//
// 回复侧已用 metric_devtest 真站校准(2026-06-26):发送键 #ci-submit-button-ai(原 [class*=submit]
//
//	匹配错元素致发送未生效);答案在 .cosd-markdown-content,打字态修饰类 -typingall 在=仍在生成→门禁;分享暂关。
func buildWenxinRule() Rule {
	wenxinComposerSelectors := []string{
		`textarea#chat-textarea:not([disabled]):not([readonly]):not([hidden]):not([aria-hidden="true"])` + composerScopeExclusions,
		`textarea.ci-textarea:not([disabled]):not([readonly]):not([hidden]):not([aria-hidden="true"])` + composerScopeExclusions,
		`textarea[class*="ci-textarea"]:not([disabled]):not([readonly]):not([hidden]):not([aria-hidden="true"])` + composerScopeExclusions,
	}
	done := DoneDetection{
		Mode: "both", StableForMs: 4000, IntervalMs: 1000, MinLength: 20,
		InputClearsOnSend: boolPtr(true), HardStableForMs: 60000,
		StableSelectors: []string{`.cosd-markdown-content`},
		// 打字态修饰类 -typingall 在 = 仍在生成,绝不早停(根治抓到「相关追问」推荐的早停)。
		GeneratingJS: `(function(){try{return !!document.querySelector(".cosd-markdown-content-typingall");}catch(e){return false;}})()`,
	}
	loginCheck := LoginCheckConfig{
		AllOf: []LoginCheckRule{
			{Kind: "no_text", Texts: []string{"登录", "登入"}, MinWidth: 1, MinHeight: 1},
			{Kind: "has_visible", Selectors: wenxinComposerSelectors, MinWidth: 100, MinHeight: 10},
		},
	}
	hc := HealthCheck{URL: "https://wenxin.baidu.com/", AllOf: loginCheck.AllOf, SuccessSelector: wenxinComposerSelectors[0]}
	return Rule{
		PlatformCode:   "wenxin",
		PlatformName:   "文心一言",
		Enabled:        1,
		IsSystem:       1,
		HomeURL:        "https://wenxin.baidu.com/",
		LoginURL:       "https://wenxin.baidu.com/",
		InputSelectors: mustJSON(wenxinComposerSelectors),
		SendSelectors: mustJSON([]string{
			`#ci-submit-button-ai:not([disabled]):not([aria-disabled="true"]):not([hidden]):not([aria-hidden="true"])`,
			`.ci-submit-button-ai-active:not([disabled]):not([aria-disabled="true"]):not([hidden]):not([aria-hidden="true"])`,
		}),
		ResponseSelectors: mustJSON([]string{`.cosd-markdown-content`, `.cosd-markdown`, `.cs-answer-container`}),
		LoggedInSelectors: mustJSON(wenxinComposerSelectors),
		LoginPrepareSteps: mustJSON([]PrepareStep{{Action: "click_by_text", Texts: []string{"登录", "登入"}}, {Action: "wait_ms", Value: 1200}}),
		LoginCheck:        mustJSON(loginCheck),
		QRCapture:         mustJSON(QRCaptureConfig{SizeMin: 100, SizeMax: 420, AncestorLookup: 6, Strategies: []string{"selector", "text_anchor", "canvas", "svg_circles", "img_base64", "iframe_traverse", "iframe_rect"}}),
		QRCodeSelectors:   mustJSON([]string{`div[class*="qrcode"] img`, `div[class*="qrcode"] canvas`, `canvas[class*="qrcode"]`, `img[src*="qrcode"]`, `iframe[src*="passport.baidu"]`}),
		CaptchaConfig: mustJSON(CaptchaConfig{
			Selectors: []string{`iframe[src*="captcha"]`, `[class*="captcha"]`, `#passport-login-pop`},
			Keywords:  []string{"请完成验证", "滑块验证", "安全检测", "Verify you are human"},
		}),
		// 提问前:① 新建对话隔离 ② 把模型从默认 DS-V4 Pro 切到「文心5.1」(用户指定)。
		// 真站校准(2026-06-26):模型开关旧 div.model-network-select.ci-model-button 失效 → .model-select-toggle;
		// 选项文本数据里是「文心5.1」(无空格)。验证答案已从 DeepSeek 切到「百度自研大语言模型」。
		PrepareSteps: mustJSON([]PrepareStep{
			{Action: "click_by_text", Texts: []string{"开启新对话", "新对话", "新建对话"}},
			{Action: "wait_ms", Value: 800},
			{Action: "click", Selector: `.model-select-toggle`},
			{Action: "wait_ms", Value: 700},
			{Action: "click_by_text", Texts: []string{"文心5.1", "文心 5.1"}},
			{Action: "wait_ms", Value: 1000},
		}),
		DoneDetection:    mustJSON(done),
		ScreenshotConfig: mustJSON(ScreenshotConfig{Mode: "fullpage"}),
		// 分享已真站校准(2026-06-26):点 .cos-icon-share1 图标 → 分享面板(全选默认勾)→「复制链接」→
		// 链接(mr.baidu.com/r/... 短链)进剪贴板由钩子抓回。实测「复制链接成功」toast + 链接命中。
		ShareConfig: mustJSON(ShareConfig{
			Enabled: true,
			Steps: []PrepareStep{
				{Action: "click", Selector: `.cos-icon-share1`},
				{Action: "wait_ms", Value: 1800},
				{Action: "click_by_text", Texts: []string{"复制链接", "复制", "生成链接", "公开分享"}},
				{Action: "wait_ms", Value: 1200},
			},
			FromClipboard: true,
			LinkRegex:     `https://[^\s"'<>]*(baidu|wenxin)[^\s"'<>]*`,
			WaitMs:        1800,
		}),
		// 联网搜索信源(2026-06-26 真站校准):答复内外链,实测捕获爱企查/汽车之家等真实源 URL。
		CitationSelectors: mustJSON([]string{`[class*="markdown"] a[target="_blank"]`, `[class*="answer"] a[target="_blank"]`, `[class*="message"] a[target="_blank"]`}),
		HealthCheck:       mustJSON(hc),
		AskTimeoutSec:     240,
	}
}

// buildZhipuRule Z.ai(chat.z.ai,智谱 GLM)。登录侧 + 输入/发送侧已实测 DOM 校准:
//   - 输入框 textarea#chat-input;发送 button#send-message-button[type=submit]
//   - 登录入口右上「登录」(LoginPrepareSteps 点开登录弹窗:微信扫码 / 手机号)
//   - 访客可见聊天框 → 登录态靠 login_check 的 no_text(无可见「登录」)+ has_visible(聊天框)
//
// 回复侧已用 metric_devtest 真站校准(2026-06-26):深度思考模式下答案在 .chat-assistant 容器,
// 生成期间存在停止键(aria-label=停止)→ 用它做生成门禁,根治抓到「正在思考」占位的早停;分享暂关。
func buildZhipuRule() Rule {
	zhipuComposerSelectors := []string{
		`div[contenteditable="true"][role="textbox"][aria-label*="有什么我能帮您的"]:not([hidden]):not([aria-hidden="true"])` + composerScopeExclusions,
		`div[contenteditable="true"][role="textbox"][data-placeholder*="有什么我能帮您的"]:not([hidden]):not([aria-hidden="true"])` + composerScopeExclusions,
		`div[contenteditable="true"][role="textbox"]:has([data-placeholder*="有什么我能帮您的"]):not([hidden]):not([aria-hidden="true"])` + composerScopeExclusions,
		`textarea#chat-input:not([disabled]):not([readonly]):not([hidden]):not([aria-hidden="true"])` + composerScopeExclusions,
	}
	done := DoneDetection{
		Mode: "both", StableForMs: 4000, IntervalMs: 1000, MinLength: 20, HardStableForMs: 60000,
		StableSelectors: []string{`.chat-assistant`},
		// 停止键在 = 仍在思考/生成,绝不早停(generating 门禁);写错恒真由 HardStableForMs 兜底。
		GeneratingJS: `(function(){try{return !!document.querySelector('[aria-label="停止"]');}catch(e){return false;}})()`,
	}
	loginCheck := LoginCheckConfig{
		AllOf: []LoginCheckRule{
			{Kind: "no_text", Texts: []string{"登录", "登入"}, MinWidth: 1, MinHeight: 1},
			{Kind: "has_visible", Selectors: zhipuComposerSelectors, MinWidth: 100, MinHeight: 10},
		},
	}
	hc := HealthCheck{URL: "https://chat.z.ai/", AllOf: loginCheck.AllOf, SuccessSelector: zhipuComposerSelectors[0]}
	return Rule{
		PlatformCode:      "z_ai",
		PlatformName:      "Z.ai",
		Enabled:           1,
		IsSystem:          1,
		HomeURL:           "https://chat.z.ai/",
		LoginURL:          "https://chat.z.ai/",
		InputSelectors:    mustJSON(zhipuComposerSelectors),
		SendSelectors:     mustJSON([]string{`button#send-message-button[type="submit"]:not([disabled]):not([aria-disabled="true"]):not([hidden]):not([aria-hidden="true"])`}),
		ResponseSelectors: mustJSON([]string{`.chat-assistant`, `[class*="chat-assistant"]`, `[data-message-role="assistant"]`}),
		LoggedInSelectors: mustJSON(zhipuComposerSelectors),
		LoginPrepareSteps: mustJSON([]PrepareStep{{Action: "click_by_text", Texts: []string{"登录", "登入"}}, {Action: "wait_ms", Value: 1200}}),
		LoginCheck:        mustJSON(loginCheck),
		QRCapture:         mustJSON(QRCaptureConfig{SizeMin: 100, SizeMax: 420, AncestorLookup: 6, Strategies: []string{"selector", "text_anchor", "canvas", "svg_circles", "img_base64", "iframe_traverse", "iframe_rect"}}),
		QRCodeSelectors:   mustJSON([]string{`div[class*="qrcode"] svg`, `div[class*="qrcode"]`, `canvas[class*="qrcode"]`, `img[src*="qrcode"]`}),
		CaptchaConfig: mustJSON(CaptchaConfig{
			Selectors: []string{`iframe[src*="captcha"]`, `[class*="captcha"]`},
			Keywords:  []string{"请完成验证", "滑块验证", "安全检测", "Verify you are human"},
		}),
		PrepareSteps: mustJSON([]PrepareStep{
			{Action: "click_by_text", Texts: []string{"新对话", "新建对话", "开启新对话", "New Chat"}},
			{Action: "wait_ms", Value: 800},
		}),
		DoneDetection:    mustJSON(done),
		ScreenshotConfig: mustJSON(ScreenshotConfig{Mode: "fullpage"}),
		// 分享已真站校准(2026-06-26):点顶栏「分享」按钮(top<120px 排歧义)→「分享对话」弹窗 →
		// 「将网址复制到剪切板」(创建链接+复制一步到位)→ 链接 https://chat.z.ai/s/<uuid> 进剪贴板由钩子抓回。
		ShareConfig: mustJSON(ShareConfig{
			Enabled: true,
			Steps: []PrepareStep{
				{Action: "eval", Script: `(function(){try{var bs=document.querySelectorAll('button');for(var i=0;i<bs.length;i++){var t=(bs[i].innerText||bs[i].textContent||'').replace(/\s+/g,'');if(t.indexOf('分享')>=0){var r=bs[i].getBoundingClientRect();if(r.width>0&&r.height>0&&r.top<120){bs[i].click();return true;}}}return false;}catch(e){return false;}})()`},
				{Action: "wait_ms", Value: 1800},
				{Action: "click_by_text", Texts: []string{"将网址复制到剪切板", "复制到剪切板", "复制到剪贴板", "复制网址", "复制链接"}},
				{Action: "wait_ms", Value: 1500},
			},
			FromClipboard: true,
			LinkRegex:     `https://chat\.z\.ai/[^\s"'<>]+`,
			WaitMs:        2500,
		}),
		// 联网搜索信源(2026-06-26 真站校准):z_ai 源链是 <a rel="nofollow">(无 target=_blank),
		// 实测捕获乘联会/汽车之家/第一财经等真实源 URL。
		CitationSelectors: mustJSON([]string{`.chat-assistant a[rel~="nofollow"]`, `a[rel~="nofollow"]`}),
		// 账号显示名(2026-06-26 真站校准):z_ai 用户名在左下角用户区(Tailwind 无语义类),通用启发式扫不到;
		// 这段取左下角最底部、无点/英文产品名(排除 Audio.z.ai/AutoClaw 等)的短文本 = 用户名(实测「七海」)。
		AccountNameJS: `(function(){var vh=innerHeight,best="",by=0;document.querySelectorAll("div,span").forEach(function(e){if(e.children.length>0)return;var t=(e.innerText||"").trim();if(!t||t.length>16||/[.@]|API|登录|设置|会员/i.test(t))return;var r=e.getBoundingClientRect();if(r.left<240&&r.top>vh-160&&r.top>by){by=r.top;best=t;}});return best;})()`,
		HealthCheck:   mustJSON(hc),
		AskTimeoutSec: 240,
	}
}

// buildNanoAIRule 纳米AI(bot.n.cn,360)。登录侧 + 输入/发送侧已实测 DOM 校准。
//
// 命门(2026-06-26 真站攻克):纳米AI 的 agentchat 在**发送时的客户端导航**下,React 在无头浏览器
// 不挂载到 #nworld-app-container(页面全白、0 DOM 文本、空白截图),但答案完整走流式 API
// POST /api/nami_ai/chat(SSE)。解法 = AnswerAPI:① 抓该 API 流解析答案(message.type=toolStatus 的
// content;末尾带全文,取最长);② render_via_reload 重载会话 URL 让 DOM 渲染(直接加载就挂载,实测
// container_html_len 41233)→ 截图/分享/DOM 抽取随之可用。分享仍待 reload 后真站校准(暂关)。
func buildNanoAIRule() Rule {
	done := DoneDetection{Mode: "content_stable", StableForMs: 4000, IntervalMs: 1000, MinLength: 20,
		InputClearsOnSend: boolPtr(false), HardStableForMs: 60000, RequireStableResponse: true,
		StableSelectors: []string{`#message-panel .markdown-container`}}
	// 访客页也渲染输入框和发送键，不能把 composer 当登录证据。当前已登录壳层
	// 独有右上账号头像下拉，登录与健康检查统一只接受该正向证据。
	loginCheck := LoginCheckConfig{AllOf: []LoginCheckRule{
		{Kind: "no_text", Texts: []string{"登录", "登入"}, MinWidth: 1, MinHeight: 1},
		{Kind: "has_visible", Selectors: []string{`.header_setting img.ant-dropdown-trigger`}, MinWidth: 20, MinHeight: 20},
	}}
	hc := HealthCheck{
		URL:             "https://bot.n.cn/",
		AllOf:           loginCheck.AllOf,
		SuccessSelector: `.header_setting img.ant-dropdown-trigger`,
	}
	return Rule{
		PlatformCode: "nano_ai",
		PlatformName: "纳米AI",
		Enabled:      1,
		IsSystem:     1,
		HomeURL:      "https://bot.n.cn/",
		LoginURL:     "https://bot.n.cn/",
		InputSelectors: mustJSON([]string{
			`.prompt-helper-input[contenteditable="true"]:not([hidden]):not([aria-hidden="true"])` + composerScopeExclusions,
			`.prompt-helper-input[contenteditable="plaintext-only"]:not([hidden]):not([aria-hidden="true"])` + composerScopeExclusions,
			`div.prompt-helper-input[role="textbox"]:not([hidden]):not([aria-hidden="true"])` + composerScopeExclusions,
		}),
		SendSelectors: mustJSON([]string{`button.send-btn:not([disabled]):not([aria-disabled="true"]):not([hidden]):not([aria-hidden="true"])`}),
		// reload 后答案在 #message-panel 下的 markdown-container；左侧历史栏也使用
		// infinite-scroll-component，绝不能再拿它作为答案容器。
		ResponseSelectors: mustJSON([]string{`#message-panel .markdown-container`}),
		LoggedInSelectors: mustJSON([]string{`.header_setting img.ant-dropdown-trigger`}),
		// ⚠ 登录入口实测:页面有两处「登录」文本——侧边栏「登录以同步历史任务」(不开弹窗)与右上角
		// .header_setting(点开登录弹窗)。click_by_text 会误点侧边栏首个,故用精确 selector 点右上入口。
		LoginPrepareSteps: mustJSON([]PrepareStep{
			{Action: "click", Selector: `.header_setting`},
			{Action: "wait_ms", Value: 1200},
			{Action: "click_by_text", Texts: []string{"登录", "登入"}},
			{Action: "wait_ms", Value: 800},
		}),
		LoginCheck:      mustJSON(loginCheck),
		QRCapture:       mustJSON(QRCaptureConfig{SizeMin: 100, SizeMax: 420, AncestorLookup: 6, Strategies: []string{"selector", "text_anchor", "canvas", "svg_circles", "img_base64", "iframe_traverse", "iframe_rect"}}),
		QRCodeSelectors: mustJSON([]string{`div[class*="qrcode"] img`, `div[class*="qrcode"] canvas`, `canvas[class*="qrcode"]`, `img[src*="qrcode"]`}),
		CaptchaConfig: mustJSON(CaptchaConfig{
			Selectors: []string{`iframe[src*="captcha"]`, `[class*="captcha"]`},
			Keywords:  []string{"请完成验证", "滑块验证", "安全检测", "Verify you are human"},
		}),
		PrepareSteps:     mustJSON([]PrepareStep{{Action: "click_by_text", Texts: []string{"新建任务", "新对话", "新建对话"}}, {Action: "wait_ms", Value: 800}}),
		DoneDetection:    mustJSON(done),
		ScreenshotConfig: mustJSON(ScreenshotConfig{Mode: "fullpage"}),
		// 网络层答案抽取(真站攻克 2026-06-26):答案走 SSE,message.type=toolStatus 的 content 增量,
		// 末尾带一条全文 → 取最长即完整答案;render_via_reload 重载会话 URL 让 DOM 渲染供截图/分享。
		AnswerAPI: mustJSON(AnswerAPIConfig{
			URLPattern:      "nami_ai/chat",
			Format:          "sse",
			TextPath:        "message.content",
			TypePath:        "message.type",
			TypeValue:       "toolStatus",
			PreferLongest:   true,
			RenderViaReload: true,
		}),
		// 分享已真站校准(2026-06-26,reload 渲染 DOM 后可用):点 .js-action-share 分享按钮 → 弹窗
		// 「复制」→ 链接 https://bot.n.cn/share/mcp?id=... 进剪贴板由钩子抓回。
		ShareConfig: mustJSON(ShareConfig{
			Enabled: true,
			Steps: []PrepareStep{
				{Action: "click", Selector: `.js-action-share`},
				{Action: "wait_ms", Value: 2000},
				{Action: "click_by_text", Texts: []string{"复制链接", "复制", "复制分享链接", "生成链接", "复制链接地址"}},
				{Action: "wait_ms", Value: 1500},
			},
			FromClipboard: true,
			LinkRegex:     `https://[^\s"'<>]*(n\.cn|nami)[^\s"'<>]*`,
			WaitMs:        2500,
		}),
		// 联网搜索信源(2026-06-26 真站校准):reload 渲染后答复内外链,实测捕获新浪/有驾/易车等真实源 URL。
		CitationSelectors: mustJSON([]string{`[class*="markdown"] a[target="_blank"]`, `[class*="answer"] a[target="_blank"]`, `[class*="message"] a[target="_blank"]`}),
		// 账号显示名(真站攻克):昵称在 profile API → 被动捕获 /api/user/info 取 data.username(360 用户名)。
		AccountNameAPI: mustJSON(AccountNameAPIConfig{URLPattern: "/api/user/info", NamePath: "data.username"}),
		HealthCheck:    mustJSON(hc),
		AskTimeoutSec:  240,
	}
}

// strJoin 用 \n 拼若干 css 行(避免反引号字符串拼接的可读性问题)。
func strJoin(lines ...string) string {
	out := ""
	for i, l := range lines {
		if i > 0 {
			out += "\n"
		}
		out += l
	}
	return out
}

// boolPtr 取 bool 字面量地址,供 DoneDetection.InputClearsOnSend 等可选(*bool)字段在 seed 里显式标注。
func boolPtr(b bool) *bool { return &b }

// mustJSON marshal 兜底:本文件内 seed 都是稳定结构,不应失败。
func mustJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		// seed 数据 marshal 出错 = 程序 bug,直接 panic 是合理的
		panic("rule/seed: marshal failed: " + err.Error())
	}
	return b
}
