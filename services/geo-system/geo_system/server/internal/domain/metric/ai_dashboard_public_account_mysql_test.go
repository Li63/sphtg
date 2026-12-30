package metric_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/yuanxujie/geo-system/internal/app/handlers"
	"github.com/yuanxujie/geo-system/internal/domain/metric"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
)

// TestPublicAIDashboardRedactsHistoricalPublicPoolArtifacts covers the actual
// MySQL join semantics used by buildAnswerDetails. In particular, the account
// ownership lookup must keep recognizing a public-pool account after soft
// deletion, while a tenant-owned account keeps its historical evidence.
func TestPublicAIDashboardRedactsHistoricalPublicPoolArtifacts(t *testing.T) {
	gdb := openGuidedMetricMySQL(t)
	ctx := context.Background()
	repo := metric.NewRepository(gdb)
	accounts := platformaccount.NewService(gdb, nil)
	svc := metric.NewService(repo, nil, nil, nil, accounts, nil, nil, nil, nil, nil, nil, nil, nil, nil, zap.NewNop())
	defer svc.Shutdown()

	const (
		tenantID = int64(4201)
		token    = "public-dashboard-redaction-token"
	)
	now := time.Now().UTC().Truncate(time.Second)
	if err := gdb.Exec(`INSERT INTO organizations
		(id, name, display_name, description, cert_status, cert_payload,
		 dashboard_enabled, dashboard_share_token, status)
		VALUES (?, ?, ?, '', 'verified', '{}', 1, ?, 1)`,
		tenantID, "dashboard-redaction-org", "看板脱敏企业", token).Error; err != nil {
		t.Fatalf("create organization: %v", err)
	}
	operatorOrg := &tenant.Organization{Name: "dashboard-operator-workspace", OrgType: "internal"}
	if err := gdb.Create(operatorOrg).Error; err != nil {
		t.Fatalf("create operator organization: %v", err)
	}

	publicAccount := &platformaccount.Account{
		TenantID: 0, PlatformCode: "doubao", AccountName: "PUBLIC-ACCOUNT-MUST-NOT-LEAK",
		LoginName: "public-login-must-not-leak", IsPublicPool: 1, CookiesCipher: "", Status: platformaccount.StatusHealthy,
	}
	privateAccount := &platformaccount.Account{
		TenantID: tenantID, PlatformCode: "deepseek", AccountName: "tenant-private-account",
		LoginName: "tenant-private-login", IsPublicPool: 0, CookiesCipher: "", Status: platformaccount.StatusHealthy,
	}
	operatorAccount := &platformaccount.Account{
		TenantID: operatorOrg.ID, PlatformCode: "kimi", AccountName: "OPERATOR-ACCOUNT-MUST-NOT-LEAK",
		LoginName: "operator-login-must-not-leak", Status: platformaccount.StatusHealthy,
	}
	if err := gdb.Create(publicAccount).Error; err != nil {
		t.Fatalf("create public account: %v", err)
	}
	if err := gdb.Create(privateAccount).Error; err != nil {
		t.Fatalf("create private account: %v", err)
	}
	if err := gdb.Create(operatorAccount).Error; err != nil {
		t.Fatalf("create operator account: %v", err)
	}

	task := &metric.Task{
		TenantID: tenantID, Name: "dashboard redaction", BrandName: "看板脱敏企业",
		Platforms: "doubao,deepseek", EvalKind: metric.EvalKindUnbranded,
		Status: metric.TaskStatusDone, CompletedAt: &now,
	}
	if err := gdb.Create(task).Error; err != nil {
		t.Fatalf("create task: %v", err)
	}
	createAnswer := func(question, platform string, accountID, proxyID int64, shareURL, screenshot string) {
		t.Helper()
		words, _ := json.Marshal([]string{question})
		q := &metric.Question{
			TaskID: task.ID, TenantID: tenantID, Dimension: "品牌认知",
			Question: question, SourceWords: words,
		}
		if err := gdb.Create(q).Error; err != nil {
			t.Fatalf("create question %q: %v", question, err)
		}
		query := &metric.Query{
			TaskID: task.ID, TenantID: tenantID, QuestionID: q.ID,
			PlatformCode: platform, AccountID: accountID, ProxyID: proxyID,
			Status: metric.QueryStatusDone, ResultMode: metric.ResultModeNatural,
			EvalKind: metric.EvalKindUnbranded, ResponseText: "真实回答",
			MentionedBrand: 1, ShareURL: shareURL, ScreenshotPath: screenshot,
			CompletedAt: &now,
		}
		if err := gdb.Create(query).Error; err != nil {
			t.Fatalf("create query %q: %v", question, err)
		}
	}

	const (
		publicQuestion  = "公共池回答"
		privateQuestion = "企业自有回答"
		operatorQuestion = "平台托管回答"
		publicShare     = "https://public-account-secret.invalid/thread"
		publicShot      = "public-account-secret/screenshot.png"
		privateShare    = "https://tenant-evidence.example/thread"
		privateShot     = "tenant-evidence/screenshot.png"
		operatorShare   = "https://operator-account-secret.invalid/thread"
		operatorShot    = "operator-account-secret/screenshot.png"
	)
	createAnswer(publicQuestion, "doubao", publicAccount.ID, 880001, publicShare, publicShot)
	createAnswer(privateQuestion, "deepseek", privateAccount.ID, 880002, privateShare, privateShot)
	createAnswer(operatorQuestion, "kimi", operatorAccount.ID, 880003, operatorShare, operatorShot)

	// Historical queries must remain classified by the real account row even
	// after the pool operator removes the account from active use.
	if err := gdb.Delete(publicAccount).Error; err != nil {
		t.Fatalf("soft delete public account: %v", err)
	}

	cached, err := svc.BuildAIDashboardCached(ctx, tenantID, 0)
	if err != nil {
		t.Fatalf("build cached dashboard: %v", err)
	}
	assertDashboardEvidence := func(t *testing.T, dashboard *metric.AIDashboard) {
		t.Helper()
		byQuestion := make(map[string]metric.AIAnswerDetail, len(dashboard.AnswerDetails))
		for _, detail := range dashboard.AnswerDetails {
			byQuestion[detail.Question] = detail
		}
		publicDetail, ok := byQuestion[publicQuestion]
		if !ok {
			t.Fatalf("public-pool answer missing: %+v", dashboard.AnswerDetails)
		}
		if publicDetail.ShareURL != "" || publicDetail.Screenshot != "" {
			t.Fatalf("public-pool browser evidence leaked: %+v", publicDetail)
		}
		operatorDetail, ok := byQuestion[operatorQuestion]
		if !ok || operatorDetail.ShareURL != "" || operatorDetail.Screenshot != "" {
			t.Fatalf("operator browser evidence leaked: %+v", operatorDetail)
		}
		privateDetail, ok := byQuestion[privateQuestion]
		if !ok {
			t.Fatalf("tenant-owned answer missing: %+v", dashboard.AnswerDetails)
		}
		if privateDetail.ShareURL != privateShare || privateDetail.Screenshot != privateShot {
			t.Fatalf("tenant-owned browser evidence changed: %+v", privateDetail)
		}
	}
	assertDashboardEvidence(t, cached)

	// A second call is a 90-second in-process cache hit. The cache itself must
	// contain only the redacted projection, not redact lazily in the handler.
	cachedAgain, err := svc.BuildAIDashboardCached(ctx, tenantID, 0)
	if err != nil {
		t.Fatalf("read cached dashboard: %v", err)
	}
	assertDashboardEvidence(t, cachedAgain)
	searchPage, err := svc.GetSearchReport(ctx, metric.SearchReportOpts{TenantID: tenantID, TaskID: task.ID})
	if err != nil {
		t.Fatalf("build search report: %v", err)
	}
	searchByQuestion := make(map[string]metric.SearchReportItem, len(searchPage.Items))
	for _, item := range searchPage.Items {
		searchByQuestion[item.Question] = item
	}
	if item := searchByQuestion[operatorQuestion]; item.ShareURL != "" || item.ScreenshotPath != "" || item.Operation != "" {
		t.Fatalf("search report leaked operator evidence: %+v", item)
	}
	if item := searchByQuestion[privateQuestion]; item.ShareURL != privateShare || item.ScreenshotPath != privateShot {
		t.Fatalf("search report lost tenant evidence: %+v", item)
	}
	rawDashboard, err := json.Marshal(cachedAgain)
	if err != nil {
		t.Fatalf("marshal cached dashboard: %v", err)
	}
	for _, forbidden := range [][]byte{
		[]byte(publicShare), []byte(publicShot), []byte(operatorShare), []byte(operatorShot),
		[]byte("PUBLIC-ACCOUNT-MUST-NOT-LEAK"), []byte("OPERATOR-ACCOUNT-MUST-NOT-LEAK"),
		[]byte("public-login-must-not-leak"), []byte(`"account_id"`), []byte(`"proxy_id"`),
	} {
		if bytes.Contains(rawDashboard, forbidden) {
			t.Fatalf("cached dashboard contains public account evidence %q: %s", forbidden, rawDashboard)
		}
	}

	// Exercise the unauthenticated dashboard-share boundary too: it serializes
	// the same cached object and must neither reintroduce nor expose identifiers.
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/public/ai-dashboard?code="+token, nil)
	tenantSvc := tenant.NewService(gdb)
	handler := &handlers.AIDashboardPublicHandler{
		Tenants: tenantSvc, Metric: svc,
		Fab: handlers.DashboardFabGate{Tenants: tenantSvc},
	}
	handler.Get(c)
	if recorder.Code != http.StatusOK {
		t.Fatalf("public dashboard status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	body := recorder.Body.Bytes()
	for _, forbidden := range [][]byte{
		[]byte(publicShare), []byte(publicShot), []byte(operatorShare), []byte(operatorShot),
		[]byte("PUBLIC-ACCOUNT-MUST-NOT-LEAK"), []byte("OPERATOR-ACCOUNT-MUST-NOT-LEAK"),
		[]byte("public-login-must-not-leak"), []byte(`"account_id"`), []byte(`"proxy_id"`),
	} {
		if bytes.Contains(body, forbidden) {
			t.Fatalf("public dashboard response contains public account evidence %q: %s", forbidden, body)
		}
	}
	if !bytes.Contains(body, []byte(privateShare)) || !bytes.Contains(body, []byte(privateShot)) {
		t.Fatalf("public dashboard response lost tenant-owned evidence: %s", body)
	}
	if cacheControl := recorder.Header().Get("Cache-Control"); cacheControl != "public, max-age=300" {
		t.Fatalf("Cache-Control=%q, want public, max-age=300", cacheControl)
	}
}
