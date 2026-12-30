// content.go 正文图片语法处理的导出包装(供各平台 publisher 调用)。
package browserkit

// StripMarkdownImages 把 markdown ![alt](url) 与 html <img> 整段从正文里删掉,
// 纯文字与普通 [link] 保留。富文本编辑器(UEditor/ProseMirror)不解析 markdown
// 图语法,fill 前剥掉,图改由各平台图床上传后单独插回。
func StripMarkdownImages(content string) string { return stripMarkdownImages(content) }

// MarkdownImagesToHTML 把 markdown ![alt](url) 转成 <img src alt>,现有 <img> 原样保留。
// 用途:接受 paste-html 的编辑器(Quill/CKEditor)可一段 HTML 连图带文一起灌。
func MarkdownImagesToHTML(content string) string { return markdownImagesToHTML(content) }
