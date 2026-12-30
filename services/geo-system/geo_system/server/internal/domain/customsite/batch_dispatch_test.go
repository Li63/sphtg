package customsite

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"go.uber.org/zap"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/yuanxujie/geo-system/internal/domain/article"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	"github.com/yuanxujie/geo-system/internal/pkg/crypto"
)

const testMasterKey = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func newMockService(t *testing.T) (*Service, sqlmock.Sqlmock) {
	t.Helper()
	conn, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	db, err := gorm.Open(mysql.New(mysql.Config{Conn: conn, SkipInitializeWithVersion: true}), &gorm.Config{
		DisableAutomaticPing:   true,
		SkipDefaultTransaction: true,
		Logger:                 logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatal(err)
	}
	cipher, err := crypto.New(testMasterKey)
	if err != nil {
		t.Fatal(err)
	}
	svc := NewService(db, cipher, tenant.NewService(db), article.NewService(db), "", "", zap.NewNop())
	t.Cleanup(svc.Shutdown)
	return svc, mock
}

func expectDispatchGates(mock sqlmock.Sqlmock, tenantID int64) {
	orgRows := func() *sqlmock.Rows {
		return sqlmock.NewRows([]string{"id", "custom_site_enabled", "cert_status"}).
			AddRow(tenantID, 1, tenant.CertStatusVerified)
	}
	mock.ExpectQuery("SELECT .* FROM `organizations`").WillReturnRows(orgRows())
	mock.ExpectQuery("SELECT .* FROM `organizations`").WillReturnRows(orgRows())
}

func expectArticle(mock sqlmock.Sqlmock, tenantID, articleID int64, title string) {
	mock.ExpectQuery("SELECT .* FROM `articles`").
		WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "title"}).AddRow(articleID, tenantID, title))
}

func expectMissingArticle(mock sqlmock.Sqlmock) {
	mock.ExpectQuery("SELECT .* FROM `articles`").
		WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "title"}))
}

func expectSite(mock sqlmock.Sqlmock, tenantID, siteID int64, name string) {
	mock.ExpectQuery("SELECT .* FROM `custom_site_configs`").
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "tenant_id", "name", "site_type", "enabled", "daily_limit", "cms_category_id",
		}).AddRow(siteID, tenantID, name, TypeWebhook, 1, 0, ""))
}

func expectNoDuplicateAndCreate(mock sqlmock.Sqlmock, recordID int64) {
	mock.ExpectQuery("SELECT id, status FROM `publish_records`").
		WillReturnRows(sqlmock.NewRows([]string{"id", "status"}))
	mock.ExpectExec("INSERT INTO `publish_records`").
		WillReturnResult(sqlmock.NewResult(recordID, 1))
}

func TestBatchDispatchQueuesArticlesAcrossSites(t *testing.T) {
	svc, mock := newMockService(t)
	const tenantID int64 = 7
	expectDispatchGates(mock, tenantID)

	expectArticle(mock, tenantID, 101, "文章一")
	expectSite(mock, tenantID, 11, "站点甲")
	expectNoDuplicateAndCreate(mock, 1001)
	expectSite(mock, tenantID, 12, "站点乙")
	expectNoDuplicateAndCreate(mock, 1002)

	expectArticle(mock, tenantID, 102, "文章二")
	expectSite(mock, tenantID, 11, "站点甲")
	expectNoDuplicateAndCreate(mock, 1003)
	expectSite(mock, tenantID, 12, "站点乙")
	expectNoDuplicateAndCreate(mock, 1004)

	res, err := svc.BatchDispatch(BatchDispatchInput{
		TenantID: tenantID, UserID: 9,
		ArticleIDs: []int64{101, 102}, SiteIDs: []int64{11, 12},
	})
	if err != nil {
		t.Fatalf("BatchDispatch: %v", err)
	}
	if len(res.Created) != 4 || len(res.Skipped) != 0 {
		t.Fatalf("created=%d skipped=%d, want 4/0", len(res.Created), len(res.Skipped))
	}
	wantArticleIDs := []int64{101, 101, 102, 102}
	for i, rec := range res.Created {
		if rec.ArticleID != wantArticleIDs[i] || rec.Status != publish.StatusPending {
			t.Fatalf("created[%d]=%+v", i, rec)
		}
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestBatchDispatchDuplicateRecordDoesNotBlockOtherArticles(t *testing.T) {
	svc, mock := newMockService(t)
	const tenantID int64 = 7
	expectDispatchGates(mock, tenantID)

	expectArticle(mock, tenantID, 101, "已派发文章")
	expectSite(mock, tenantID, 11, "站点甲")
	mock.ExpectQuery("SELECT id, status FROM `publish_records`").
		WillReturnRows(sqlmock.NewRows([]string{"id", "status"}).AddRow(500, publish.StatusPending))

	expectArticle(mock, tenantID, 102, "新文章")
	expectSite(mock, tenantID, 11, "站点甲")
	expectNoDuplicateAndCreate(mock, 1002)

	res, err := svc.BatchDispatch(BatchDispatchInput{
		TenantID: tenantID, ArticleIDs: []int64{101, 101, 102}, SiteIDs: []int64{11},
	})
	if err != nil {
		t.Fatalf("BatchDispatch: %v", err)
	}
	if len(res.Created) != 1 || res.Created[0].ArticleID != 102 {
		t.Fatalf("created=%+v, want only article 102", res.Created)
	}
	if len(res.Skipped) != 1 || res.Skipped[0].ArticleID != 101 || res.Skipped[0].ArticleTitle != "已派发文章" {
		t.Fatalf("skipped=%+v", res.Skipped)
	}
	if !strings.Contains(res.Skipped[0].Reasons[0], "已有进行中") {
		t.Fatalf("unexpected duplicate reason: %+v", res.Skipped[0].Reasons)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestBatchDispatchRejectsMoreThanFiftyArticlesAfterDedup(t *testing.T) {
	svc, mock := newMockService(t)
	const tenantID int64 = 7
	expectDispatchGates(mock, tenantID)
	ids := make([]int64, 0, 52)
	for id := int64(1); id <= 51; id++ {
		ids = append(ids, id)
	}
	ids = append(ids, 1)

	_, err := svc.BatchDispatch(BatchDispatchInput{TenantID: tenantID, ArticleIDs: ids, SiteIDs: []int64{11}})
	if err == nil || !strings.Contains(err.Error(), "50") {
		t.Fatalf("err=%v, want 50 article limit", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestBatchDispatchRecordsBadArticleAndContinues(t *testing.T) {
	svc, mock := newMockService(t)
	const tenantID int64 = 7
	expectDispatchGates(mock, tenantID)
	expectMissingArticle(mock)
	expectArticle(mock, tenantID, 102, "正常文章")
	expectSite(mock, tenantID, 11, "站点甲")
	expectNoDuplicateAndCreate(mock, 1002)

	res, err := svc.BatchDispatch(BatchDispatchInput{
		TenantID: tenantID, ArticleIDs: []int64{999, 102}, SiteIDs: []int64{11},
	})
	if err != nil {
		t.Fatalf("BatchDispatch: %v", err)
	}
	if len(res.Created) != 1 || res.Created[0].ArticleID != 102 {
		t.Fatalf("created=%+v", res.Created)
	}
	if len(res.Skipped) != 1 || res.Skipped[0].ArticleID != 999 ||
		!strings.Contains(res.Skipped[0].Reasons[0], "不存在或无权访问") {
		t.Fatalf("skipped=%+v", res.Skipped)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestBatchDispatchRecordsEmptyTitleAsArticleSkip(t *testing.T) {
	svc, mock := newMockService(t)
	const tenantID int64 = 7
	expectDispatchGates(mock, tenantID)
	expectArticle(mock, tenantID, 101, "   ")

	res, err := svc.BatchDispatch(BatchDispatchInput{
		TenantID: tenantID, ArticleIDs: []int64{101}, SiteIDs: []int64{11},
	})
	if err != nil {
		t.Fatalf("BatchDispatch: %v", err)
	}
	if len(res.Created) != 0 || len(res.Skipped) != 1 || res.Skipped[0].ArticleID != 101 ||
		!strings.Contains(res.Skipped[0].Reasons[0], "标题为空") {
		t.Fatalf("result=%+v", res)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestWebhookSavePreservesCMSCategory(t *testing.T) {
	svc, mock := newMockService(t)
	mock.ExpectQuery("SELECT .* FROM `custom_site_configs`").
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "tenant_id", "name", "site_type", "publish_status", "image_mode", "enabled",
			"wh_url", "wh_format", "wh_timeout_sec", "cms_category_id", "cms_category_name",
		}).AddRow(11, 7, "Webhook", TypeWebhook, "publish", "upload", 1,
			"https://example.com/hook", "html", 15, "old", "旧栏目"))
	mock.ExpectExec("UPDATE `custom_site_configs`").WillReturnResult(sqlmock.NewResult(0, 1))

	site, err := svc.Save(SaveInput{
		ID: 11, TenantID: 7, UserID: 9, Name: "Webhook", SiteType: TypeWebhook,
		PublishStatus: "publish", ImageMode: "upload", WHURL: "https://example.com/hook",
		WHFormat: "html", WHTimeoutSec: 15,
		CMSCategoryID: " news ", CMSCategoryName: " 新闻栏目 ",
	})
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	if site.CMSCategoryID != "news" || site.CMSCategoryName != "新闻栏目" {
		t.Fatalf("webhook category was not preserved: %+v", site)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestWebhookTestConnectionCategories(t *testing.T) {
	for _, tc := range []struct {
		name           string
		response       string
		wantCategories int
		wantDetail     string
	}{
		{
			name:           "remote returns categories",
			response:       `{"ok":true,"categories":[{"id":"news","name":"新闻"},{"id":"tech","name":"科技"}]}`,
			wantCategories: 2,
			wantDetail:     ",拉取到 2 个栏目,可回「编辑」里选择默认栏目",
		},
		{
			name:           "ordinary webhook",
			response:       `{"ok":true}`,
			wantCategories: 0,
			wantDetail:     "接收端连通,签名校验通过",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			oldOptions := customSiteHTTPOptions
			customSiteHTTPOptions.AllowedHosts = []string{"127.0.0.1"}
			customSiteHTTPOptions.DialContext = func(context.Context, string, string) (net.Conn, error) {
				client, server := net.Pipe()
				go func() {
					defer server.Close()
					req, err := httpReadRequest(server)
					if err != nil {
						return
					}
					_ = req.Body.Close()
					_, _ = fmt.Fprintf(server,
						"HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s",
						len(tc.response), tc.response)
				}()
				return client, nil
			}
			defer func() { customSiteHTTPOptions = oldOptions }()

			svc, mock := newMockService(t)
			ciphertext, err := svc.cipher.EncryptWithAAD([]byte("secret"), []byte(cipherAAD))
			if err != nil {
				t.Fatal(err)
			}
			mock.ExpectQuery("SELECT .* FROM `custom_site_configs`").
				WillReturnRows(sqlmock.NewRows([]string{
					"id", "tenant_id", "name", "site_type", "wh_url", "wh_secret_cipher", "wh_timeout_sec",
				}).AddRow(11, 7, "Webhook", TypeWebhook, "http://127.0.0.1/hook", ciphertext, 5))
			mock.ExpectExec("UPDATE `custom_site_configs`").WillReturnResult(sqlmock.NewResult(0, 1))

			res, err := svc.TestConnection(context.Background(), 7, 11)
			if err != nil {
				t.Fatalf("TestConnection: %v", err)
			}
			if !res.OK || len(res.CMSCategories) != tc.wantCategories {
				t.Fatalf("result=%+v", res)
			}
			if tc.wantCategories == 0 {
				if res.Detail != tc.wantDetail {
					t.Fatalf("detail=%q, want exact %q", res.Detail, tc.wantDetail)
				}
			} else if !strings.Contains(res.Detail, tc.wantDetail) {
				t.Fatalf("detail=%q, want suffix %q", res.Detail, tc.wantDetail)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func httpReadRequest(conn net.Conn) (*http.Request, error) {
	req, err := http.ReadRequest(bufio.NewReader(conn))
	if err != nil {
		return nil, err
	}
	_, err = io.Copy(io.Discard, req.Body)
	return req, err
}

func TestDispatchSkipSingleArticleJSONRemainsCompatible(t *testing.T) {
	raw, err := json.Marshal(DispatchSkip{SiteID: 11, SiteName: "站点", Reasons: []string{"原因"}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "article_id") || strings.Contains(string(raw), "article_title") {
		t.Fatalf("single-article JSON unexpectedly includes batch fields: %s", raw)
	}
}

func TestBatchDispatchRequiresSites(t *testing.T) {
	svc, mock := newMockService(t)
	expectDispatchGates(mock, 7)
	_, err := svc.BatchDispatch(BatchDispatchInput{TenantID: 7, ArticleIDs: []int64{1}})
	if err == nil || !strings.Contains(err.Error(), "site_ids") {
		t.Fatalf("err=%v, want site_ids validation", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
