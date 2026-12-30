// export_shared.go 把 metric 的 PDF 渲染基建以导出方法暴露给其它域复用
// (目前:geocheckup 体检报告导 PDF)。metric 不感知调用方业务,只提供三个纯能力:
// chromium HTML→PDF 渲染(带白标页脚)、logo dataURI 解析、markdown→安全 HTML。
package metric

import "context"

// RenderPDFFromHTML 把整页 HTML 渲染成 A4 PDF;siteName 注入每页页脚(白标品牌+页码)。
func (s *Service) RenderPDFFromHTML(ctx context.Context, htmlContent, siteName string) ([]byte, error) {
	return s.renderPDFFromHTML(ctx, htmlContent, siteName)
}

// ResolveLogoDataURI 把 logo URL(/uploads 相对路径或 http[s] 远程)解析为内联 data URI;
// 失败/为空回退内置默认 logo。PDF 模板嵌图必须用 dataURI(chromium SetDocumentContent 无基准源)。
func (s *Service) ResolveLogoDataURI(logoURL string) string {
	return s.resolveLogoDataURI(logoURL)
}

// MarkdownToSafeHTML 轻量 markdown → 转义安全 HTML(LLM 常用的标题/列表/粗体语法)。
func MarkdownToSafeHTML(md string) string { return markdownToSafeHTML(md) }
