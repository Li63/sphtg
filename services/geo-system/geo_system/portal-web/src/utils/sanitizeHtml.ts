import DOMPurify from 'dompurify'

// 只读 Markdown 渲染的统一消毒。
//
// marked 默认【透传原始 HTML】(不 sanitize),而正文/报告内容可能来自 AI(存在提示注入风险)或
// 租户手写;若直接 v-html 注入,内容里的 <script> / onerror= / javascript: 等会在查看者浏览器执行,
// 形成存储型 XSS。故所有「marked 产物 → v-html」的只读路径都必须先过本函数。
//
// 说明:storefront 公开 SSR(server/internal/render/site/article.go markdownToSafeHTMLWithTOC)是自写
// 渲染器、先 html.EscapeString 再按白名单重建,本就安全;本函数补的是前端 portal 用 marked 的那几处。
//
// 保留文章/报告所需的常规标签、class 与 data-*(如 inline 占位卡的 data-seq);DOMPurify 默认
// 即剥离脚本、事件处理器与危险协议,这里只额外放行 a[target](外链新开)。
export function sanitizeHtml(html: string): string {
  return DOMPurify.sanitize(html, { ADD_ATTR: ['target'] })
}
