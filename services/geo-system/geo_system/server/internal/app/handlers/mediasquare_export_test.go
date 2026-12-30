package handlers

import (
	"bytes"
	"encoding/json"
	"regexp"
	"testing"
	"time"

	"github.com/xuri/excelize/v2"

	"github.com/yuanxujie/geo-system/internal/domain/meiti"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
)

func TestBuildMediaOrdersWorkbook(t *testing.T) {
	publishedAt := time.Date(2026, 7, 29, 1, 2, 3, 0, time.UTC)
	extra1, _ := json.Marshal(meiti.OrderExtra{ProviderName: "快易播", ResourceName: "媒体甲", Price: 128.5})
	extra2, _ := json.Marshal(meiti.OrderExtra{ProviderName: "平台乙", ResourceName: "媒体乙", Price: 9, PublishedURL: "https://example.com/fallback"})
	extra3, _ := json.Marshal(meiti.OrderExtra{ProviderName: "平台丙", ResourceName: "媒体丙", Price: 3.45})
	items := []orderItem{
		{Record: publish.Record{ID: 2, ArticleID: 20, PublishedURL: "https://example.com/a", PublishedAt: &publishedAt, Extra: extra1}, ArticleTitle: "测试文章"},
		{Record: publish.Record{ID: 1, ArticleID: 10, Extra: extra2}},
		{Record: publish.Record{ID: 3, ArticleID: 30, PublishedURL: "javascript:alert(1)", Extra: extra3}},
	}

	data, err := buildMediaOrdersWorkbook(items, mediaOrdersExportLocation)
	if err != nil {
		t.Fatal(err)
	}
	f, err := excelize.OpenReader(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("生成文件不是有效 xlsx:%v", err)
	}
	defer func() { _ = f.Close() }()
	const sheet = "媒体发布记录"
	for cell, want := range map[string]string{
		"A1": "媒体名称", "B1": "发布平台", "C1": "文章标题", "D1": "文章费用", "E1": "发布网址", "F1": "发布时间",
		"A2": "媒体甲", "B2": "快易播", "C2": "测试文章", "D2": "128.50", "E2": "https://example.com/a", "F2": "2026-07-29 09:02:03",
		"A3": "媒体乙", "B3": "平台乙", "C3": "文章 #10", "D3": "9.00", "E3": "https://example.com/fallback", "F3": "",
		"A4": "媒体丙", "B4": "平台丙", "C4": "文章 #30", "D4": "3.45", "E4": "javascript:alert(1)", "F4": "",
	} {
		got, err := f.GetCellValue(sheet, cell)
		if err != nil || got != want {
			t.Fatalf("%s:got=%q want=%q err=%v", cell, got, want, err)
		}
	}
	linked, target, err := f.GetCellHyperLink(sheet, "E2")
	if err != nil || !linked || target != "https://example.com/a" {
		t.Fatalf("E2 超链接错误:linked=%v target=%q err=%v", linked, target, err)
	}
	linked, target, err = f.GetCellHyperLink(sheet, "E3")
	if err != nil || !linked || target != "https://example.com/fallback" {
		t.Fatalf("E3 回退超链接错误:linked=%v target=%q err=%v", linked, target, err)
	}
	linked, _, err = f.GetCellHyperLink(sheet, "E4")
	if err != nil || linked {
		t.Fatalf("非法协议不得生成超链接:linked=%v err=%v", linked, err)
	}
}

func TestBuildMediaOrdersWorkbookForReadOnlyMemberOmitsPrice(t *testing.T) {
	publishedAt := time.Date(2026, 7, 29, 1, 2, 3, 0, time.UTC)
	extra, _ := json.Marshal(meiti.OrderExtra{
		ProviderName: "平台甲",
		ResourceName: "媒体甲",
		Price:        128.5,
	})
	items := []orderItem{{
		Record: publish.Record{
			PublishedURL: "https://example.com/a",
			PublishedAt:  &publishedAt,
			Extra:        extra,
		},
		ArticleTitle: "测试文章",
	}}

	data, err := buildMediaOrdersWorkbookForRole(items, mediaOrdersExportLocation, false)
	if err != nil {
		t.Fatal(err)
	}
	f, err := excelize.OpenReader(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("生成文件不是有效 xlsx:%v", err)
	}
	defer func() { _ = f.Close() }()
	const sheet = "媒体发布记录"
	want := map[string]string{
		"A1": "媒体名称", "B1": "发布平台", "C1": "文章标题", "D1": "发布网址", "E1": "发布时间",
		"A2": "媒体甲", "B2": "平台甲", "C2": "测试文章", "D2": "https://example.com/a", "E2": "2026-07-29 09:02:03",
	}
	for cell, wantValue := range want {
		got, cellErr := f.GetCellValue(sheet, cell)
		if cellErr != nil || got != wantValue {
			t.Fatalf("%s:got=%q want=%q err=%v", cell, got, wantValue, cellErr)
		}
	}
	if got, cellErr := f.GetCellValue(sheet, "F1"); cellErr != nil || got != "" {
		t.Fatalf("成员导出不应存在第六列:got=%q err=%v", got, cellErr)
	}
	linked, target, err := f.GetCellHyperLink(sheet, "D2")
	if err != nil || !linked || target != "https://example.com/a" {
		t.Fatalf("D2 超链接错误:linked=%v target=%q err=%v", linked, target, err)
	}
}

func TestRedactMediaOrderPrices(t *testing.T) {
	rows := []publish.Record{
		{ID: 1, Extra: json.RawMessage(`{"resource_name":"媒体甲","price":128.5,"future_field":{"enabled":true}}`)},
		{ID: 2, Extra: json.RawMessage(`not-json`)},
	}

	out := redactMediaOrderPrices(rows)
	var extra map[string]any
	if err := json.Unmarshal(out[0].Extra, &extra); err != nil {
		t.Fatal(err)
	}
	if _, ok := extra["price"]; ok {
		t.Fatalf("成员响应仍包含费用:%s", out[0].Extra)
	}
	if extra["resource_name"] != "媒体甲" || extra["future_field"] == nil {
		t.Fatalf("脱敏不应删除无关字段:%s", out[0].Extra)
	}
	if string(out[1].Extra) != `{}` {
		t.Fatalf("非法 extra 必须 fail-closed:got=%s", out[1].Extra)
	}
	if !bytes.Contains(rows[0].Extra, []byte(`"price"`)) || string(rows[1].Extra) != "not-json" {
		t.Fatalf("脱敏不应改写原始切片:%q %q", rows[0].Extra, rows[1].Extra)
	}
}

func TestHydrateProviderNames(t *testing.T) {
	legacyExtra, _ := json.Marshal(meiti.OrderExtra{ResourceName: "旧订单"})
	providerExtra, _ := json.Marshal(meiti.OrderExtra{ProviderID: 9, ResourceName: "指定平台订单"})
	snapshotExtra, _ := json.Marshal(meiti.OrderExtra{ProviderID: 9, ProviderName: "下单时名称", ResourceName: "已有快照"})
	rows := []publish.Record{
		{ID: 1, Extra: legacyExtra},
		{ID: 2, Extra: providerExtra},
		{ID: 3, Extra: snapshotExtra},
	}
	providers := []meiti.PublicView{
		{ID: 9, Name: "停用平台", Enabled: false},
		{ID: 3, Name: "默认平台", Enabled: true},
	}

	out := hydrateProviderNames(rows, providers)
	wants := []struct {
		providerID   int64
		providerName string
	}{
		{providerID: 3, providerName: "默认平台"},
		{providerID: 9, providerName: "停用平台"},
		{providerID: 9, providerName: "下单时名称"},
	}
	for i, want := range wants {
		var extra meiti.OrderExtra
		if err := json.Unmarshal(out[i].Extra, &extra); err != nil {
			t.Fatalf("第 %d 条订单 extra 无效:%v", i+1, err)
		}
		if extra.ProviderID != want.providerID || extra.ProviderName != want.providerName {
			t.Fatalf("第 %d 条订单平台错误:got=(%d,%q) want=(%d,%q)", i+1, extra.ProviderID, extra.ProviderName, want.providerID, want.providerName)
		}
	}
	var original meiti.OrderExtra
	_ = json.Unmarshal(rows[0].Extra, &original)
	if original.ProviderID != 0 || original.ProviderName != "" {
		t.Fatalf("返回值补全不应改写原订单切片:%+v", original)
	}
}

func TestMediaOrdersExportFilename(t *testing.T) {
	now := time.Date(2026, 7, 29, 23, 59, 0, 0, mediaOrdersExportLocation)
	name, err := mediaOrdersExportFilename(now, bytes.NewReader(make([]byte, 16)))
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^媒体发布记录-20260729-\d{6}\.xlsx$`).MatchString(name) {
		t.Fatalf("文件名格式错误:%q", name)
	}
	if mediaOrdersXLSXContentType != "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet" {
		t.Fatalf("xlsx MIME 错误:%q", mediaOrdersXLSXContentType)
	}
}
