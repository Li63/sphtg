package pybrowser

import (
	"context"
	"encoding/base64"
	"fmt"
	"time"
)

// ingest.go 知识库导入(需求5):网页渲染抓取 + PDF 解析/OCR,对应 Python app/api/ingest.py。
//
// 与其它端点一致的错误模型:Python 返回 HTTP 200 + 体内 error_code 非空(in-band);
// 这里把 error_code 归一成普通 error 返回(调用方 best-effort,失败回落到无渲染/无 OCR)。

type ingestFetchURLReq struct {
	URL      string `json:"url"`
	ProxyURL string `json:"proxy_url,omitempty"`
}

type ingestFetchURLResp struct {
	Title       string `json:"title"`
	Content     string `json:"content"`
	ErrorCode   string `json:"error_code"`
	ErrorDetail string `json:"error_detail"`
}

// IngestFetchURL 用浏览器渲染网页后抽正文(SPA / 公众号等动态页)。
func (c *Client) IngestFetchURL(ctx context.Context, url, proxyURL string) (title, content string, err error) {
	var r ingestFetchURLResp
	if err := c.do(ctx, "/v1/ingest/fetch-url", ingestFetchURLReq{URL: url, ProxyURL: proxyURL}, &r, 75*time.Second); err != nil {
		return "", "", err
	}
	if r.ErrorCode != "" {
		return "", "", fmt.Errorf("pybrowser fetch-url %s: %s", r.ErrorCode, r.ErrorDetail)
	}
	return r.Title, r.Content, nil
}

type ingestParsePDFReq struct {
	PDFBase64 string `json:"pdf_base64"`
}

type ingestParsePDFResp struct {
	Content     string `json:"content"`
	OCRUsed     bool   `json:"ocr_used"`
	ErrorCode   string `json:"error_code"`
	ErrorDetail string `json:"error_detail"`
}

// IngestParsePDF pymupdf 提取 PDF 文字;扫描件 ddddocr OCR 兜底。ocrUsed=是否走了 OCR。
func (c *Client) IngestParsePDF(ctx context.Context, pdf []byte) (content string, ocrUsed bool, err error) {
	var r ingestParsePDFResp
	body := ingestParsePDFReq{PDFBase64: base64.StdEncoding.EncodeToString(pdf)}
	if err := c.do(ctx, "/v1/ingest/parse-pdf", body, &r, 180*time.Second); err != nil {
		return "", false, err
	}
	if r.ErrorCode != "" {
		return "", false, fmt.Errorf("pybrowser parse-pdf %s: %s", r.ErrorCode, r.ErrorDetail)
	}
	return r.Content, r.OCRUsed, nil
}
