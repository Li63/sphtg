package app

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/go-sql-driver/mysql"
	"go.uber.org/zap"
	gormmysql "gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/yuanxujie/geo-system/internal/config"
	"github.com/yuanxujie/geo-system/internal/domain/credit"
	"github.com/yuanxujie/geo-system/internal/domain/systemsettings"
	geouser "github.com/yuanxujie/geo-system/internal/domain/user"
	geodb "github.com/yuanxujie/geo-system/internal/infra/db"
	"github.com/yuanxujie/geo-system/internal/pkg/jwt"
	"golang.org/x/crypto/bcrypt"
)

// Run with isolated MySQL and a running video workbench configured to call
// TEST_GEO_BRIDGE_ADDR. Set its RENDER_POLL_INTERVAL to 1h so external TTS and
// planning workers cannot claim the test batch before durations are supplied.
// For a full local render and settlement, set TEST_AUTO_RENDER=1, provide
// geo-e2e.png in TEST_WORKBENCH_STORAGE_DIR, and run the workbench with local
// planning, silent TTS, ffmpeg/ffprobe on PATH, and a short render poll interval.
// Set TEST_AUTO_RENDER_FAIL=1 and omit the image file to verify failed tasks.
// No existing database or workbench account is changed.
func TestVideoBridgeMySQLCrossService(t *testing.T) {
	adminDSN, workbenchDSN := os.Getenv("TEST_MYSQL_ADMIN_DSN"), os.Getenv("TEST_WORKBENCH_DSN")
	workbenchURL, bridgeAddr := os.Getenv("TEST_WORKBENCH_URL"), os.Getenv("TEST_GEO_BRIDGE_ADDR")
	if adminDSN == "" || workbenchDSN == "" || workbenchURL == "" || bridgeAddr == "" {
		t.Skip("set TEST_MYSQL_ADMIN_DSN, TEST_WORKBENCH_DSN, TEST_WORKBENCH_URL and TEST_GEO_BRIDGE_ADDR")
	}
	workbenchConfig, err := mysql.ParseDSN(workbenchDSN)
	if err != nil || !strings.Contains(workbenchConfig.DBName, "e2e") {
		t.Fatal("TEST_WORKBENCH_DSN must name an isolated e2e database")
	}
	parsedURL, err := url.Parse(workbenchURL)
	if err != nil || (parsedURL.Hostname() != "127.0.0.1" && parsedURL.Hostname() != "localhost") {
		t.Fatal("TEST_WORKBENCH_URL must point to a local test server")
	}
	admin, err := sql.Open("mysql", adminDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	runID := time.Now().UnixNano()
	database := fmt.Sprintf("geo_video_e2e_%d", runID)
	tenantID, userID := runID/1000, runID/1000+1
	email := fmt.Sprintf("video-e2e-%d@example.test", runID)
	newUserEmail := fmt.Sprintf("video-new-e2e-%d@example.test", runID)
	var newUserID int64
	var externalKey, secondExternalKey, singleExternalKey, productionExternalKey, regenExternalKey string
	newQuoteKey := fmt.Sprintf("video_next_%d", runID)
	var jobID, secondJobID, singleJobID, firstScriptID, secondScriptID, firstOutputID, secondOutputID, singleOutputID, mediaID int64
	var productionTaskID, regenTaskID, productionJobID, regenJobID, productionOutputID, regenOutputID int64
	var nativeMediaID, nativeJobID, nativeScriptID, nativeOutputID int64
	if _, err := admin.Exec("CREATE DATABASE `" + database + "` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci"); err != nil {
		t.Fatal(err)
	}
	defer admin.Exec("DROP DATABASE `" + database + "`") //nolint:errcheck
	dsn, err := mysql.ParseDSN(adminDSN)
	if err != nil {
		t.Fatal(err)
	}
	dsn.DBName = database
	geoSQL, err := sql.Open("mysql", dsn.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	defer geoSQL.Close()
	if err := geodb.RunMigrationsRaw(geoSQL); err != nil {
		t.Fatalf("migrate GEO: %v", err)
	}
	gdb, err := gorm.Open(gormmysql.New(gormmysql.Config{Conn: geoSQL}), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}

	oldHash, err := bcrypt.GenerateFromPassword([]byte("old-video-password"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	_, err = geoSQL.Exec(`INSERT INTO organizations(id,name,description,org_type,parent_agent_id,status,migration_status) VALUES (?,'Video E2E','','enterprise',0,1,'')`, tenantID)
	if err != nil {
		t.Fatal(err)
	}
	_, err = geoSQL.Exec(`INSERT INTO users(id,tenant_id,username,email,password_hash,role,status,session_version) VALUES (?,?,?,?,?, 'org_user',1,1)`, userID, tenantID, "admin", email, string(oldHash))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := geoSQL.Exec(`INSERT INTO credit_balances(tenant_id,credits) VALUES (?,4)`, tenantID); err != nil {
		t.Fatal(err)
	}
	settings := systemsettings.NewService(gdb)
	if err := settings.RegisterDefaults(credit.BillingSettings()); err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(credit.SettingsCategory, credit.KeyVideoCreditsPerSecond, "5"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GEO_VIDEO_BRIDGE_SECRET", "geo-video-e2e-bridge")
	t.Setenv("GEO_VIDEO_WORKBENCH_URL", workbenchURL)
	a := &App{db: gdb, cfg: config.Default(), log: zap.NewNop(), settingsSvc: settings,
		creditSvc: credit.NewService(gdb, nil, settings, zap.NewNop())}
	gin.SetMode(gin.TestMode)
	router := gin.New()
	a.registerVideoBridgeRoutes(router)
	listener, err := net.Listen("tcp", bridgeAddr)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: router}
	go server.Serve(listener)                   //nolint:errcheck
	defer server.Shutdown(context.Background()) //nolint:errcheck
	client := &http.Client{Timeout: 5 * time.Second}
	workbenchDB, err := sql.Open("mysql", workbenchDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		cleanup := func(query string, args ...any) {
			t.Helper()
			if _, err := workbenchDB.Exec(query, args...); err != nil {
				t.Errorf("workbench cleanup %q: %v", query, err)
			}
		}
		cleanup(`DELETE FROM geo_video_billing WHERE external_key IN (?,?,?,?,?)`, externalKey, secondExternalKey, singleExternalKey, productionExternalKey, regenExternalKey)
		cleanup(`DELETE FROM video_jobs WHERE id IN (?,?,?,?,?,?)`, jobID, secondJobID, singleJobID, productionJobID, regenJobID, nativeJobID)
		cleanup(`DELETE FROM output_videos WHERE id IN (?,?,?,?,?,?)`, firstOutputID, secondOutputID, singleOutputID, productionOutputID, regenOutputID, nativeOutputID)
		cleanup(`DELETE FROM production_tasks WHERE id IN (?,?)`, productionTaskID, regenTaskID)
		cleanup(`DELETE FROM script_items WHERE id IN (?,?,?)`, firstScriptID, secondScriptID, nativeScriptID)
		cleanup(`DELETE FROM media_assets WHERE id IN (?,?)`, mediaID, nativeMediaID)
		cleanup(`DELETE FROM desktop_sessions WHERE tenant_id=? AND user_id=?`, fmt.Sprintf("geo:%d", tenantID), fmt.Sprintf("geo:%d", userID))
		cleanup(`DELETE FROM geo_tenant_billing_gate WHERE tenant_id=?`, fmt.Sprintf("geo:%d", tenantID))
		cleanup(`DELETE FROM geo_accounts WHERE geo_user_id IN (?,?)`, userID, newUserID)
		_ = workbenchDB.Close()
	}()
	request := func(method, url string, body any, token string) (int, map[string]any) {
		t.Helper()
		var reader io.Reader
		if body != nil {
			raw, _ := json.Marshal(body)
			reader = bytes.NewReader(raw)
		}
		req, err := http.NewRequest(method, url, reader)
		if err != nil {
			t.Fatal(err)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var result map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&result)
		return resp.StatusCode, result
	}
	login := func(password string) (int, string) {
		t.Helper()
		status, body := request(http.MethodPost, workbenchURL+"/api/auth/geo/login", map[string]any{"email": email, "password": password}, "")
		token, _ := body["token"].(string)
		return status, token
	}
	a.syncVideoAccounts(context.Background())
	userSvc := geouser.NewService(gdb)
	userSvc.SetAccountSyncEnqueuer(a.enqueueVideoAccountTx)
	newUser, err := userSvc.Create(geouser.CreateInput{TenantID: tenantID, Username: "new-member", Email: newUserEmail, Password: "new-member-password", Role: jwt.RoleOrgUser})
	if err != nil {
		t.Fatalf("create GEO member: %v", err)
	}
	newUserID = newUser.ID
	var newUserEvents int
	if err := geoSQL.QueryRow(`SELECT COUNT(*) FROM video_workbench_account_events WHERE user_id=? AND delivered_at IS NULL`, newUserID).Scan(&newUserEvents); err != nil || newUserEvents != 1 {
		t.Fatalf("new GEO member outbox events=%d err=%v", newUserEvents, err)
	}
	a.drainVideoAccountEvents(context.Background())
	status, newUserLogin := request(http.MethodPost, workbenchURL+"/api/auth/geo/login", map[string]any{"email": newUserEmail, "password": "new-member-password"}, "")
	if status != http.StatusOK || newUserLogin["token"] == "" {
		t.Fatalf("new GEO member workbench login: %d %+v", status, newUserLogin)
	}
	status, token := login("old-video-password")
	if status != http.StatusOK || token == "" {
		t.Fatalf("GEO web login: %d", status)
	}
	status, _ = request(http.MethodGet, workbenchURL+"/api/auth/me", nil, token)
	if status != http.StatusOK {
		t.Fatalf("GEO web session: %d", status)
	}
	status, desktop := request(http.MethodPost, workbenchURL+"/api/auth/geo/desktop/login", map[string]any{"email": email, "password": "old-video-password", "device_id": "geo-video-e2e-device"}, "")
	if status != http.StatusOK {
		t.Fatalf("GEO desktop login: %d", status)
	}
	refreshToken, _ := desktop["refresh_token"].(string)
	desktopAccessToken, _ := desktop["access_token"].(string)
	if refreshToken == "" || desktopAccessToken == "" {
		t.Fatal("GEO desktop tokens missing")
	}
	status, _ = request(http.MethodGet, workbenchURL+"/api/auth/me", nil, desktopAccessToken)
	if status != http.StatusOK {
		t.Fatalf("GEO desktop access token: %d", status)
	}
	status, nativeLogin := request(http.MethodPost, workbenchURL+"/api/auth/login", map[string]any{"username": "admin", "password": "admin123456"}, "")
	nativeToken, _ := nativeLogin["token"].(string)
	if status != http.StatusOK || nativeToken == "" {
		t.Fatalf("original workbench login: %d", status)
	}

	bridgeURL := "http://" + bridgeAddr + videoBridgePrefix
	bridgeToken := "geo-video-e2e-bridge"
	mediaResult, err := workbenchDB.Exec(`INSERT INTO media_assets(tenant_id,user_id,name,file_key,file_url,asset_type,role) VALUES (?,?,?,'geo-e2e.png','http://127.0.0.1/geo-e2e.png','image','general')`, fmt.Sprintf("geo:%d", tenantID), fmt.Sprintf("geo:%d", userID), "GEO E2E image")
	if err != nil {
		t.Fatal(err)
	}
	mediaID, err = mediaResult.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	if os.Getenv("TEST_AUTO_RENDER") == "1" {
		batch := map[string]any{
			"task_name":       "GEO automatic render",
			"intro_media_ids": []int64{mediaID},
			"body_media_ids":  []int64{mediaID},
			"outro_media_ids": []int64{mediaID},
			"count":           1,
			"aspect_ratio":    "16:9",
			"mix_mode":        "sequence",
			"inline_scripts": []map[string]any{{
				"body": "short local test voice", "publish_title": "Automatic render",
				"publish_tags": []string{"e2e"}, "publish_description": "Local automatic render",
			}},
		}
		status, body := request(http.MethodPost, workbenchURL+"/api/video-jobs/batch", batch, token)
		jobs, ok := body["jobs"].([]any)
		if status != http.StatusCreated || !ok || len(jobs) != 1 {
			t.Fatalf("submit automatic job: %d %+v", status, body)
		}
		job := jobs[0].(map[string]any)
		jobID = int64(job["id"].(float64))
		firstScriptID = int64(job["script_id"].(float64))
		firstOutputID = int64(job["output_video_id"].(float64))
		var rate int64
		if err := workbenchDB.QueryRow(`SELECT external_key,credits_per_second FROM geo_video_billing WHERE video_job_id=?`, jobID).Scan(&externalKey, &rate); err != nil || rate != 5 {
			t.Fatalf("auto job quote: rate=%d err=%v", rate, err)
		}
		deadline := time.Now().Add(120 * time.Second)
		expectFailure := os.Getenv("TEST_AUTO_RENDER_FAIL") == "1"
		var jobStatus, billingStatus, videoKey, jobError string
		var durationMS int64
		for {
			err := workbenchDB.QueryRow(`SELECT j.status,b.status,COALESCE(b.duration_ms,0),COALESCE(o.video_key,''),COALESCE(j.error_message,'') FROM video_jobs j JOIN geo_video_billing b ON b.video_job_id=j.id JOIN output_videos o ON o.id=j.output_video_id WHERE j.id=?`, jobID).Scan(&jobStatus, &billingStatus, &durationMS, &videoKey, &jobError)
			if err != nil {
				t.Fatal(err)
			}
			if expectFailure && jobStatus == "failed" && billingStatus == "failed" {
				break
			}
			if !expectFailure && jobStatus == "failed" {
				t.Fatalf("render failed: %s billing=%s", jobError, billingStatus)
			}
			if !expectFailure && jobStatus == "completed" && billingStatus == "settled" {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("auto render/settlement timeout: job=%s billing=%s error=%s", jobStatus, billingStatus, jobError)
			}
			time.Sleep(500 * time.Millisecond)
		}
		if expectFailure {
			if durationMS != 0 || videoKey != "" {
				t.Fatalf("failed video has output: duration_ms=%d video_key=%q", durationMS, videoKey)
			}
			var balance int64
			if err := geoSQL.QueryRow(`SELECT credits FROM credit_balances WHERE tenant_id=?`, tenantID).Scan(&balance); err != nil || balance != 4 {
				t.Fatalf("failed video balance=%d err=%v", balance, err)
			}
			var ledgers int
			if err := geoSQL.QueryRow(`SELECT COUNT(*) FROM credit_transactions WHERE tenant_id=? AND biz_type='consume_video' AND ref_id=?`, tenantID, jobID).Scan(&ledgers); err != nil || ledgers != 0 {
				t.Fatalf("failed video ledger count=%d err=%v", ledgers, err)
			}
			t.Logf("automatic render failed without charge: job=%d billing=%s", jobID, billingStatus)
			return
		}
		if durationMS <= 0 || videoKey == "" {
			t.Fatalf("missing final duration or MP4: %d %q", durationMS, videoKey)
		}
		file := filepath.Join(os.Getenv("TEST_WORKBENCH_STORAGE_DIR"), filepath.FromSlash(videoKey))
		if _, err := os.Stat(file); err != nil {
			t.Fatalf("final MP4 missing: %v", err)
		}
		out, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "format=duration", "-of", "default=nw=1:nk=1", file).Output()
		if err != nil {
			t.Fatalf("final ffprobe: %v", err)
		}
		seconds, err := strconv.ParseFloat(strings.TrimSpace(string(out)), 64)
		measuredCeil := float64(durationMS) / 1000
		if err != nil || seconds <= 0 || measuredCeil < seconds || measuredCeil-seconds >= 0.001 {
			t.Fatalf("MP4 seconds=%f duration_ms=%d err=%v", seconds, durationMS, err)
		}
		billableSeconds := (durationMS + 999) / 1000
		wantCost := billableSeconds * rate
		var balance int64
		if err := geoSQL.QueryRow(`SELECT credits FROM credit_balances WHERE tenant_id=?`, tenantID).Scan(&balance); err != nil || balance != 4-wantCost {
			t.Fatalf("auto credit balance=%d want=%d err=%v", balance, 4-wantCost, err)
		}
		var ledgers int
		if err := geoSQL.QueryRow(`SELECT COUNT(*) FROM credit_transactions WHERE tenant_id=? AND biz_type='consume_video' AND ref_id=? AND operator_id=? AND delta=?`, tenantID, jobID, userID, -wantCost).Scan(&ledgers); err != nil || ledgers != 1 {
			t.Fatalf("auto ledger count=%d err=%v", ledgers, err)
		}
		status, _ = request(http.MethodPost, bridgeURL+"/settlements", map[string]any{"external_key": externalKey, "video_job_id": jobID, "duration_ms": durationMS}, bridgeToken)
		if status != http.StatusOK {
			t.Fatalf("duplicate automatic settlement: %d", status)
		}
		if err := geoSQL.QueryRow(`SELECT COUNT(*) FROM credit_transactions WHERE tenant_id=? AND biz_type='consume_video' AND ref_id=?`, tenantID, jobID).Scan(&ledgers); err != nil || ledgers != 1 {
			t.Fatalf("duplicate auto ledger count=%d err=%v", ledgers, err)
		}
		t.Logf("automatic render settled: duration_ms=%d seconds=%d cost=%d balance=%d", durationMS, billableSeconds, wantCost, balance)
		// A native account still renders normally even after the GEO enterprise
		// has been charged into a negative balance.
		nativeUser := nativeLogin["user"].(map[string]any)
		nativeTenant := nativeUser["tenant_id"].(string)
		nativeUserID := nativeUser["user_id"].(string)
		nativeMediaResult, err := workbenchDB.Exec(`INSERT INTO media_assets(tenant_id,user_id,name,file_key,file_url,asset_type,role) VALUES (?,?,?,'geo-e2e.png','http://127.0.0.1/geo-e2e.png','image','general')`, nativeTenant, nativeUserID, "Native E2E image")
		if err != nil {
			t.Fatal(err)
		}
		nativeMediaID, err = nativeMediaResult.LastInsertId()
		if err != nil {
			t.Fatal(err)
		}
		nativeBatch := map[string]any{
			"task_name":       "Native automatic render",
			"intro_media_ids": []int64{nativeMediaID},
			"body_media_ids":  []int64{nativeMediaID},
			"outro_media_ids": []int64{nativeMediaID},
			"count":           1,
			"aspect_ratio":    "16:9",
			"mix_mode":        "sequence",
			"inline_scripts": []map[string]any{{
				"body": "native local voice", "publish_title": "Native render",
				"publish_tags": []string{"e2e"}, "publish_description": "Native automatic render",
			}},
		}
		status, nativeBody := request(http.MethodPost, workbenchURL+"/api/video-jobs/batch", nativeBatch, nativeToken)
		nativeJobs, nativeOK := nativeBody["jobs"].([]any)
		if status != http.StatusCreated || !nativeOK || len(nativeJobs) != 1 {
			t.Fatalf("native submit after negative GEO balance: %d %+v", status, nativeBody)
		}
		nativeJob := nativeJobs[0].(map[string]any)
		nativeJobID = int64(nativeJob["id"].(float64))
		nativeScriptID = int64(nativeJob["script_id"].(float64))
		nativeOutputID = int64(nativeJob["output_video_id"].(float64))
		nativeDeadline := time.Now().Add(120 * time.Second)
		var nativeStatus, nativeError string
		for {
			if err := workbenchDB.QueryRow(`SELECT status,COALESCE(error_message,'') FROM video_jobs WHERE id=?`, nativeJobID).Scan(&nativeStatus, &nativeError); err != nil {
				t.Fatal(err)
			}
			if nativeStatus == "failed" {
				t.Fatalf("native render failed: %s", nativeError)
			}
			if nativeStatus == "completed" {
				break
			}
			if time.Now().After(nativeDeadline) {
				t.Fatalf("native render timeout: %s %s", nativeStatus, nativeError)
			}
			time.Sleep(500 * time.Millisecond)
		}
		var nativeBillingCount int
		if err := workbenchDB.QueryRow(`SELECT COUNT(*) FROM geo_video_billing WHERE video_job_id=?`, nativeJobID).Scan(&nativeBillingCount); err != nil || nativeBillingCount != 0 {
			t.Fatalf("native job GEO billing count=%d err=%v", nativeBillingCount, err)
		}
		if err := geoSQL.QueryRow(`SELECT credits FROM credit_balances WHERE tenant_id=?`, tenantID).Scan(&balance); err != nil || balance != 4-wantCost {
			t.Fatalf("native render changed GEO balance=%d err=%v", balance, err)
		}
		t.Logf("native render completed without GEO billing: job=%d", nativeJobID)
		return
	}
	batch := map[string]any{
		"task_name":       "GEO batch E2E",
		"intro_media_ids": []int64{mediaID},
		"body_media_ids":  []int64{mediaID},
		"outro_media_ids": []int64{mediaID},
		"count":           2,
		"aspect_ratio":    "16:9",
		"mix_mode":        "sequence",
		"inline_scripts": []map[string]any{
			{"body": "first video voice", "publish_title": "First video", "publish_tags": []string{"e2e"}, "publish_description": "First video description"},
			{"body": "second video voice", "publish_title": "Second video", "publish_tags": []string{"e2e"}, "publish_description": "Second video description"},
		},
	}
	if err := settings.Set(credit.SettingsCategory, credit.KeyVideoCreditsPerSecond, "0"); err != nil {
		t.Fatal(err)
	}
	status, _ = request(http.MethodPost, workbenchURL+"/api/video-jobs/batch", batch, token)
	if status != http.StatusPaymentRequired {
		t.Fatalf("unconfigured video price should block batch: %d", status)
	}
	if err := settings.Set(credit.SettingsCategory, credit.KeyVideoCreditsPerSecond, "5"); err != nil {
		t.Fatal(err)
	}
	status, body := request(http.MethodPost, workbenchURL+"/api/video-jobs/batch", batch, token)
	jobs, ok := body["jobs"].([]any)
	if status != http.StatusCreated || !ok || len(jobs) != 2 {
		t.Fatalf("GEO batch submission: %d %+v", status, body)
	}
	firstJob := jobs[0].(map[string]any)
	secondJob := jobs[1].(map[string]any)
	jobID, secondJobID = int64(firstJob["id"].(float64)), int64(secondJob["id"].(float64))
	firstScriptID, secondScriptID = int64(firstJob["script_id"].(float64)), int64(secondJob["script_id"].(float64))
	firstOutputID, secondOutputID = int64(firstJob["output_video_id"].(float64)), int64(secondJob["output_video_id"].(float64))
	geoTenant := fmt.Sprintf("geo:%d", tenantID)
	checkBillingCount := func(want int) {
		t.Helper()
		var count int
		if err := workbenchDB.QueryRow(`SELECT COUNT(*) FROM geo_video_billing WHERE tenant_id=?`, geoTenant).Scan(&count); err != nil || count != want {
			t.Fatalf("GEO billing count=%d, want %d, err=%v", count, want, err)
		}
	}
	status, productionDraft := request(http.MethodPost, workbenchURL+"/api/short-video/tasks", map[string]any{
		"name":            "GEO production E2E",
		"template_key":    "geo",
		"intro_media_ids": []int64{mediaID},
		"body_media_ids":  []int64{mediaID},
		"outro_media_ids": []int64{mediaID},
		"script_ids":      []int64{firstScriptID},
		"render_style":    map[string]any{"aspect_ratio": "16:9", "mix_mode": "sequence"},
	}, token)
	if status != http.StatusCreated {
		t.Fatalf("GEO production draft: %d %+v", status, productionDraft)
	}
	productionTaskID = int64(productionDraft["id"].(float64))
	checkBillingCount(2) // A draft does not create a video or consume credits.
	status, productionSubmit := request(http.MethodPost, fmt.Sprintf("%s/api/short-video/tasks/%d/submit", workbenchURL, productionTaskID), nil, token)
	productionJobs, productionOK := productionSubmit["jobs"].([]any)
	if status != http.StatusCreated || !productionOK || len(productionJobs) != 1 {
		t.Fatalf("GEO production submit: %d %+v", status, productionSubmit)
	}
	productionJob := productionJobs[0].(map[string]any)
	productionJobID = int64(productionJob["id"].(float64))
	productionOutputID = int64(productionJob["output_video_id"].(float64))
	var productionRate int64
	if err := workbenchDB.QueryRow(`SELECT external_key,credits_per_second FROM geo_video_billing WHERE video_job_id=? AND status='rendering'`, productionJobID).Scan(&productionExternalKey, &productionRate); err != nil || productionRate != 5 {
		t.Fatalf("production billing rate=%d err=%v", productionRate, err)
	}
	checkBillingCount(3)
	status, regenDraft := request(http.MethodPost, fmt.Sprintf("%s/api/output-videos/%d/regenerate-task", workbenchURL, firstOutputID), map[string]any{"template_key": "geo"}, token)
	if status != http.StatusCreated {
		t.Fatalf("GEO regenerate draft: %d %+v", status, regenDraft)
	}
	regenTaskID = int64(regenDraft["id"].(float64))
	checkBillingCount(3)
	status, regenSubmit := request(http.MethodPost, fmt.Sprintf("%s/api/short-video/tasks/%d/submit", workbenchURL, regenTaskID), nil, token)
	regenJobs, regenOK := regenSubmit["jobs"].([]any)
	if status != http.StatusCreated || !regenOK || len(regenJobs) != 1 {
		t.Fatalf("GEO regenerate submit: %d %+v", status, regenSubmit)
	}
	regenJob := regenJobs[0].(map[string]any)
	regenJobID = int64(regenJob["id"].(float64))
	regenOutputID = int64(regenJob["output_video_id"].(float64))
	var regenRate int64
	if err := workbenchDB.QueryRow(`SELECT external_key,credits_per_second FROM geo_video_billing WHERE video_job_id=? AND status='rendering'`, regenJobID).Scan(&regenExternalKey, &regenRate); err != nil || regenRate != 5 {
		t.Fatalf("regenerate billing rate=%d err=%v", regenRate, err)
	}
	if productionExternalKey == regenExternalKey || productionExternalKey == externalKey || regenExternalKey == externalKey {
		t.Fatal("production and regenerated jobs must use unique settlement keys")
	}
	checkBillingCount(4)
	containsJob := func(items []any, id int64) bool {
		for _, item := range items {
			if row, ok := item.(map[string]any); ok && row["id"] == float64(id) {
				return true
			}
		}
		return false
	}
	status, nativeJobs := request(http.MethodGet, workbenchURL+"/api/video-jobs?page=1&page_size=100", nil, nativeToken)
	nativeItems, nativeOK := nativeJobs["items"].([]any)
	if status != http.StatusOK || !nativeOK || containsJob(nativeItems, jobID) || containsJob(nativeItems, secondJobID) {
		t.Fatalf("GEO jobs leaked into original workbench account: %d %+v", status, nativeJobs)
	}
	status, geoJobs := request(http.MethodGet, workbenchURL+"/api/video-jobs?page=1&page_size=100", nil, token)
	geoItems, geoOK := geoJobs["items"].([]any)
	if status != http.StatusOK || !geoOK || !containsJob(geoItems, jobID) || !containsJob(geoItems, secondJobID) {
		t.Fatalf("GEO account cannot see its jobs: %d %+v", status, geoJobs)
	}
	var firstRate, secondRate int64
	if err := workbenchDB.QueryRow(`SELECT external_key,credits_per_second FROM geo_video_billing WHERE video_job_id=? AND status='rendering'`, jobID).Scan(&externalKey, &firstRate); err != nil {
		t.Fatal(err)
	}
	if err := workbenchDB.QueryRow(`SELECT external_key,credits_per_second FROM geo_video_billing WHERE video_job_id=? AND status='rendering'`, secondJobID).Scan(&secondExternalKey, &secondRate); err != nil {
		t.Fatal(err)
	}
	if firstRate != 5 || secondRate != 5 || externalKey == secondExternalKey {
		t.Fatalf("batch prices/keys: rates=%d,%d keys=%q,%q", firstRate, secondRate, externalKey, secondExternalKey)
	}
	// Hold one billing record in pending state long enough to exercise the
	// workbench's real MySQL submission gate before the worker can claim it.
	if _, err := workbenchDB.Exec(`UPDATE geo_video_billing SET duration_ms=1001,status='pending',next_attempt_at=DATE_ADD(NOW(6), INTERVAL 1 MINUTE) WHERE video_job_id=? AND status='rendering'`, jobID); err != nil {
		t.Fatal(err)
	}
	status, _ = request(http.MethodPost, workbenchURL+"/api/video-jobs/batch", batch, token)
	if status != http.StatusPaymentRequired {
		t.Fatalf("pending settlement should block new batch: %d", status)
	}
	if storageDir := os.Getenv("TEST_WORKBENCH_STORAGE_DIR"); storageDir != "" {
		// This file is an access-control sentinel; real MP4 duration is verified
		// by the optional auto-render branch of this test.
		videoKey := fmt.Sprintf("e2e-pending-%d.mp4", runID)
		videoPath := filepath.Join(storageDir, videoKey)
		if err := os.MkdirAll(storageDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(videoPath, []byte("pending-video"), 0o644); err != nil {
			t.Fatal(err)
		}
		defer os.Remove(videoPath) //nolint:errcheck
		if _, err := workbenchDB.Exec(`UPDATE output_videos SET status='completed',review_status='approved',video_key=? WHERE id=?`, videoKey, firstOutputID); err != nil {
			t.Fatal(err)
		}
		status, _ = request(http.MethodGet, workbenchURL+"/api/output-videos/"+strconv.FormatInt(firstOutputID, 10), nil, token)
		if status != http.StatusOK {
			t.Fatalf("pending output metadata unavailable: %d", status)
		}
		downloadReq, err := http.NewRequest(http.MethodGet, workbenchURL+"/api/desktop/outputs/"+strconv.FormatInt(firstOutputID, 10)+"/content", nil)
		if err != nil {
			t.Fatal(err)
		}
		downloadReq.Header.Set("Authorization", "Bearer "+desktopAccessToken)
		download, err := client.Do(downloadReq)
		if err != nil {
			t.Fatal(err)
		}
		content, readErr := io.ReadAll(download.Body)
		download.Body.Close()
		if readErr != nil || download.StatusCode != http.StatusOK || string(content) != "pending-video" {
			t.Fatalf("pending output download: status=%d content=%q err=%v", download.StatusCode, content, readErr)
		}
	}
	if err := settings.Set(credit.SettingsCategory, credit.KeyVideoCreditsPerSecond, "9"); err != nil {
		t.Fatal(err)
	}
	if _, err := workbenchDB.Exec(`UPDATE geo_video_billing SET next_attempt_at=NOW(6) WHERE video_job_id=? AND status='pending'`, jobID); err != nil {
		t.Fatal(err)
	}
	if _, err := workbenchDB.Exec(`UPDATE geo_video_billing SET duration_ms=2001,status='pending',next_attempt_at=NOW(6) WHERE video_job_id=? AND status='rendering'`, secondJobID); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		var settledCount int
		if err := workbenchDB.QueryRow(`SELECT COUNT(*) FROM geo_video_billing WHERE video_job_id IN (?,?) AND status='settled'`, jobID, secondJobID).Scan(&settledCount); err != nil {
			t.Fatal(err)
		}
		if settledCount == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("workbench settlement worker did not finish")
		}
		time.Sleep(500 * time.Millisecond)
	}
	var balance, ledgerCount, secondLedgerCount int64
	if err := geoSQL.QueryRow(`SELECT credits FROM credit_balances WHERE tenant_id=?`, tenantID).Scan(&balance); err != nil {
		t.Fatal(err)
	}
	if err := geoSQL.QueryRow(`SELECT COUNT(*) FROM credit_transactions WHERE tenant_id=? AND biz_type='consume_video' AND ref_id=? AND delta=-10 AND credits_after=-6`, tenantID, jobID).Scan(&ledgerCount); err != nil {
		t.Fatal(err)
	}
	if err := geoSQL.QueryRow(`SELECT COUNT(*) FROM credit_transactions WHERE tenant_id=? AND biz_type='consume_video' AND ref_id=? AND delta=-15 AND credits_after=-21`, tenantID, secondJobID).Scan(&secondLedgerCount); err != nil {
		t.Fatal(err)
	}
	if balance != -21 || ledgerCount != 1 || secondLedgerCount != 1 {
		t.Fatalf("settlement balance=%d ledgers=%d,%d", balance, ledgerCount, secondLedgerCount)
	}
	settlement := map[string]any{"external_key": externalKey, "video_job_id": jobID, "duration_ms": 1001}
	status, _ = request(http.MethodPost, bridgeURL+"/settlements", settlement, bridgeToken)
	if status != http.StatusOK {
		t.Fatalf("idempotent settlement: %d", status)
	}
	status, _ = request(http.MethodPost, bridgeURL+"/settlements", map[string]any{"external_key": secondExternalKey, "video_job_id": secondJobID, "duration_ms": 2001}, bridgeToken)
	if status != http.StatusOK {
		t.Fatalf("second idempotent settlement: %d", status)
	}
	var settledLedgerCount int64
	if err := geoSQL.QueryRow(`SELECT credits FROM credit_balances WHERE tenant_id=?`, tenantID).Scan(&balance); err != nil {
		t.Fatal(err)
	}
	if err := geoSQL.QueryRow(`SELECT COUNT(*) FROM credit_transactions WHERE tenant_id=? AND biz_type='consume_video' AND ref_id IN (?,?)`, tenantID, jobID, secondJobID).Scan(&settledLedgerCount); err != nil {
		t.Fatal(err)
	}
	if balance != -21 || settledLedgerCount != 2 {
		t.Fatalf("duplicate settlement changed balance=%d ledger count=%d", balance, settledLedgerCount)
	}
	status, _ = request(http.MethodPost, bridgeURL+"/quotes", map[string]any{"external_key": newQuoteKey, "tenant_id": tenantID, "user_id": userID}, bridgeToken)
	if status != http.StatusPaymentRequired {
		t.Fatalf("negative balance should block new quote: %d", status)
	}
	status, _ = request(http.MethodPost, workbenchURL+"/api/video-jobs/batch", batch, token)
	if status != http.StatusPaymentRequired {
		t.Fatalf("negative balance should block workbench batch: %d", status)
	}
	if after, err := a.creditSvc.Add(credit.TxnInput{TenantID: tenantID, Credits: 22, BizType: credit.BizAdminAdjust, OperatorID: userID}); err != nil || after != 1 {
		t.Fatalf("recharge after negative balance: after=%d err=%v", after, err)
	}
	status, body = request(http.MethodPost, bridgeURL+"/quotes", map[string]any{"external_key": newQuoteKey, "tenant_id": tenantID, "user_id": userID}, bridgeToken)
	if status != http.StatusCreated || body["credits_per_second"] != float64(9) {
		t.Fatalf("new quote after recharge: %d %+v", status, body)
	}
	single := map[string]any{
		"task_name":       "GEO single E2E",
		"intro_media_ids": []int64{mediaID},
		"body_media_ids":  []int64{mediaID},
		"outro_media_ids": []int64{mediaID},
		"script_id":       firstScriptID,
		"aspect_ratio":    "16:9",
		"mix_mode":        "sequence",
	}
	status, body = request(http.MethodPost, workbenchURL+"/api/video-jobs", single, token)
	if status != http.StatusCreated {
		t.Fatalf("GEO single submission: %d %+v", status, body)
	}
	singleJobID = int64(body["id"].(float64))
	singleOutputID = int64(body["output_video_id"].(float64))
	var singleRate int64
	if err := workbenchDB.QueryRow(`SELECT external_key,credits_per_second FROM geo_video_billing WHERE video_job_id=? AND status='rendering'`, singleJobID).Scan(&singleExternalKey, &singleRate); err != nil {
		t.Fatal(err)
	}
	if singleRate != 9 {
		t.Fatalf("single price=%d, want 9", singleRate)
	}
	duplicateJobQuoteKey := fmt.Sprintf("video_duplicate_%d", runID)
	status, _ = request(http.MethodPost, bridgeURL+"/quotes", map[string]any{"external_key": duplicateJobQuoteKey, "tenant_id": tenantID, "user_id": userID}, bridgeToken)
	if status != http.StatusCreated {
		t.Fatalf("second quote for duplicate-job protection: %d", status)
	}
	if _, err := workbenchDB.Exec(`UPDATE geo_video_billing SET duration_ms=999,status='pending',next_attempt_at=NOW(6) WHERE video_job_id=? AND status='rendering'`, singleJobID); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(30 * time.Second)
	for {
		var settled bool
		if err := workbenchDB.QueryRow(`SELECT status='settled' FROM geo_video_billing WHERE video_job_id=?`, singleJobID).Scan(&settled); err != nil {
			t.Fatal(err)
		}
		if settled {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("single video settlement worker did not finish")
		}
		time.Sleep(500 * time.Millisecond)
	}
	if err := geoSQL.QueryRow(`SELECT credits FROM credit_balances WHERE tenant_id=?`, tenantID).Scan(&balance); err != nil {
		t.Fatal(err)
	}
	var singleLedgerCount int64
	if err := geoSQL.QueryRow(`SELECT COUNT(*) FROM credit_transactions WHERE tenant_id=? AND biz_type='consume_video' AND ref_id=? AND operator_id=? AND delta=-9 AND credits_after=-8`, tenantID, singleJobID, userID).Scan(&singleLedgerCount); err != nil {
		t.Fatal(err)
	}
	if balance != -8 || singleLedgerCount != 1 {
		t.Fatalf("single settlement balance=%d ledgers=%d", balance, singleLedgerCount)
	}
	status, _ = request(http.MethodPost, bridgeURL+"/settlements", map[string]any{"external_key": singleExternalKey, "video_job_id": singleJobID, "duration_ms": 999}, bridgeToken)
	if status != http.StatusOK {
		t.Fatalf("single idempotent settlement: %d", status)
	}
	if err := geoSQL.QueryRow(`SELECT COUNT(*) FROM credit_transactions WHERE tenant_id=? AND biz_type='consume_video' AND ref_id=?`, tenantID, singleJobID).Scan(&singleLedgerCount); err != nil || singleLedgerCount != 1 {
		t.Fatalf("single duplicate settlement ledger count=%d err=%v", singleLedgerCount, err)
	}
	status, _ = request(http.MethodPost, bridgeURL+"/settlements", map[string]any{"external_key": duplicateJobQuoteKey, "video_job_id": singleJobID, "duration_ms": 999}, bridgeToken)
	if status == http.StatusOK {
		t.Fatal("different quote settled the same video job twice")
	}
	if err := geoSQL.QueryRow(`SELECT credits FROM credit_balances WHERE tenant_id=?`, tenantID).Scan(&balance); err != nil || balance != -8 {
		t.Fatalf("duplicate-job settlement changed balance=%d err=%v", balance, err)
	}
	if err := geoSQL.QueryRow(`SELECT COUNT(*) FROM credit_transactions WHERE tenant_id=? AND biz_type='consume_video' AND ref_id=?`, tenantID, singleJobID).Scan(&singleLedgerCount); err != nil || singleLedgerCount != 1 {
		t.Fatalf("duplicate-job settlement ledger count=%d err=%v", singleLedgerCount, err)
	}
	if _, err := a.creditSvc.Deduct(credit.TxnInput{TenantID: tenantID, Credits: 1, BizType: credit.BizConsumeArticle, OperatorID: userID}); !errors.Is(err, credit.ErrInsufficientCredits) {
		t.Fatalf("ordinary GEO consumption after negative video balance: %v", err)
	}
	if err := geoSQL.QueryRow(`SELECT credits FROM credit_balances WHERE tenant_id=?`, tenantID).Scan(&balance); err != nil || balance != -8 {
		t.Fatalf("ordinary consumption changed negative balance=%d err=%v", balance, err)
	}

	newHash, _ := bcrypt.GenerateFromPassword([]byte("new-video-password"), bcrypt.MinCost)
	if _, err := geoSQL.Exec(`UPDATE users SET password_hash=?,session_version=2 WHERE id=?`, string(newHash), userID); err != nil {
		t.Fatal(err)
	}
	status, _ = request(http.MethodGet, workbenchURL+"/api/auth/me", nil, token)
	if status != http.StatusUnauthorized {
		t.Fatalf("old session survived GEO password change: %d", status)
	}
	status, _ = request(http.MethodGet, workbenchURL+"/api/auth/me", nil, desktopAccessToken)
	if status != http.StatusUnauthorized {
		t.Fatalf("desktop access survived GEO password change: %d", status)
	}
	status, _ = request(http.MethodPost, workbenchURL+"/api/auth/desktop/refresh", map[string]any{"refresh_token": refreshToken, "device_id": "geo-video-e2e-device"}, "")
	if status != http.StatusUnauthorized {
		t.Fatalf("desktop refresh survived GEO password change: %d", status)
	}
	if _, err := geoSQL.Exec(`INSERT INTO video_workbench_account_events(user_id,next_attempt_at) VALUES (?,DATE_SUB(NOW(), INTERVAL 1 SECOND))`, userID); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GEO_VIDEO_WORKBENCH_URL", "http://127.0.0.1:1")
	a.drainVideoAccountEvents(context.Background())
	var failedSyncAttempts int
	if err := geoSQL.QueryRow(`SELECT attempts FROM video_workbench_account_events WHERE user_id=? AND delivered_at IS NULL ORDER BY id DESC LIMIT 1`, userID).Scan(&failedSyncAttempts); err != nil || failedSyncAttempts != 1 {
		t.Fatalf("failed password sync attempts=%d err=%v", failedSyncAttempts, err)
	}
	t.Setenv("GEO_VIDEO_WORKBENCH_URL", workbenchURL)
	if _, err := geoSQL.Exec(`UPDATE video_workbench_account_events SET next_attempt_at=DATE_SUB(NOW(), INTERVAL 1 SECOND) WHERE user_id=? AND delivered_at IS NULL`, userID); err != nil {
		t.Fatal(err)
	}
	a.drainVideoAccountEvents(context.Background())
	var pendingEvents int
	if err := geoSQL.QueryRow(`SELECT COUNT(*) FROM video_workbench_account_events WHERE user_id=? AND delivered_at IS NULL`, userID).Scan(&pendingEvents); err != nil || pendingEvents != 0 {
		var attempts int
		var lastError string
		_ = geoSQL.QueryRow(`SELECT attempts,last_error FROM video_workbench_account_events WHERE user_id=? ORDER BY id DESC LIMIT 1`, userID).Scan(&attempts, &lastError)
		t.Fatalf("password sync event pending=%d attempts=%d last_error=%q err=%v", pendingEvents, attempts, lastError, err)
	}
	status, _ = login("old-video-password")
	if status != http.StatusUnauthorized {
		t.Fatalf("old password still works: %d", status)
	}
	status, token = login("new-video-password")
	if status != http.StatusOK || token == "" {
		t.Fatalf("new password login: %d", status)
	}
	if _, err := geoSQL.Exec(`UPDATE users SET status=0,session_version=3 WHERE id=?`, userID); err != nil {
		t.Fatal(err)
	}
	status, _ = request(http.MethodGet, workbenchURL+"/api/auth/me", nil, token)
	if status != http.StatusUnauthorized {
		t.Fatalf("old session survived disable: %d", status)
	}
	if _, err := geoSQL.Exec(`INSERT INTO video_workbench_account_events(user_id,next_attempt_at) VALUES (?,DATE_SUB(NOW(), INTERVAL 1 SECOND))`, userID); err != nil {
		t.Fatal(err)
	}
	a.drainVideoAccountEvents(context.Background())
	status, _ = login("new-video-password")
	if status != http.StatusUnauthorized {
		t.Fatalf("disabled account can log in: %d", status)
	}
	if _, err := geoSQL.Exec(`UPDATE users SET status=1,session_version=4 WHERE id=?`, userID); err != nil {
		t.Fatal(err)
	}
	if _, err := geoSQL.Exec(`INSERT INTO video_workbench_account_events(user_id,next_attempt_at) VALUES (?,DATE_SUB(NOW(), INTERVAL 1 SECOND))`, userID); err != nil {
		t.Fatal(err)
	}
	a.drainVideoAccountEvents(context.Background())
	status, token = login("new-video-password")
	if status != http.StatusOK || token == "" {
		t.Fatalf("reactivated account cannot log in: %d", status)
	}
	if _, err := geoSQL.Exec(`UPDATE users SET deleted_at=NOW(),session_version=5 WHERE id=?`, userID); err != nil {
		t.Fatal(err)
	}
	status, _ = request(http.MethodGet, workbenchURL+"/api/auth/me", nil, token)
	if status != http.StatusUnauthorized {
		t.Fatalf("session survived GEO deletion: %d", status)
	}
	if _, err := geoSQL.Exec(`INSERT INTO video_workbench_account_events(user_id,next_attempt_at) VALUES (?,DATE_SUB(NOW(), INTERVAL 1 SECOND))`, userID); err != nil {
		t.Fatal(err)
	}
	a.drainVideoAccountEvents(context.Background())
	status, _ = login("new-video-password")
	if status != http.StatusUnauthorized {
		t.Fatalf("deleted account can log in: %d", status)
	}
	status, _ = request(http.MethodPost, workbenchURL+"/api/auth/login", map[string]any{"username": "admin", "password": "admin123456"}, "")
	if status != http.StatusOK {
		t.Fatalf("original workbench login changed by GEO account lifecycle: %d", status)
	}
	newMemberToken, _ := newUserLogin["token"].(string)
	status, _ = request(http.MethodGet, workbenchURL+"/api/auth/me", nil, newMemberToken)
	if status != http.StatusOK {
		t.Fatalf("new GEO member session before bridge outage: %d", status)
	}
	if err := server.Close(); err != nil {
		t.Fatalf("close GEO bridge: %v", err)
	}
	status, _ = request(http.MethodGet, workbenchURL+"/api/auth/me", nil, newMemberToken)
	if status != http.StatusServiceUnavailable {
		t.Fatalf("GEO session survived bridge outage: %d", status)
	}
	status, _ = request(http.MethodGet, workbenchURL+"/api/auth/me", nil, nativeToken)
	if status != http.StatusOK {
		t.Fatalf("original workbench session failed during GEO outage: %d", status)
	}
	listener, err = net.Listen("tcp", bridgeAddr)
	if err != nil {
		t.Fatalf("restart GEO bridge listener: %v", err)
	}
	restartedServer := &http.Server{Handler: router}
	go restartedServer.Serve(listener)                   //nolint:errcheck
	defer restartedServer.Shutdown(context.Background()) //nolint:errcheck
	status, _ = request(http.MethodGet, workbenchURL+"/api/auth/me", nil, newMemberToken)
	if status != http.StatusOK {
		t.Fatalf("GEO session did not recover after bridge restart: %d", status)
	}
}
