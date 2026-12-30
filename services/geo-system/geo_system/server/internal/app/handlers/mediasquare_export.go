package handlers

import (
	cryptorand "crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/xuri/excelize/v2"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/meiti"
)

const mediaOrdersXLSXContentType = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"

var mediaOrdersExportLocation = time.FixedZone("Asia/Shanghai", 8*60*60)

type mediaOrdersExportReq struct {
	IDs []int64 `json:"ids"`
}

// PortalExportOrders POST /api/v1/portal/media-square/orders/export
// 仅导出当前企业明确勾选、且数据库当前仍为已发布状态的媒体订单。
func (h *MediaSquareHandler) PortalExportOrders(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req mediaOrdersExportReq
	if err := c.ShouldBindJSON(&req); err != nil || len(req.IDs) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请选择要导出的已发布记录"})
		return
	}
	rows, err := h.Svc.PublishedOrdersByIDs(cl.TenantID, req.IDs)
	if err != nil {
		if errors.Is(err, meiti.ErrInvalidPublishedOrderSelection) {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "读取媒体发布记录失败"})
		return
	}

	rows = h.withProviderNames(c.Request.Context(), rows)
	includePrice := !shouldRedactPortalFinance(c)
	data, err := buildMediaOrdersWorkbookForRole(h.attachTitles(cl.TenantID, rows), mediaOrdersExportLocation, includePrice)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "生成 Excel 失败"})
		return
	}
	now := time.Now()
	filename, err := mediaOrdersExportFilename(now, cryptorand.Reader)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "生成导出文件名失败"})
		return
	}
	asciiName := fmt.Sprintf("media-publish-records-%s.xlsx", now.In(mediaOrdersExportLocation).Format("20060102"))
	c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"; filename*=UTF-8''%s`, asciiName, url.PathEscape(filename)))
	c.Data(http.StatusOK, mediaOrdersXLSXContentType, data)
}

func buildMediaOrdersWorkbook(items []orderItem, loc *time.Location) ([]byte, error) {
	return buildMediaOrdersWorkbookForRole(items, loc, true)
}

// buildMediaOrdersWorkbookForRole 按调用者能力生成导出。
// 企业所有者保留原六列；只读成员完全删除费用列，避免通过导出旁路读取价格。
func buildMediaOrdersWorkbookForRole(items []orderItem, loc *time.Location, includePrice bool) ([]byte, error) {
	if loc == nil {
		loc = mediaOrdersExportLocation
	}
	f := excelize.NewFile()
	defer func() { _ = f.Close() }()
	const sheet = "媒体发布记录"
	if err := f.SetSheetName("Sheet1", sheet); err != nil {
		return nil, err
	}
	headers := []string{"媒体名称", "发布平台", "文章标题", "发布网址", "发布时间"}
	if includePrice {
		headers = []string{"媒体名称", "发布平台", "文章标题", "文章费用", "发布网址", "发布时间"}
	}
	for col, value := range headers {
		cell, _ := excelize.CoordinatesToCellName(col+1, 1)
		if err := f.SetCellValue(sheet, cell, value); err != nil {
			return nil, err
		}
	}

	headerStyle, err := f.NewStyle(&excelize.Style{
		Font:      &excelize.Font{Bold: true, Color: "FFFFFF"},
		Fill:      excelize.Fill{Type: "pattern", Color: []string{"4472C4"}, Pattern: 1},
		Alignment: &excelize.Alignment{Horizontal: "center", Vertical: "center"},
	})
	if err != nil {
		return nil, err
	}
	priceStyle, err := f.NewStyle(&excelize.Style{NumFmt: 2})
	if err != nil {
		return nil, err
	}
	timeFmt := "yyyy-mm-dd hh:mm:ss"
	timeStyle, err := f.NewStyle(&excelize.Style{CustomNumFmt: &timeFmt})
	if err != nil {
		return nil, err
	}
	linkStyle, err := f.NewStyle(&excelize.Style{Font: &excelize.Font{Color: "0563C1", Underline: "single"}})
	if err != nil {
		return nil, err
	}
	lastHeaderCell, _ := excelize.CoordinatesToCellName(len(headers), 1)
	if err := f.SetCellStyle(sheet, "A1", lastHeaderCell, headerStyle); err != nil {
		return nil, err
	}
	if err := f.SetRowHeight(sheet, 1, 24); err != nil {
		return nil, err
	}

	for idx, item := range items {
		row := idx + 2
		var extra meiti.OrderExtra
		if len(item.Extra) > 0 {
			_ = json.Unmarshal(item.Extra, &extra)
		}
		title := strings.TrimSpace(item.ArticleTitle)
		if title == "" {
			title = fmt.Sprintf("文章 #%d", item.ArticleID)
		}
		publishedURL := strings.TrimSpace(item.PublishedURL)
		if publishedURL == "" {
			publishedURL = strings.TrimSpace(extra.PublishedURL)
		}
		values := []any{extra.ResourceName, extra.ProviderName, title, publishedURL, ""}
		urlCol := "D"
		timeCol := "E"
		if includePrice {
			values = []any{extra.ResourceName, extra.ProviderName, title, extra.Price, publishedURL, ""}
			urlCol = "E"
			timeCol = "F"
		}
		for col, value := range values {
			cell, _ := excelize.CoordinatesToCellName(col+1, row)
			if err := f.SetCellValue(sheet, cell, value); err != nil {
				return nil, err
			}
		}
		if includePrice {
			priceCell := fmt.Sprintf("D%d", row)
			if err := f.SetCellStyle(sheet, priceCell, priceCell, priceStyle); err != nil {
				return nil, err
			}
		}
		if item.PublishedAt != nil {
			timeCell := fmt.Sprintf("%s%d", timeCol, row)
			if err := f.SetCellValue(sheet, timeCell, item.PublishedAt.In(loc)); err != nil {
				return nil, err
			}
			if err := f.SetCellStyle(sheet, timeCell, timeCell, timeStyle); err != nil {
				return nil, err
			}
		}
		if safeWorkbookURL(publishedURL) {
			urlCell := fmt.Sprintf("%s%d", urlCol, row)
			if err := f.SetCellHyperLink(sheet, urlCell, publishedURL, "External"); err != nil {
				return nil, err
			}
			if err := f.SetCellStyle(sheet, urlCell, urlCell, linkStyle); err != nil {
				return nil, err
			}
		}
	}

	widths := map[string]float64{"A": 24, "B": 18, "C": 42, "D": 52, "E": 22}
	if includePrice {
		widths = map[string]float64{"A": 24, "B": 18, "C": 42, "D": 14, "E": 52, "F": 22}
	}
	for col, width := range widths {
		if err := f.SetColWidth(sheet, col, col, width); err != nil {
			return nil, err
		}
	}
	if err := f.SetPanes(sheet, &excelize.Panes{Freeze: true, YSplit: 1, TopLeftCell: "A2", ActivePane: "bottomLeft"}); err != nil {
		return nil, err
	}
	if err := f.AutoFilter(sheet, "A1:"+lastHeaderCell, []excelize.AutoFilterOptions{}); err != nil {
		return nil, err
	}
	buf, err := f.WriteToBuffer()
	if err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func safeWorkbookURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return false
	}
	return u.Scheme == "http" || u.Scheme == "https"
}

func mediaOrdersExportFilename(now time.Time, random io.Reader) (string, error) {
	if random == nil {
		random = cryptorand.Reader
	}
	n, err := cryptorand.Int(random, big.NewInt(1_000_000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("媒体发布记录-%s-%06d.xlsx", now.In(mediaOrdersExportLocation).Format("20060102"), n.Int64()), nil
}
