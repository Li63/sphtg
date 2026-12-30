package automationexec

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/article"
	"github.com/yuanxujie/geo-system/internal/domain/automation"
	"github.com/yuanxujie/geo-system/internal/domain/customsite"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	infra "github.com/yuanxujie/geo-system/internal/infra/db"
	"github.com/yuanxujie/geo-system/internal/pkg/crypto"
	"go.uber.org/zap"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

type fixtureAI struct{}

func (fixtureAI) GenerateTextWith(context.Context, int64, string, float64, int) (string, error) {
	return "无法判定", nil
}

// Explicit opt-in only. Target is a disposable localhost MySQL database.
func TestCityClusterIntegration(t *testing.T) {
	port, root := os.Getenv("CLUSTER_TEST_MYSQL_PORT"), os.Getenv("CLUSTER_TEST_SITE_ROOT")
	if port == "" || root == "" {
		t.Skip("requires local MySQL and station project")
	}
	if _, err := strconv.ParseUint(port, 10, 16); err != nil {
		t.Fatal(err)
	}
	dsn := fmt.Sprintf("geo_test:%s@tcp(127.0.0.1:%s)/geo_cluster_test?parseTime=true&multiStatements=true&charset=utf8mb4", os.Getenv("CLUSTER_TEST_MYSQL_PASSWORD"), port)
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, _ := db.DB()
	defer sqlDB.Close()
	if err = infra.AutoMigrate(db); err != nil {
		t.Fatal(err)
	}
	tid := time.Now().UnixMicro()
	if err = db.Exec("INSERT INTO organizations(id,name,description,cert_status,custom_site_enabled) VALUES(?,?,?,?,1)", tid, "cluster-test-"+strconv.FormatInt(tid, 10), "", tenant.CertStatusVerified).Error; err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("node", filepath.Join(root, "tests", "geo-fixture.js"), strconv.FormatInt(tid, 10))
	cmd.Stderr = os.Stderr
	stdin, _ := cmd.StdinPipe()
	stdout, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { stdin.Close(); cmd.Wait() }()
	var target struct{ Base, Token string }
	if err := json.NewDecoder(stdout).Decode(&target); err != nil {
		t.Fatal(err)
	}
	cipher, _ := crypto.New(strings.Repeat("01", 32))
	dir := t.TempDir()
	folder := strconv.FormatInt(tid, 10)
	if err = os.Mkdir(filepath.Join(dir, folder), 0700); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, folder, "demo.png"))
	if err != nil {
		t.Fatal(err)
	}
	if err = png.Encode(f, image.NewRGBA(image.Rect(0, 0, 8, 8))); err != nil {
		t.Fatal(err)
	}
	f.Close()
	arts := article.NewService(db)
	svc := customsite.NewService(db, cipher, tenant.NewService(db), arts, dir, "", zap.NewNop())
	defer svc.Shutdown()
	svc.ConfigureCluster(fixtureAI{}, []string{"127.0.0.1"})
	if err := svc.SetPlatform(customsite.PlatformOptions{Base: target.Base, Environment: "preview", Secret: target.Token}); err != nil {
		t.Fatal(err)
	}
	view, err := svc.Platform(tid)
	if err != nil || len(view.Categories) != 22 {
		t.Fatal("categories", err)
	}
	autoID := view.Categories[0].ID
	financeID := view.Categories[2].ID
	if view.Categories[2].Slug != "finance" {
		t.Fatal("category ids changed")
	}
	if err := svc.SetPreference(context.Background(), tid, autoID, []string{"beijing-it-tech", "shanghai-it-tech"}); err != nil {
		t.Fatal(err)
	}
	otherView, err := svc.Platform(tid + 1)
	if err != nil || otherView.Preference.CategoryID != 0 {
		t.Fatal("preference leaked")
	}
	choices, err := svc.PlatformSites(context.Background(), tid+1)
	if err != nil || len(choices) != 6237 {
		t.Fatal("shared catalog", err)
	}
	sites, err := svc.List(tid)
	if err != nil || len(sites) != 0 {
		t.Fatal("unexpected enterprise connection")
	}
	var ids []int64
	for _, title := range []string{"广州人工智能产业发展趋势", "云计算案例一", "云计算案例二", "广州随笔"} {
		a, err := arts.Create(article.CreateInput{TenantID: tid, Title: title, ContentMD: "## 行业观察\n\n这是一篇用于联调的文章。\n\n![示例](/uploads/" + folder + "/demo.png)\n\n- 甲\n- 乙", CreatedBy: 1})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, a.ID)
	}
	input := customsite.DispatchInput{TenantID: tid, UserID: 1, ArticleID: ids[0], SiteIDs: []int64{autoID}}
	manual := input
	manual.SiteIDs = []int64{autoID, financeID}
	if _, err = svc.Dispatch(manual); err == nil {
		t.Fatal("multiple categories accepted")
	}
	manual.SiteIDs = []int64{financeID}
	first, err := svc.Dispatch(manual)
	if err != nil || len(first.Created) != 1 {
		t.Fatalf("single %+v %v", first, err)
	}
	batch, err := svc.BatchDispatch(customsite.BatchDispatchInput{TenantID: tid, UserID: 1, ArticleIDs: ids[:3], SiteIDs: input.SiteIDs})
	if err != nil || len(batch.Created) != 2 || len(batch.Skipped) != 1 {
		t.Fatalf("batch %+v %v", batch, err)
	}
	worker := NewService(automation.NewService(db), nil, nil, arts, nil, nil, nil, nil, nil)
	worker.SetCustomsite(svc)
	payload, _ := json.Marshal(customsite.ChannelConfig{Enabled: true, SiteIDs: input.SiteIDs})
	for _, idx := range []int{0, 3} {
		intent := automation.PublishIntent{TenantID: tid, ArticleID: ids[idx], TemplateID: 1, Channel: automation.ChannelCustomSites, Payload: payload, Status: automation.IntentPending}
		if err := db.Create(&intent).Error; err != nil {
			t.Fatal(err)
		}
		worker.processIntent(context.Background(), intent)
		if err = db.First(&intent, intent.ID).Error; err != nil || intent.Status != automation.IntentDone {
			t.Fatalf("intent: %v %v", intent, err)
		}
		t.Logf("automation: %s", intent.LastError)
	}
	svc.Start()
	var records []publish.Record
	deadline := time.Now().Add(100 * time.Second)
	for {
		if err = db.Where("tenant_id=? AND platform_code=?", tid, customsite.PlatformCode).Order("article_id").Find(&records).Error; err != nil {
			t.Fatal(err)
		}
		if len(records) != 4 {
			t.Fatalf("expected four unique records, got %d", len(records))
		}
		done := true
		for _, r := range records {
			if r.Status == publish.StatusFailed {
				t.Fatal(r.ErrorMessage)
			}
			if r.Status != publish.StatusSuccess {
				done = false
			}
		}
		if done {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("worker timed out", records[0].ErrorMessage)
		}
		time.Sleep(time.Second)
	}
	for _, rec := range records {
		var ex struct {
			Cluster *struct{ SiteKey, MatchReason string }
		}
		if err = json.Unmarshal(rec.Extra, &ex); err != nil {
			t.Fatal(err)
		}
		if rec.Status != publish.StatusSuccess || ex.Cluster == nil || !strings.HasPrefix(rec.PublishedURL, target.Base+"/preview/") {
			t.Fatalf("status %s %s %s", rec.Status, rec.ErrorCode, rec.ErrorMessage)
		}
		res, err := http.Get(rec.PublishedURL)
		if err != nil {
			t.Fatal(err)
		}
		page, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != 200 || !strings.Contains(string(page), "<li>甲</li>") || !strings.Contains(string(page), "/uploads/") {
			t.Fatalf("bad page %s", rec.PublishedURL)
		}
		a, _ := arts.Get(tid, rec.ArticleID)
		if a.Status != article.StatusApproved {
			t.Fatal("preview marked online")
		}
		t.Logf("%s → %s · %s", a.Title, ex.Cluster.SiteKey, ex.Cluster.MatchReason)
	}
	links, err := svc.ArticleLinks(tid, ids)
	if err != nil || len(links) != len(ids) {
		t.Fatalf("article links: %d %v", len(links), err)
	}
	for _, link := range links {
		if !link.Preview || !strings.HasPrefix(link.PublishedURL, target.Base+"/preview/") || link.SiteName == "" {
			t.Fatalf("unexpected link %+v", link)
		}
	}
	if others, err := svc.ArticleLinks(tid+1, ids); err != nil || len(others) > 0 {
		t.Fatal("cross-tenant article links", err)
	}
	page, total, err := svc.ListRecords(customsite.ListRecordsOpts{TenantID: tid, ArticleID: ids[0]})
	if err != nil || total != 1 || len(page) != 1 || page[0].ArticleTitle != "广州人工智能产业发展趋势" || page[0].PublishedURL != records[0].PublishedURL {
		t.Fatalf("records query failed %v %d %+v", err, total, page)
	}
	var matches []struct{ SiteKey string }
	db.Table("geo_cluster_dispatches").Where("tenant_id=?", tid).Order("article_id").Find(&matches)
	if len(matches) != 4 || matches[0].SiteKey != "guangzhou-finance" || matches[1].SiteKey == matches[2].SiteKey || matches[3].SiteKey != "guangzhou-other" {
		t.Fatalf("unexpected site assignment %+v", matches)
	}
	duplicate, err := svc.Dispatch(input)
	if err != nil || len(duplicate.Created) != 0 {
		t.Fatal("duplicate submit")
	}
}
