// loader.go 知识库文档导入:把上传文件解析为纯文本/markdown,供 Service.Create 入库。
//
// 支持格式:
//
//	.txt / .md  → 直接 UTF-8 字符串
//	.docx       → 解 zip 取 word/document.xml,提取 <w:t> 节点文本,
//	              按 paragraph 段落级 outline level 还原为 markdown heading (# ~ ###)
//
// 不支持的扩展名直接返回错误,由 handler 层把错误透传给前端。
package knowledge

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"rsc.io/pdf"
)

// MaxUploadBytes 单文件大小上限(10 MB)。
// 大文档对 chunker 友好,但完整一次性入库的体验是值得保留的。
const MaxUploadBytes = 10 * 1024 * 1024

// ErrUnsupportedFormat 用于 handler 层把 415 错误透传给前端。
var ErrUnsupportedFormat = errors.New("unsupported file format")

// Parsed 文档解析结果。
//
// ContentType 给上层 Service.Create 透传:txt → plain;markdown / docx → markdown
// (docx 在本 loader 已被还原成 markdown 风格的 heading,可走 markdown 切片路径)。
type Parsed struct {
	Title       string
	Content     string
	ContentType string
}

// ParseFile 根据扩展名分发解析器。
func ParseFile(filename string, raw []byte) (*Parsed, error) {
	if len(raw) == 0 {
		return nil, errors.New("file is empty")
	}
	if len(raw) > MaxUploadBytes {
		return nil, fmt.Errorf("file too large (max %d bytes)", MaxUploadBytes)
	}
	ext := strings.ToLower(filepath.Ext(filename))
	base := strings.TrimSuffix(filepath.Base(filename), ext)

	switch ext {
	case ".txt":
		return &Parsed{Title: base, Content: trimBOM(string(raw)), ContentType: "plain"}, nil
	case ".md", ".markdown":
		return &Parsed{Title: base, Content: trimBOM(string(raw)), ContentType: "markdown"}, nil
	case ".docx":
		text, err := parseDocx(raw)
		if err != nil {
			return nil, err
		}
		return &Parsed{Title: base, Content: text, ContentType: "markdown"}, nil
	case ".pdf":
		text, err := parsePDF(raw)
		if err != nil {
			return nil, err
		}
		return &Parsed{Title: base, Content: text, ContentType: "plain"}, nil
	}
	return nil, fmt.Errorf("%w: %s (仅支持 .txt / .md / .docx / .pdf)", ErrUnsupportedFormat, ext)
}

// parsePDF 提取电子版(born-digital)PDF 的可复制文字。扫描件/图片型 PDF 抽不到文字 → 友好报错
// (OCR 需走 pybrowser,体量大,本 Go 路径只覆盖电子版)。rsc.io/pdf 对非标准 PDF 可能 panic,故 recover 兜底。
func parsePDF(raw []byte) (text string, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("PDF 解析失败(可能是加密 / 非标准 PDF):%v", r)
		}
	}()
	rd, e := pdf.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if e != nil {
		return "", fmt.Errorf("PDF 读取失败(可能加密或损坏):%w", e)
	}
	var sb strings.Builder
	n := rd.NumPage()
	for i := 1; i <= n; i++ {
		p := rd.Page(i)
		if p.V.IsNull() {
			continue
		}
		var lastY float64
		for _, t := range p.Content().Text {
			// Y 显著变化视为换行(PDF 文本按内容流顺序给出,born-digital 多为阅读序)。
			if lastY != 0 && (t.Y < lastY-1.5 || t.Y > lastY+1.5) {
				sb.WriteString("\n")
			}
			sb.WriteString(t.S)
			lastY = t.Y
		}
		sb.WriteString("\n\n")
	}
	out := strings.TrimSpace(sb.String())
	if out == "" {
		return "", errors.New("PDF 没有可提取的文字 —— 可能是扫描件 / 图片型 PDF,请改用电子版(文字可复制)的 PDF")
	}
	return out, nil
}

// ParseUpload 上传文档解析入口(需求5):先走 Go 原生 ParseFile;若是 PDF 且抽不到文字(扫描件/图片型)
// 且已注入 OCR 兜底器(pybrowser),回落到 pymupdf+ddddocr OCR。其它格式错误(含不支持)原样返回。
func (s *Service) ParseUpload(ctx context.Context, filename string, raw []byte) (*Parsed, error) {
	p, err := ParseFile(filename, raw)
	if err == nil {
		return p, nil
	}
	// 仅对 PDF 的「无文字」失败做 OCR 兜底;不支持的格式不兜底。
	if s.fetcher == nil || errors.Is(err, ErrUnsupportedFormat) ||
		!strings.EqualFold(filepath.Ext(filename), ".pdf") {
		return nil, err
	}
	content, _, ferr := s.fetcher.IngestParsePDF(ctx, raw)
	if ferr != nil || strings.TrimSpace(content) == "" {
		return nil, err // 兜底也失败:返回原始解析错误(对用户更可读,如"扫描件请用电子版")
	}
	base := strings.TrimSuffix(filepath.Base(filename), filepath.Ext(filename))
	return &Parsed{Title: base, Content: content, ContentType: "plain"}, nil
}

// trimBOM 去除 UTF-8 BOM(常见于 Windows 记事本另存为 UTF-8 的 txt)。
// U+FEFF 在 UTF-8 编码为 EF BB BF。
func trimBOM(s string) string {
	return strings.TrimPrefix(s, "\xef\xbb\xbf")
}

// parseDocx 解析 .docx:它本质是 zip 包,主文档在 word/document.xml,
// 文本节点是 <w:t>。我们用 encoding/xml token 流式扫描,不构造完整 DOM。
func parseDocx(raw []byte) (string, error) {
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return "", fmt.Errorf("docx zip 读取失败: %w", err)
	}
	var docXML []byte
	for _, f := range zr.File {
		if f.Name == "word/document.xml" {
			rc, err := f.Open()
			if err != nil {
				return "", fmt.Errorf("打开 document.xml: %w", err)
			}
			defer rc.Close()
			docXML, err = io.ReadAll(io.LimitReader(rc, 4*MaxUploadBytes))
			if err != nil {
				return "", err
			}
			break
		}
	}
	if len(docXML) == 0 {
		return "", errors.New("文档结构异常:未找到 word/document.xml")
	}
	return extractDocxMarkdown(docXML)
}

// extractDocxMarkdown 流式扫描 XML,把每段 (<w:p>) 攒成一行;
// 若段落带 pStyle Heading1~3 则前置 # / ## / ###,得到一段合法 markdown。
//
// 不严格区分 list/quote/code(docx 这块结构复杂,本 loader 只保证 heading 还原),
// 后续 chunker 的 markdown 路径会按 # 切段,显著好过原来的"全文一坨字符切"。
func extractDocxMarkdown(data []byte) (string, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	var (
		out         strings.Builder
		paraBuf     strings.Builder
		paraHeading int // 0=正文; 1/2/3 = H1/H2/H3
		inT         bool
	)
	flushPara := func() {
		text := strings.TrimSpace(paraBuf.String())
		paraBuf.Reset()
		if text == "" {
			paraHeading = 0
			return
		}
		switch paraHeading {
		case 1:
			out.WriteString("# " + text + "\n\n")
		case 2:
			out.WriteString("## " + text + "\n\n")
		case 3:
			out.WriteString("### " + text + "\n\n")
		default:
			out.WriteString(text + "\n\n")
		}
		paraHeading = 0
	}
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", fmt.Errorf("docx xml 解析失败: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			local := t.Name.Local
			switch local {
			case "t":
				inT = true
			case "br", "tab":
				paraBuf.WriteString(" ")
			case "pStyle":
				val := attrLocal(t, "val")
				if lvl := headingLevel(val); lvl > 0 {
					paraHeading = lvl
				}
			case "outlineLvl":
				// 0..2 → H1..H3;3+ 视为正文。
				switch attrLocal(t, "val") {
				case "0":
					paraHeading = 1
				case "1":
					paraHeading = 2
				case "2":
					paraHeading = 3
				}
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "t":
				inT = false
			case "p":
				flushPara()
			}
		case xml.CharData:
			if inT {
				paraBuf.Write(t)
			}
		}
	}
	flushPara()
	res := strings.TrimSpace(out.String())
	if res == "" {
		return "", errors.New("文档无可识别文本")
	}
	return res, nil
}

// attrLocal 返回 StartElement 中 LocalName==name 的属性值,未找到返回空串。
func attrLocal(e xml.StartElement, name string) string {
	for _, a := range e.Attr {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}

// headingLevel 把 pStyle.val 还原成 1/2/3,其它(包括 Title / Subtitle)返回 0。
//
// Word 默认样式名:Heading1, Heading2, Heading3 / 标题 1, 标题 2, 标题 3。
func headingLevel(val string) int {
	v := strings.ToLower(strings.TrimSpace(val))
	switch v {
	case "heading1", "heading 1", "标题1", "标题 1":
		return 1
	case "heading2", "heading 2", "标题2", "标题 2":
		return 2
	case "heading3", "heading 3", "标题3", "标题 3":
		return 3
	}
	return 0
}
