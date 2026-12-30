package knowledge

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"time"

	"golang.org/x/net/html"
)

// weburl.go 网页 URL 导入知识库:抓 HTML → 提取正文 → 交 Service.Create(无需新依赖,用 x/net/html)。
//
// 安全(SSRF 防护,客户可填任意 URL):仅 http/https;DNS 解析后的目标 IP 必须是公网(拒绝
// 回环 / 私网 / 链路本地 / 云元数据 169.254.169.254 等),用 Dialer.Control 在「连接前」校验 IP,
// 同时挡住 DNS rebinding;响应大小封顶、超时、不跟随到内网的重定向(每跳都过同一 Dialer)。
//
// 仅静态 HTML(纯 HTTP)。SPA / 微信公众号文章等 JS 动态渲染页抓不到正文 —— 那类走 pybrowser 渲染抓取
// (未配置时此函数返回的正文会偏空,UI 会提示改用渲染模式 / 手动录入)。

// ValidatePublicURL 解析 URL 主机名并确认其全部解析 IP 都是公网(SSRF 预检)。
//
// 用途:浏览器「渲染回落」前的把关 —— pybrowser 渲染走 Chromium,**没有** Go HTTP 的 Dialer.Control
// 防护,必须在 Go 侧先挡掉内网 / 云元数据目标,否则形成 SSRF。返回 nil=可放行。
// (注:渲染端仍存在理论上的 DNS rebinding 残余风险,因 Chromium 连接时会重新解析;此预检挡住常见内网目标。)
func ValidatePublicURL(ctx context.Context, rawURL string) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return errors.New("请填写合法的 http(s) 网址")
	}
	host := u.Hostname()
	if ip := net.ParseIP(host); ip != nil {
		if isBlockedIP(ip) {
			return fmt.Errorf("拒绝访问内网 / 非公网地址:%s", host)
		}
		return nil
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return fmt.Errorf("域名解析失败:%w", err)
	}
	if len(ips) == 0 {
		return errors.New("域名无解析结果")
	}
	for _, ip := range ips {
		if isBlockedIP(ip.IP) {
			return fmt.Errorf("拒绝访问内网 / 非公网地址:%s", host)
		}
	}
	return nil
}

// FetchURL 网页导入入口:先 SSRF 预检,再走纯 HTTP 抓取;HTTP 抽不到正文(SPA/公众号等)且已注入
// 浏览器渲染器(pybrowser)时,回落到渲染抓取。SSRF 预检失败一律直接拒绝(不回落)。
func (s *Service) FetchURL(ctx context.Context, rawURL string) (*Parsed, error) {
	if err := ValidatePublicURL(ctx, rawURL); err != nil {
		return nil, err
	}
	p, err := FetchURLContent(ctx, rawURL)
	if err == nil {
		return p, nil
	}
	if s.fetcher == nil {
		return nil, err
	}
	// 渲染回落(已过 SSRF 预检)。
	title, content, ferr := s.fetcher.IngestFetchURL(ctx, rawURL, "")
	if ferr != nil || strings.TrimSpace(content) == "" {
		return nil, err // 回落也失败:返回原 HTTP 错误(对用户更可读)
	}
	if strings.TrimSpace(title) == "" {
		title = rawURL
	}
	return &Parsed{Title: title, Content: content, ContentType: "plain"}, nil
}

// FetchURLContent 抓取网页并提取正文,返回 Parsed(source_type 由调用方标 'web')。
func FetchURLContent(ctx context.Context, rawURL string) (*Parsed, error) {
	rawURL = strings.TrimSpace(rawURL)
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, errors.New("请填写合法的 http(s) 网址")
	}

	client := &http.Client{
		Timeout: 20 * time.Second,
		Transport: &http.Transport{
			DialContext: (&net.Dialer{
				Timeout: 10 * time.Second,
				Control: ssrfControl, // 连接前校验解析后的目标 IP(挡 SSRF + DNS rebinding)
			}).DialContext,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: 15 * time.Second,
			MaxIdleConns:          2,
		},
		// 限制重定向次数;每跳仍过同一 Dialer.Control,内网跳转会被拦。
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("重定向过多")
			}
			return nil
		},
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	// 通用 UA,避免部分站点对空 UA 直接 403。
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; GeoKnowledgeBot/1.0)")
	req.Header.Set("Accept", "text/html,application/xhtml+xml")

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("抓取失败:%w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("抓取失败:目标返回 HTTP %d", resp.StatusCode)
	}
	ct := resp.Header.Get("Content-Type")
	if ct != "" && !strings.Contains(ct, "html") && !strings.Contains(ct, "text") {
		return nil, fmt.Errorf("该网址不是网页(Content-Type: %s),无法提取正文", ct)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxUploadBytes))
	if err != nil {
		return nil, err
	}
	title, content := extractReadable(body)
	content = strings.TrimSpace(content)
	if content == "" {
		return nil, errors.New("未能从该网页提取到正文 —— 可能是需要登录 / JS 动态渲染的页面(如 SPA、微信公众号文章),请改用「手动录入」粘贴正文")
	}
	if title == "" {
		title = rawURL
	}
	return &Parsed{Title: title, Content: content, ContentType: "plain"}, nil
}

// ── SSRF 校验 ─────────────────────────────────────────────────────────────────

func ssrfControl(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return fmt.Errorf("非法地址:%s", address)
	}
	ip := net.ParseIP(host)
	if ip == nil || isBlockedIP(ip) {
		return fmt.Errorf("拒绝访问内网 / 非公网地址:%s", host)
	}
	return nil
}

// ssrfBlockedCIDRs Go 标准库 IsPrivate/IsLinkLocal* 覆盖不到、但 SSRF 必须拦的保留段。
// 命门:100.64.0.0/10(RFC6598 CGNAT)覆盖【阿里云实例元数据 100.100.100.200】(可取 RAM STS 临时凭证);
// 0.0.0.0/8 本网络;以及 IETF/TEST-NET/benchmark/保留段。
var ssrfBlockedCIDRs = func() []*net.IPNet {
	cidrs := []string{
		"100.64.0.0/10",     // CGNAT(含阿里云元数据 100.100.100.200)
		"0.0.0.0/8",         // 本网络(0.0.0.0/8,IsUnspecified 只匹配精确 0.0.0.0)
		"169.254.0.0/16",    // 链路本地双保险(含 169.254.169.254 云元数据)
		"192.0.0.0/24",      // IETF 协议分配
		"192.0.2.0/24",      // TEST-NET-1
		"198.51.100.0/24",   // TEST-NET-2
		"203.0.113.0/24",    // TEST-NET-3
		"198.18.0.0/15",     // benchmark
		"240.0.0.0/4",       // IPv4 保留(含 255.255.255.255)
		"64:ff9b::/96",      // NAT64
		"2001:db8::/32",     // IPv6 文档段
	}
	out := make([]*net.IPNet, 0, len(cidrs))
	for _, c := range cidrs {
		if _, n, err := net.ParseCIDR(c); err == nil {
			out = append(out, n)
		}
	}
	return out
}()

// isBlockedIP 拦回环 / 私网 / 链路本地(含云元数据 169.254.169.254)/ 未指定 / 组播 / IPv6 唯一本地,
// 以及标准库未覆盖的 CGNAT(阿里云元数据 100.100.100.200)/本网络/保留段(见 ssrfBlockedCIDRs)。
func isBlockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	// IPv4-mapped IPv6(::ffff:a.b.c.d)归一为 4 字节,否则 100.64.0.0/10 等 CIDR.Contains 命不中映射地址。
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsUnspecified() || ip.IsMulticast() {
		return true
	}
	// IPv6 唯一本地地址 fc00::/7(IsPrivate 已覆盖,双保险)。
	if v6 := ip.To16(); v6 != nil && len(ip.To4()) == 0 && (v6[0]&0xfe) == 0xfc {
		return true
	}
	for _, n := range ssrfBlockedCIDRs {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// ── 正文提取(轻量 readability) ───────────────────────────────────────────────

// extractReadable 解析 HTML:取 <title>;剥离 script/style/nav 等噪声后,优先 <article>/<main>,
// 否则取「文本最多的块」作正文,块级元素间补换行,折叠多余空白。
func extractReadable(htmlBytes []byte) (title, content string) {
	doc, err := html.Parse(strings.NewReader(string(htmlBytes)))
	if err != nil {
		return "", ""
	}
	title = strings.TrimSpace(findTitle(doc))

	// 优先 <article>,其次 <main>,否则整个 <body>。
	root := firstElement(doc, "article")
	if root == nil {
		root = firstElement(doc, "main")
	}
	if root == nil {
		root = firstElement(doc, "body")
	}
	if root == nil {
		root = doc
	}
	var sb strings.Builder
	collectText(root, &sb)
	return title, normalizeWhitespace(sb.String())
}

func findTitle(n *html.Node) string {
	if n.Type == html.ElementNode && n.Data == "title" {
		var b strings.Builder
		collectText(n, &b)
		return b.String()
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if t := findTitle(c); t != "" {
			return t
		}
	}
	return ""
}

func firstElement(n *html.Node, tag string) *html.Node {
	if n.Type == html.ElementNode && n.Data == tag {
		return n
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if r := firstElement(c, tag); r != nil {
			return r
		}
	}
	return nil
}

// noiseTags 提取正文时整段跳过的噪声元素。
var noiseTags = map[string]bool{
	"script": true, "style": true, "noscript": true, "nav": true, "header": true,
	"footer": true, "aside": true, "form": true, "svg": true, "iframe": true, "template": true,
}

// blockTags 块级元素:其后补一个换行,保留段落结构。
var blockTags = map[string]bool{
	"p": true, "div": true, "br": true, "li": true, "h1": true, "h2": true, "h3": true,
	"h4": true, "h5": true, "h6": true, "tr": true, "section": true, "article": true, "blockquote": true,
}

func collectText(n *html.Node, sb *strings.Builder) {
	if n.Type == html.ElementNode && noiseTags[n.Data] {
		return
	}
	if n.Type == html.TextNode {
		sb.WriteString(n.Data)
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		collectText(c, sb)
	}
	if n.Type == html.ElementNode && blockTags[n.Data] {
		sb.WriteString("\n")
	}
}

// normalizeWhitespace 折叠行内多空白为单空格,最多保留连续两个换行(段落间),去首尾空白。
func normalizeWhitespace(s string) string {
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	blank := 0
	for _, ln := range lines {
		ln = strings.Join(strings.Fields(ln), " ")
		if ln == "" {
			blank++
			if blank <= 1 {
				out = append(out, "")
			}
			continue
		}
		blank = 0
		out = append(out, ln)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}
