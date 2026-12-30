package selfmedia

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"
	"time"

	"go.uber.org/zap"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/domain/article"
	"github.com/yuanxujie/geo-system/internal/domain/browserengine"
	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
	"github.com/yuanxujie/geo-system/internal/domain/systemsettings"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	"github.com/yuanxujie/geo-system/internal/infra/pybrowser"
	"github.com/yuanxujie/geo-system/internal/pkg/crypto"
)

// TestDryRunAccountPublish_ServiceSafety exercises the public service method against
// a real transactional MySQL state and a fake pybrowser HTTP boundary. Run with:
//
//	GEO_TEST_MYSQL_DSN='...' go test ./internal/domain/selfmedia -run TestDryRunAccountPublish_ServiceSafety -v
func TestDryRunAccountPublish_ServiceSafety(t *testing.T) {
	dsn := os.Getenv("GEO_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("未设 GEO_TEST_MYSQL_DSN(真 MySQL),跳过集成测试")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatalf("连接测试 MySQL 失败: %v", err)
	}
	if err := db.AutoMigrate(
		&tenant.Organization{},
		&article.Article{},
		&platformaccount.Account{},
		&publish.Record{},
		&systemsettings.Setting{},
	); err != nil {
		t.Fatalf("AutoMigrate 失败: %v", err)
	}

	errRollback := errors.New("rollback dry-run safety test")
	err = db.Transaction(func(tx *gorm.DB) error {
		org := &tenant.Organization{
			Name:             "dry-run-service-safety",
			SelfmediaEnabled: 1,
			CertStatus:       tenant.CertStatusVerified,
		}
		if err := tx.Create(org).Error; err != nil {
			t.Fatalf("创建测试企业失败: %v", err)
		}

		cipher, err := crypto.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
		if err != nil {
			t.Fatalf("创建测试 cipher 失败: %v", err)
		}
		accounts := platformaccount.NewService(tx, cipher)
		accountID, err := accounts.CreateCredentialCandidateInTx(
			tx,
			org.ID,
			1,
			"csdn",
			"dry-run-csdn",
			platform.CookieBundle{
				SchemaVersion: 2,
				Domain:        ".csdn.net",
				PrimaryOrigin: "https://mp.csdn.net",
				Cookies: []platform.Cookie{{
					Name: "UserToken", Value: "test-only", Domain: ".csdn.net", Path: "/",
				}},
			},
			platformaccount.StatusHealthy,
			"test",
			"",
		)
		if err != nil {
			t.Fatalf("创建测试账号失败: %v", err)
		}
		art := &article.Article{
			SeqNo:     1,
			TenantID:  org.ID,
			Title:     "服务级安全 Dry Run 测试标题",
			Content:   "这是一段用于服务级安全回归的正文内容，长度足以通过平台规则校验，且不包含图片、占位符或任何外部资源。这里继续补充文字以满足正文长度下限。",
			ContentMD: "这是一段用于服务级安全回归的正文内容，长度足以通过平台规则校验，且不包含图片、占位符或任何外部资源。这里继续补充文字以满足正文长度下限。",
			Status:    article.StatusApproved,
		}
		if err := tx.Create(art).Error; err != nil {
			t.Fatalf("创建测试文章失败: %v", err)
		}

		publishedAt := time.Date(2026, 9, 29, 8, 30, 0, 0, time.Local)
		sentinel := &publish.Record{
			TenantID: org.ID, ArticleID: art.ID, PlatformCode: "csdn", AccountID: accountID,
			Status: publish.StatusSuccess, PlatformPostID: "existing-post", PublishedAt: &publishedAt,
		}
		if err := tx.Create(sentinel).Error; err != nil {
			t.Fatalf("创建哨兵发布记录失败: %v", err)
		}

		var mu sync.Mutex
		marker := "dry-run"
		requests := make([]pybrowser.PublishRequestDTO, 0, 2)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/healthz":
				w.WriteHeader(http.StatusOK)
			case "/v1/publish":
				var req pybrowser.PublishRequestDTO
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				mu.Lock()
				requests = append(requests, req)
				responseMarker := marker
				mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				result := pybrowser.PublishResultDTO{PlatformPostID: responseMarker}
				if responseMarker == "dry-run" {
					result.FormatValidation = &pybrowser.FormatValidationDTO{
						Strategy: "ckeditor_set_data", Capability: "rich",
						ExpectedStructure: map[string]int{"text_length": 64, "paragraph": 1},
						ActualStructure:   map[string]int{},
						TextCoverage:      0, FormatPreserved: false, Reason: "write_dispatched",
					}
				}
				_ = json.NewEncoder(w).Encode(result)
			default:
				http.NotFound(w, r)
			}
		}))
		defer server.Close()

		supervisor := pybrowser.New(pybrowser.Options{
			Enabled: true, ExternalURL: server.URL, ExternalToken: "test-token", Logger: zap.NewNop(),
		})
		client := pybrowser.NewClient(supervisor)
		settings := systemsettings.NewService(tx)
		svc := NewService(
			tx,
			nil,
			accounts,
			article.NewService(tx),
			tenant.NewService(tx),
			settings,
			nil,
			"",
			"",
			zap.NewNop(),
		)
		svc.SetEngineRouting(client, browserengine.NewResolver(settings, client))

		assertPersistentState := func(stage string) {
			t.Helper()
			var count int64
			if err := tx.Model(&publish.Record{}).
				Where("tenant_id = ? AND article_id = ?", org.ID, art.ID).
				Count(&count).Error; err != nil {
				t.Fatalf("%s:统计 publish_records 失败: %v", stage, err)
			}
			if count != 1 {
				t.Fatalf("%s:dry-run 创建了 publish_records,got=%d want=1", stage, count)
			}
			var gotArticle article.Article
			if err := tx.Select("id", "status").First(&gotArticle, art.ID).Error; err != nil {
				t.Fatalf("%s:读取文章失败: %v", stage, err)
			}
			if gotArticle.Status != article.StatusApproved {
				t.Fatalf("%s:文章状态被 dry-run 修改: %q", stage, gotArticle.Status)
			}
			var gotRecord publish.Record
			if err := tx.Select("id", "status", "published_at").First(&gotRecord, sentinel.ID).Error; err != nil {
				t.Fatalf("%s:读取哨兵记录失败: %v", stage, err)
			}
			if gotRecord.Status != publish.StatusSuccess || gotRecord.PublishedAt == nil || !gotRecord.PublishedAt.Equal(publishedAt) {
				t.Fatalf("%s:既有发布状态/published_at 被修改: status=%q published_at=%v", stage, gotRecord.Status, gotRecord.PublishedAt)
			}
		}

		input := DryRunInput{TenantID: org.ID, AccountID: accountID, ArticleID: art.ID}
		assertPersistentState("调用前")
		result, err := svc.DryRunAccountPublish(context.Background(), input)
		if err != nil {
			t.Fatalf("成功标记应通过 dry-run: %v", err)
		}
		if result == nil || !result.Validated {
			t.Fatalf("dry-run 成功结果未标记 validated: %+v", result)
		}
		assertPersistentState("成功调用后")

		mu.Lock()
		marker = "unexpected-post-id"
		mu.Unlock()
		if _, err := svc.DryRunAccountPublish(context.Background(), input); !errors.Is(err, platform.ErrUnknown) {
			t.Fatalf("非 dry-run 成功标记必须拒绝为 unknown,got=%v", err)
		}
		assertPersistentState("错误标记调用后")

		mu.Lock()
		defer mu.Unlock()
		if len(requests) != 2 {
			t.Fatalf("pybrowser 请求数=%d,want=2", len(requests))
		}
		for i, req := range requests {
			if !req.Opts.DryRun {
				t.Fatalf("请求%d 未被服务端强制 dry_run=true: %+v", i+1, req.Opts)
			}
			if req.Opts.RecordID != 0 {
				t.Fatalf("请求%d dry-run 不应绑定 publish_record: record_id=%d", i+1, req.Opts.RecordID)
			}
		}
		return errRollback
	})
	if err != nil && !errors.Is(err, errRollback) {
		t.Fatal(err)
	}
}
