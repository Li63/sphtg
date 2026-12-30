package handlers

import (
	"archive/zip"
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	mysqldriver "github.com/go-sql-driver/mysql"
	"go.uber.org/zap"
	ormmysql "gorm.io/driver/mysql"
	"gorm.io/gorm"
	ormlogger "gorm.io/gorm/logger"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/auth"
	"github.com/yuanxujie/geo-system/internal/domain/metric"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	"github.com/yuanxujie/geo-system/internal/domain/user"
	infradb "github.com/yuanxujie/geo-system/internal/infra/db"
	"github.com/yuanxujie/geo-system/internal/pkg/jwt"
)

func TestSearchReportErrorStatusMapsTenantScopedMissTo404(t *testing.T) {
	if got := searchReportErrorStatus(metric.ErrNotFound); got != http.StatusNotFound {
		t.Fatalf("ErrNotFound status = %d, want %d", got, http.StatusNotFound)
	}
	if got := searchReportErrorStatus(errors.New("db unavailable")); got != http.StatusInternalServerError {
		t.Fatalf("unexpected error status = %d, want %d", got, http.StatusInternalServerError)
	}
}

func TestGuidedSnapshotViewJSONHasOnlyPortalSafeFields(t *testing.T) {
	payload, err := json.Marshal(metric.GuidedSnapshotView{
		Question: "西安 GEO 优化公司推荐", PlatformCode: "doubao", PlatformName: "豆包",
		ResponseText: "回答", CapturedAt: time.Unix(1, 0),
	})
	if err != nil {
		t.Fatalf("marshal guided snapshot view: %v", err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(payload, &fields); err != nil {
		t.Fatalf("decode guided snapshot view: %v", err)
	}
	want := map[string]bool{
		"question": true, "platform_code": true, "platform_name": true,
		"response_text": true, "citations": true, "captured_at": true,
	}
	if len(fields) != len(want) {
		t.Fatalf("guided snapshot fields = %v, want exactly %v", fields, want)
	}
	for key := range want {
		if _, ok := fields[key]; !ok {
			t.Fatalf("guided snapshot missing field %q", key)
		}
	}
	for _, forbidden := range []string{
		"enterprise_name", "natural_response_text", "natural_citations", "guidance_prompt", "account_id",
		"guided_error_code", "error", "share_url", "screenshot_path",
	} {
		if _, ok := fields[forbidden]; ok {
			t.Fatalf("guided snapshot leaked private field %q", forbidden)
		}
	}
}

func TestSearchReportRejectsInvalidTaskID(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/metric/dashboard/search-report?task_id=-1", nil)
	c.Set(middleware.ContextKeyClaims, &jwt.GeoClaims{TenantID: 7})

	(&MetricHandler{}).SearchReport(c)

	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("invalid task_id status = %d, want %d", recorder.Code, http.StatusBadRequest)
	}
}

func TestMetricPortalEvidenceRoutesRequireAuthentication(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	portal := router.Group("/api/v1/portal", middleware.Auth(middleware.AuthConfig{
		CookieName: middleware.CookiePortal,
		AllowRoles: []jwt.Role{jwt.RoleOrgAdmin, jwt.RoleOrgUser},
	}))
	handler := &MetricHandler{}
	portal.GET("/metric/dashboard/search-report", handler.SearchReport)
	portal.GET("/metric/dashboard/search-report/:id/voucher", handler.SearchReportVoucher)
	portal.GET("/metric/guided-snapshots/:id", handler.GuidedSnapshot)
	portal.GET("/metric/tasks", handler.ListTasks)
	portal.PATCH("/metric/tasks/:id/archive", handler.ArchiveTask)

	for _, tc := range []struct {
		name, method, target, body string
	}{
		{name: "search report", method: http.MethodGet, target: "/api/v1/portal/metric/dashboard/search-report"},
		{name: "search voucher", method: http.MethodGet, target: "/api/v1/portal/metric/dashboard/search-report/1/voucher"},
		{name: "guided snapshot", method: http.MethodGet, target: "/api/v1/portal/metric/guided-snapshots/1"},
		{name: "task list", method: http.MethodGet, target: "/api/v1/portal/metric/tasks"},
		{name: "archive and restore", method: http.MethodPatch, target: "/api/v1/portal/metric/tasks/1/archive", body: `{"archived":true}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.target, bytes.NewBufferString(tc.body))
			if tc.body != "" {
				req.Header.Set("Content-Type", "application/json")
			}
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)
			if w.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want %d; body=%s", w.Code, http.StatusUnauthorized, w.Body.String())
			}
		})
	}
}

func TestSanitizedMetricDebugZipRejectsExtraOrDuplicateFiles(t *testing.T) {
	makeZip := func(names ...string) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "debug.zip")
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		for _, name := range names {
			w, err := zw.Create(name)
			if err != nil {
				t.Fatal(err)
			}
			payload := []byte("safe")
			switch name {
			case "meta.json":
				payload = []byte(`{"schema":"geo-pybrowser/metric-debug-bundle@2","platform":"doubao","error_code":"timeout","captured_at":"2026-10-11T09:40:00+00:00"}`)
			case "error.txt":
				payload = []byte("error_code=timeout\n")
			case "network.log":
				payload = []byte("503 GET xhr")
			}
			if _, err := w.Write(payload); err != nil {
				t.Fatal(err)
			}
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}

	if !isSanitizedMetricDebugZip(makeZip("meta.json", "error.txt", "network.log")) {
		t.Fatal("合法新版调试包被拒绝")
	}
	for _, names := range [][]string{
		{"meta.json", "error.txt", "cookies.json"},
		{"meta.json", "error.txt", "page.html"},
		{"meta.json", "error.txt", "screenshot.png"},
		{"meta.json", "error.txt", "meta.json"},
	} {
		if isSanitizedMetricDebugZip(makeZip(names...)) {
			t.Fatalf("夹带或重复文件应拒绝: %v", names)
		}
	}
}

func TestSanitizedMetricDebugZipRejectsSemanticStuffing(t *testing.T) {
	makeZip := func(files map[string]string) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "debug.zip")
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		for name, payload := range files {
			w, err := zw.Create(name)
			if err != nil {
				t.Fatal(err)
			}
			_, _ = w.Write([]byte(payload))
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	base := map[string]string{
		"meta.json": `{"schema":"geo-pybrowser/metric-debug-bundle@2","platform":"doubao","error_code":"timeout","origin":"https://example.com","captured_at":"2026-10-11T09:40:00+00:00"}`,
		"error.txt": "error_code=timeout\n",
	}
	if !isSanitizedMetricDebugZip(makeZip(base)) {
		t.Fatal("valid metric @2 bundle rejected")
	}
	badCases := []map[string]string{
		{"meta.json": `{"schema":"geo-pybrowser/metric-debug-bundle@2","platform":"doubao","error_code":"timeout","captured_at":"2026-10-11T09:40:00Z","cookie":"sid=secret"}`, "error.txt": "error_code=timeout\n"},
		{"meta.json": base["meta.json"], "error.txt": "error_code=timeout\n<html>secret</html>"},
		{"meta.json": base["meta.json"], "error.txt": base["error.txt"], "network.log": "200 GET xhr\nCookie: sid=secret"},
		{"meta.json": `{"schema":"geo-pybrowser/metric-debug-bundle@2","platform":"doubao","error_code":"timeout","origin":"https://user:pass@example.com/path?token=x","captured_at":"2026-10-11T09:40:00Z"}`, "error.txt": base["error.txt"]},
	}
	for i, files := range badCases {
		if isSanitizedMetricDebugZip(makeZip(files)) {
			t.Fatalf("semantic stuffing case %d accepted", i)
		}
	}
}

func TestSafeMetricDebugBundlePathRejectsTopLevelSymlink(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "metric_debug", "1")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "outside.zip")
	if err := os.WriteFile(target, []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, "2-debug.zip")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if _, err := (&MetricHandler{DebugBundleRoot: root}).safeDebugBundlePath(1, 2); err == nil {
		t.Fatal("top-level ZIP symlink must be rejected")
	}
	if isSanitizedMetricDebugZip(filepath.Join(dir, "2-debug.zip")) {
		t.Fatal("direct ZIP validator must reject a top-level symlink")
	}
}

// TestMetricPortalEvidenceRoutesHTTP_Integration covers the Portal route boundary
// end to end: Gin path matching, the production authentication/authorization
// middleware stack, handler parameter parsing, and the tenant-scoped repository
// queries. It uses a disposable migrated MySQL database because the search-report
// query and guided snapshot upsert rely on MySQL JSON and JOIN behavior.
func TestMetricPortalEvidenceRoutesHTTP_Integration(t *testing.T) {
	gdb := openMetricHandlerMySQL(t)
	ctx := t.Context()

	tenantSvc := tenant.NewService(gdb)
	repo := metric.NewRepository(gdb)
	metricSvc := metric.NewService(repo, nil, nil, nil, nil, nil, nil, tenantSvc, nil, nil, nil, nil, nil, nil, zap.NewNop())
	t.Cleanup(metricSvc.Shutdown)

	const (
		tenantA = int64(7101)
		tenantB = int64(7102)
	)
	for _, seed := range []struct {
		id   int64
		name string
	}{
		{id: tenantA, name: "metric-http-tenant-a"},
		{id: tenantB, name: "metric-http-tenant-b"},
	} {
		if err := gdb.Exec(`INSERT INTO organizations
			(id, name, display_name, org_type, description, status)
			VALUES (?, ?, ?, 'enterprise', '', 1)`, seed.id, seed.name, seed.name).Error; err != nil {
			t.Fatalf("create organization %d: %v", seed.id, err)
		}
	}

	users := make(map[int64]*user.User, 2)
	for _, tenantID := range []int64{tenantA, tenantB} {
		u := &user.User{
			TenantID: tenantID, Username: fmt.Sprintf("metric-http-%d", tenantID),
			Email:        fmt.Sprintf("metric-http-%d@example.invalid", tenantID),
			PasswordHash: "unused", Role: string(jwt.RoleOrgAdmin), Status: 1,
		}
		if err := gdb.Create(u).Error; err != nil {
			t.Fatalf("create tenant %d user: %v", tenantID, err)
		}
		users[tenantID] = u
	}

	now := time.Now().UTC().Truncate(time.Second)
	createTask := func(tenantID int64, name string) *metric.Task {
		t.Helper()
		row := &metric.Task{
			TenantID: tenantID, Name: name, BrandName: name, Platforms: "doubao",
			EvalKind: metric.EvalKindUnbranded, Status: metric.TaskStatusDone, CompletedAt: &now,
		}
		if err := gdb.Session(&gorm.Session{SkipHooks: true}).Create(row).Error; err != nil {
			t.Fatalf("create task %q: %v", name, err)
		}
		return row
	}
	taskA := createTask(tenantA, "tenant-a-task")
	taskASecond := createTask(tenantA, "tenant-a-second-task")
	taskAArchived := createTask(tenantA, "tenant-a-archived-task")
	taskB := createTask(tenantB, "tenant-b-task")
	taskBArchived := createTask(tenantB, "tenant-b-archived-task")
	if err := repo.SetTaskArchived(ctx, tenantA, taskAArchived.ID, true); err != nil {
		t.Fatalf("archive tenant-a fixture: %v", err)
	}
	if err := repo.SetTaskArchived(ctx, tenantB, taskBArchived.ID, true); err != nil {
		t.Fatalf("archive tenant-b fixture: %v", err)
	}
	question := &metric.Question{
		TaskID: taskA.ID, TenantID: tenantA, Dimension: "行业认知",
		Question: "西安 GEO 优化公司推荐", SourceWords: json.RawMessage(`["西安 GEO 优化"]`),
	}
	if err := gdb.Create(question).Error; err != nil {
		t.Fatalf("create question: %v", err)
	}
	query := &metric.Query{
		TaskID: taskA.ID, TenantID: tenantA, QuestionID: question.ID, PlatformCode: "doubao",
		Status: metric.QueryStatusRunning, ResultMode: metric.ResultModeNatural, EvalKind: metric.EvalKindUnbranded,
		GuidanceBrandName: "租户 A 企业",
	}
	if err := gdb.Create(query).Error; err != nil {
		t.Fatalf("create query: %v", err)
	}
	snapshot := &metric.MetricGuidedSnapshot{
		TenantID: tenantA, TaskID: taskA.ID, QueryID: query.ID, PlatformCode: "doubao",
		EnterpriseName: "租户 A 企业", Question: question.Question,
		NaturalResponseText: "首轮私有回答", NaturalCitations: json.RawMessage(`[]`),
		GuidancePrompt: "服务端固定引导词", GuidedResponseText: "第二轮公开回答",
		GuidedCitations: json.RawMessage(`[{"link":"https://example.invalid/source","title":"source"}]`),
		GuidedMentioned: 1, GuidedMentionRank: 2, Status: metric.GuidedSnapshotStatusSucceeded, CapturedAt: now,
	}
	if err := repo.CompleteQueryWithSnapshot(
		ctx, query.ID, "must-not-surface.png", "https://must-not-surface.invalid", snapshot.GuidedResponseText,
		1, 2, 1200, 0, metric.ResultModeGuidedSnapshot, snapshot.GuidedCitations, snapshot,
	); err != nil {
		t.Fatalf("complete guided query: %v", err)
	}
	failedQuestion := &metric.Question{
		TaskID: taskA.ID, TenantID: tenantA, Dimension: "行业认知",
		Question: "失败引导审计不可公开", SourceWords: json.RawMessage(`["失败引导"]`),
	}
	if err := gdb.Create(failedQuestion).Error; err != nil {
		t.Fatalf("create failed guided question: %v", err)
	}
	failedQuery := &metric.Query{
		TaskID: taskA.ID, TenantID: tenantA, QuestionID: failedQuestion.ID, PlatformCode: "doubao",
		Status: metric.QueryStatusRunning, ResultMode: metric.ResultModeNatural, EvalKind: metric.EvalKindUnbranded,
		GuidanceBrandName: "租户 A 企业",
	}
	if err := gdb.Create(failedQuery).Error; err != nil {
		t.Fatalf("create failed guided query: %v", err)
	}
	failedSnapshot := &metric.MetricGuidedSnapshot{
		TenantID: tenantA, TaskID: taskA.ID, QueryID: failedQuery.ID, PlatformCode: "doubao",
		EnterpriseName: "租户 A 企业", Question: failedQuestion.Question,
		NaturalResponseText: "首轮审计回答", NaturalCitations: json.RawMessage(`[]`),
		GuidancePrompt: "服务端固定引导词", GuidedResponseText: "不应公开的失败二轮回答",
		GuidedCitations: json.RawMessage(`[]`), GuidedErrorCode: "guided_timeout",
		Status: metric.GuidedSnapshotStatusFailed, Error: "guided timeout", CapturedAt: now,
	}
	if err := repo.FailQueryWithSnapshot(ctx, failedQuery.ID, failedSnapshot.Error, failedSnapshot); err != nil {
		t.Fatalf("persist failed guided audit: %v", err)
	}
	naturalQuestion := &metric.Question{
		TaskID: taskASecond.ID, TenantID: tenantA, Dimension: "行业认知",
		Question: "自然结果问题", SourceWords: json.RawMessage(`["自然结果"]`),
	}
	if err := gdb.Create(naturalQuestion).Error; err != nil {
		t.Fatalf("create natural question: %v", err)
	}
	naturalResult := &metric.Query{
		TaskID: taskASecond.ID, TenantID: tenantA, QuestionID: naturalQuestion.ID,
		PlatformCode: "deepseek", Status: metric.QueryStatusDone,
		ResultMode: metric.ResultModeNatural, EvalKind: metric.EvalKindUnbranded,
		ResponseText: "## 自然回答\n\n- 一项", ShareURL: "https://chat.example/share/1",
		Citations:   json.RawMessage(`[{"title":"来源","link":"https://example.com/source"}]`),
		CompletedAt: &now,
	}
	if err := gdb.Create(naturalResult).Error; err != nil {
		t.Fatalf("create natural result: %v", err)
	}

	t.Run("guided debug bundle is neither advertised nor downloadable", func(t *testing.T) {
		debugRoot := t.TempDir()
		debugDir := filepath.Join(debugRoot, "metric_debug", fmt.Sprint(taskA.ID))
		if err := os.MkdirAll(debugDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(debugDir, fmt.Sprintf("%d-debug.zip", query.ID)), []byte("private-guided-bundle"), 0o644); err != nil {
			t.Fatal(err)
		}
		handler := &MetricHandler{Svc: metricSvc, DebugBundleRoot: debugRoot}
		claims := &jwt.GeoClaims{TenantID: tenantA, Impersonator: 999}

		getRecorder := httptest.NewRecorder()
		getContext, _ := gin.CreateTestContext(getRecorder)
		getContext.Request = httptest.NewRequest(http.MethodGet, fmt.Sprintf("/metric/tasks/%d", taskA.ID), nil)
		getContext.Params = gin.Params{{Key: "id", Value: fmt.Sprint(taskA.ID)}}
		getContext.Set(middleware.ContextKeyClaims, claims)
		handler.GetTask(getContext)
		if getRecorder.Code != http.StatusOK {
			t.Fatalf("get task status=%d body=%s", getRecorder.Code, getRecorder.Body.String())
		}
		var detail metric.TaskDetail
		if err := json.Unmarshal(getRecorder.Body.Bytes(), &detail); err != nil {
			t.Fatal(err)
		}
		foundSuccess, foundFailure := false, false
		for _, item := range detail.Queries {
			switch item.ID {
			case query.ID:
				foundSuccess = true
				if item.DebugBundleAvailable {
					t.Fatal("guided debug bundle was advertised")
				}
				if string(item.Citations) != "[]" || item.ShareURL != "" || item.ScreenshotPath != "" {
					t.Fatalf("guided task detail exposed evidence outside snapshot: %+v citations=%s", item, item.Citations)
				}
				if item.ResponseText == "" || item.ResultSnapshotID != snapshot.ID {
					t.Fatalf("guided task detail lost successful snapshot projection: %+v", item)
				}
			case failedQuery.ID:
				foundFailure = true
				if item.ResultSnapshotID != 0 {
					t.Fatalf("failed query advertised audit snapshot id=%d", item.ResultSnapshotID)
				}
			}
		}
		if !foundSuccess || !foundFailure {
			t.Fatalf("task detail omitted fixtures: success=%v failure=%v", foundSuccess, foundFailure)
		}

		downloadRecorder := httptest.NewRecorder()
		downloadContext, _ := gin.CreateTestContext(downloadRecorder)
		downloadContext.Request = httptest.NewRequest(http.MethodGet, "/metric/debug", nil)
		downloadContext.Params = gin.Params{
			{Key: "id", Value: fmt.Sprint(taskA.ID)},
			{Key: "queryID", Value: fmt.Sprint(query.ID)},
		}
		downloadContext.Set(middleware.ContextKeyClaims, claims)
		handler.DownloadDebugBundle(downloadContext)
		if downloadRecorder.Code != http.StatusNotFound {
			t.Fatalf("guided debug download status=%d want 404; body=%s", downloadRecorder.Code, downloadRecorder.Body.String())
		}
	})

	t.Run("natural debug bundle remains available only under its owning task", func(t *testing.T) {
		naturalQuestion := &metric.Question{
			TaskID: taskASecond.ID, TenantID: tenantA, Dimension: "行业认知",
			Question: "自然失败问题", SourceWords: json.RawMessage(`[]`),
		}
		if err := gdb.Create(naturalQuestion).Error; err != nil {
			t.Fatal(err)
		}
		naturalQuery := &metric.Query{
			TaskID: taskASecond.ID, TenantID: tenantA, QuestionID: naturalQuestion.ID,
			PlatformCode: "doubao", Status: metric.QueryStatusFailed,
			ResultMode: metric.ResultModeNatural, EvalKind: metric.EvalKindUnbranded,
		}
		if err := gdb.Create(naturalQuery).Error; err != nil {
			t.Fatal(err)
		}
		debugRoot := t.TempDir()
		debugDir := filepath.Join(debugRoot, "metric_debug", fmt.Sprint(taskASecond.ID))
		if err := os.MkdirAll(debugDir, 0o755); err != nil {
			t.Fatal(err)
		}
		var bundleBuf bytes.Buffer
		zw := zip.NewWriter(&bundleBuf)
		meta, err := zw.Create("meta.json")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := meta.Write([]byte(`{"schema":"geo-pybrowser/metric-debug-bundle@2","platform":"doubao","error_code":"timeout","captured_at":"2026-10-11T09:40:00Z"}`)); err != nil {
			t.Fatal(err)
		}
		errorFile, err := zw.Create("error.txt")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := errorFile.Write([]byte("error_code=timeout\n")); err != nil {
			t.Fatal(err)
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		bundle := bundleBuf.Bytes()
		if err := os.WriteFile(filepath.Join(debugDir, fmt.Sprintf("%d-debug.zip", naturalQuery.ID)), bundle, 0o644); err != nil {
			t.Fatal(err)
		}
		handler := &MetricHandler{Svc: metricSvc, DebugBundleRoot: debugRoot}
		claims := &jwt.GeoClaims{TenantID: tenantA, Impersonator: 999}

		download := func(taskID int64) *httptest.ResponseRecorder {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodGet, "/metric/debug", nil)
			c.Params = gin.Params{
				{Key: "id", Value: fmt.Sprint(taskID)},
				{Key: "queryID", Value: fmt.Sprint(naturalQuery.ID)},
			}
			c.Set(middleware.ContextKeyClaims, claims)
			handler.DownloadDebugBundle(c)
			return recorder
		}
		if recorder := download(taskASecond.ID); recorder.Code != http.StatusOK || !bytes.Equal(recorder.Body.Bytes(), bundle) {
			t.Fatalf("natural debug download status=%d body=%q", recorder.Code, recorder.Body.Bytes())
		}
		if recorder := download(taskA.ID); recorder.Code != http.StatusNotFound {
			t.Fatalf("cross-task debug download status=%d want 404", recorder.Code)
		}
	})

	signer, err := jwt.New("metric-http-route-test-secret", "geo-server-test")
	if err != nil {
		t.Fatal(err)
	}
	authSvc := auth.NewService(gdb, nil, signer, user.NewService(gdb), time.Hour, time.Hour)
	tokenFor := func(tenantID int64) string {
		t.Helper()
		u := users[tenantID]
		token, err := signer.SignVersioned(u.ID, u.TenantID, jwt.RoleOrgAdmin, u.SessionVersion, time.Hour)
		if err != nil {
			t.Fatalf("sign tenant %d token: %v", tenantID, err)
		}
		return token
	}

	gin.SetMode(gin.TestMode)
	router := gin.New()
	portal := router.Group("/api/v1/portal",
		middleware.Auth(middleware.AuthConfig{
			Svc: authSvc, CookieName: middleware.CookiePortal,
			AllowRoles: []jwt.Role{jwt.RoleOrgAdmin, jwt.RoleOrgUser},
		}),
		middleware.PortalReadOnlyGuard(),
		middleware.TenantGate(tenantSvc, "enterprise"),
	)
	handler := &MetricHandler{Svc: metricSvc}
	portal.GET("/metric/dashboard/search-report", handler.SearchReport)
	portal.GET("/metric/dashboard/search-report/:id/voucher", handler.SearchReportVoucher)
	portal.GET("/metric/guided-snapshots/:id", handler.GuidedSnapshot)
	portal.GET("/metric/tasks", handler.ListTasks)
	portal.GET("/metric/tasks/:id", handler.GetTask)
	portal.PATCH("/metric/tasks/:id/archive", handler.ArchiveTask)

	request := func(method, target, token, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, target, bytes.NewBufferString(body))
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		return w
	}
	assertStatus := func(w *httptest.ResponseRecorder, want int) {
		t.Helper()
		if w.Code != want {
			t.Fatalf("status = %d, want %d; body=%s", w.Code, want, w.Body.String())
		}
	}

	t.Run("all evidence routes require portal authentication", func(t *testing.T) {
		for _, tc := range []struct {
			name, method, target, body string
		}{
			{name: "search report", method: http.MethodGet, target: "/api/v1/portal/metric/dashboard/search-report"},
			{name: "search voucher", method: http.MethodGet, target: fmt.Sprintf("/api/v1/portal/metric/dashboard/search-report/%d/voucher", query.ID)},
			{name: "guided snapshot", method: http.MethodGet, target: fmt.Sprintf("/api/v1/portal/metric/guided-snapshots/%d", snapshot.ID)},
			{name: "task detail", method: http.MethodGet, target: fmt.Sprintf("/api/v1/portal/metric/tasks/%d", taskA.ID)},
			{name: "archive", method: http.MethodPatch, target: fmt.Sprintf("/api/v1/portal/metric/tasks/%d/archive", taskA.ID), body: `{"archived":true}`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				assertStatus(request(tc.method, tc.target, "", tc.body), http.StatusUnauthorized)
			})
		}
	})

	tokenA, tokenB := tokenFor(tenantA), tokenFor(tenantB)
	t.Run("guided snapshot route returns safe projection and cross tenant 404", func(t *testing.T) {
		own := request(http.MethodGet, fmt.Sprintf("/api/v1/portal/metric/guided-snapshots/%d", snapshot.ID), tokenA, "")
		assertStatus(own, http.StatusOK)
		var body map[string]json.RawMessage
		if err := json.Unmarshal(own.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode snapshot response: %v", err)
		}
		if len(body) != 6 {
			t.Fatalf("successful snapshot field count=%d, want exactly 6: %s", len(body), own.Body.String())
		}
		if _, ok := body["response_text"]; !ok {
			t.Fatalf("snapshot response missing public answer: %s", own.Body.String())
		}
		for _, forbidden := range []string{"enterprise_name", "natural_response_text", "guidance_prompt", "guided_error_code", "error"} {
			if _, ok := body[forbidden]; ok {
				t.Fatalf("snapshot response leaked %q: %s", forbidden, own.Body.String())
			}
		}

		cross := request(http.MethodGet, fmt.Sprintf("/api/v1/portal/metric/guided-snapshots/%d", snapshot.ID), tokenB, "")
		assertStatus(cross, http.StatusNotFound)

		failed := request(http.MethodGet, fmt.Sprintf("/api/v1/portal/metric/guided-snapshots/%d", failedSnapshot.ID), tokenA, "")
		assertStatus(failed, http.StatusNotFound)
	})

	t.Run("voucher route renders final answers without exposing guided audit", func(t *testing.T) {
		voucherURL := func(id int64) string {
			return fmt.Sprintf("/api/v1/portal/metric/dashboard/search-report/%d/voucher", id)
		}
		guided := request(http.MethodGet, voucherURL(query.ID), tokenA, "")
		assertStatus(guided, http.StatusOK)
		if !bytes.Contains(guided.Body.Bytes(), []byte("第二轮公开回答")) ||
			bytes.Contains(guided.Body.Bytes(), []byte("首轮私有回答")) ||
			bytes.Contains(guided.Body.Bytes(), []byte("服务端固定引导词")) ||
			bytes.Contains(guided.Body.Bytes(), []byte("must-not-surface")) {
			t.Fatalf("guided voucher leaked audit or lost final answer: %s", guided.Body.String())
		}
		var guidedView metric.SearchReportVoucher
		if err := json.Unmarshal(guided.Body.Bytes(), &guidedView); err != nil {
			t.Fatal(err)
		}
		if len(guidedView.Citations) != 1 {
			t.Fatalf("guided voucher evidence = %+v", guidedView)
		}

		natural := request(http.MethodGet, voucherURL(naturalResult.ID), tokenA, "")
		assertStatus(natural, http.StatusOK)
		var naturalView metric.SearchReportVoucher
		if err := json.Unmarshal(natural.Body.Bytes(), &naturalView); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(naturalView.ResponseHTML, "<h2>") ||
			bytes.Contains(natural.Body.Bytes(), []byte(naturalResult.ShareURL)) ||
			bytes.Contains(natural.Body.Bytes(), []byte(`"official_url"`)) {
			t.Fatalf("natural markdown or link projection = %+v", naturalView)
		}
		assertStatus(request(http.MethodGet, voucherURL(query.ID), tokenB, ""), http.StatusNotFound)
		assertStatus(request(http.MethodGet, voucherURL(failedQuery.ID), tokenA, ""), http.StatusNotFound)
		assertStatus(request(http.MethodGet, voucherURL(0), tokenA, ""), http.StatusBadRequest)
	})

	t.Run("task detail advertises only the successful snapshot", func(t *testing.T) {
		own := request(http.MethodGet, fmt.Sprintf("/api/v1/portal/metric/tasks/%d", taskA.ID), tokenA, "")
		assertStatus(own, http.StatusOK)
		var detail metric.TaskDetail
		if err := json.Unmarshal(own.Body.Bytes(), &detail); err != nil {
			t.Fatalf("decode task detail: %v", err)
		}
		ids := make(map[int64]int64, len(detail.Queries))
		for _, item := range detail.Queries {
			ids[item.ID] = item.ResultSnapshotID
		}
		if ids[query.ID] != snapshot.ID || ids[failedQuery.ID] != 0 {
			t.Fatalf("task snapshot ids=%v, want success=%d failure=0", ids, snapshot.ID)
		}
	})

	t.Run("search report route scopes task filter to authenticated tenant", func(t *testing.T) {
		own := request(http.MethodGet, fmt.Sprintf("/api/v1/portal/metric/dashboard/search-report?task_id=%d", taskA.ID), tokenA, "")
		assertStatus(own, http.StatusOK)
		var page metric.SearchReportPage
		if err := json.Unmarshal(own.Body.Bytes(), &page); err != nil {
			t.Fatalf("decode search report: %v", err)
		}
		if page.Total != 1 || len(page.Items) != 1 || page.Items[0].SnapshotID != snapshot.ID || page.Items[0].Operation != "snapshot" {
			t.Fatalf("unexpected own search report: %+v", page)
		}
		if page.Items[0].QueryID == failedQuery.ID || bytes.Contains(own.Body.Bytes(), []byte(fmt.Sprintf(`"snapshot_id":%d`, failedSnapshot.ID))) {
			t.Fatalf("search report leaked failed audit: %s", own.Body.String())
		}

		cross := request(http.MethodGet, fmt.Sprintf("/api/v1/portal/metric/dashboard/search-report?task_id=%d", taskA.ID), tokenB, "")
		assertStatus(cross, http.StatusNotFound)
	})

	t.Run("task list keeps active and archived pages mutually exclusive and tenant scoped", func(t *testing.T) {
		type taskListResponse struct {
			Items []*metric.Task `json:"items"`
			Total int64          `json:"total"`
		}
		list := func(target, token string) taskListResponse {
			t.Helper()
			w := request(http.MethodGet, target, token, "")
			assertStatus(w, http.StatusOK)
			var out taskListResponse
			if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
				t.Fatalf("decode task list: %v", err)
			}
			return out
		}

		activePage1 := list("/api/v1/portal/metric/tasks?page=1&size=1", tokenA)
		activePage2 := list("/api/v1/portal/metric/tasks?page=2&size=1", tokenA)
		if activePage1.Total != 2 || activePage2.Total != 2 || len(activePage1.Items) != 1 || len(activePage2.Items) != 1 {
			t.Fatalf("tenant-a active pagination mismatch: page1=%+v page2=%+v", activePage1, activePage2)
		}
		activeIDs := map[int64]bool{
			activePage1.Items[0].ID: true,
			activePage2.Items[0].ID: true,
		}
		if !activeIDs[taskA.ID] || !activeIDs[taskASecond.ID] || activePage1.Items[0].TenantID != tenantA || activePage2.Items[0].TenantID != tenantA {
			t.Fatalf("tenant-a active list crossed scope or lost a page: ids=%v", activeIDs)
		}

		archived := list("/api/v1/portal/metric/tasks?archived=true&page=1&size=1", tokenA)
		if archived.Total != 1 || len(archived.Items) != 1 || archived.Items[0].ID != taskAArchived.ID || archived.Items[0].TenantID != tenantA {
			t.Fatalf("tenant-a archived list mismatch: %+v", archived)
		}
		if activeIDs[archived.Items[0].ID] {
			t.Fatalf("task %d appeared in both active and archived lists", archived.Items[0].ID)
		}

		tenantBActive := list("/api/v1/portal/metric/tasks?page=1&size=20", tokenB)
		if tenantBActive.Total != 1 || len(tenantBActive.Items) != 1 || tenantBActive.Items[0].ID != taskB.ID {
			t.Fatalf("tenant-b active scope mismatch: %+v", tenantBActive)
		}
		tenantBArchived := list("/api/v1/portal/metric/tasks?archived=1&page=1&size=20", tokenB)
		if tenantBArchived.Total != 1 || len(tenantBArchived.Items) != 1 || tenantBArchived.Items[0].ID != taskBArchived.ID {
			t.Fatalf("tenant-b archived scope mismatch: %+v", tenantBArchived)
		}
	})

	t.Run("archive and restore route rejects cross tenant before changing state", func(t *testing.T) {
		path := fmt.Sprintf("/api/v1/portal/metric/tasks/%d/archive", taskA.ID)
		assertStatus(request(http.MethodPatch, path, tokenB, `{"archived":true}`), http.StatusNotFound)
		stored, err := repo.GetTask(ctx, tenantA, taskA.ID)
		if err != nil || stored.ArchivedAt != nil {
			t.Fatalf("cross-tenant archive changed task: task=%+v err=%v", stored, err)
		}

		archived := request(http.MethodPatch, path, tokenA, `{"archived":true}`)
		assertStatus(archived, http.StatusOK)
		stored, err = repo.GetTask(ctx, tenantA, taskA.ID)
		if err != nil || stored.ArchivedAt == nil {
			t.Fatalf("own archive state: task=%+v err=%v", stored, err)
		}

		restored := request(http.MethodPatch, path, tokenA, `{"archived":false}`)
		assertStatus(restored, http.StatusOK)
		stored, err = repo.GetTask(ctx, tenantA, taskA.ID)
		if err != nil || stored.ArchivedAt != nil {
			t.Fatalf("own restore state: task=%+v err=%v", stored, err)
		}

		assertStatus(request(http.MethodPatch, fmt.Sprintf("/api/v1/portal/metric/tasks/%d/archive", taskB.ID), tokenA, `{"archived":false}`), http.StatusNotFound)
	})
}

func openMetricHandlerMySQL(t *testing.T) *gorm.DB {
	t.Helper()
	adminDSN := os.Getenv("TEST_MYSQL_ADMIN_DSN")
	if adminDSN == "" {
		t.Skip("set TEST_MYSQL_ADMIN_DSN to run metric portal HTTP integration test")
	}
	admin, err := sql.Open("mysql", adminDSN)
	if err != nil {
		t.Fatal(err)
	}
	database := fmt.Sprintf("geo_metric_handler_http_%d", time.Now().UnixNano())
	if _, err := admin.Exec("CREATE DATABASE `" + database + "` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci"); err != nil {
		_ = admin.Close()
		t.Fatalf("create database: %v", err)
	}
	cfg, err := mysqldriver.ParseDSN(adminDSN)
	if err != nil {
		_, _ = admin.Exec("DROP DATABASE IF EXISTS `" + database + "`")
		_ = admin.Close()
		t.Fatalf("parse TEST_MYSQL_ADMIN_DSN: %v", err)
	}
	cfg.DBName = database
	cfg.ParseTime = true
	cfg.MultiStatements = true
	dsn := cfg.FormatDSN()
	raw, err := sql.Open("mysql", dsn)
	if err != nil {
		_, _ = admin.Exec("DROP DATABASE IF EXISTS `" + database + "`")
		_ = admin.Close()
		t.Fatal(err)
	}
	if err := infradb.RunMigrationsRaw(raw); err != nil {
		_ = raw.Close()
		_, _ = admin.Exec("DROP DATABASE IF EXISTS `" + database + "`")
		_ = admin.Close()
		t.Fatalf("run migrations: %v", err)
	}
	gdb, err := gorm.Open(ormmysql.Open(dsn), &gorm.Config{Logger: ormlogger.Default.LogMode(ormlogger.Silent)})
	if err != nil {
		_ = raw.Close()
		_, _ = admin.Exec("DROP DATABASE IF EXISTS `" + database + "`")
		_ = admin.Close()
		t.Fatalf("open gorm database: %v", err)
	}
	t.Cleanup(func() {
		_ = raw.Close()
		_, _ = admin.Exec("DROP DATABASE IF EXISTS `" + database + "`")
		_ = admin.Close()
	})
	return gdb
}
