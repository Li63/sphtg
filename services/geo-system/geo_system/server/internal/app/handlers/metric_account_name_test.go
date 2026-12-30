package handlers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/metric"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	"github.com/yuanxujie/geo-system/internal/pkg/jwt"
)

func TestMetricTaskDetailAccountNamesByRoleHTTP_Integration(t *testing.T) {
	db := openMetricHandlerMySQL(t)
	orgs := []*tenant.Organization{
		{Name: "metric-account-name-enterprise", OrgType: "enterprise", Status: 1},
		{Name: "metric-account-name-operator", OrgType: "internal", Status: 1},
		{Name: "metric-account-name-agent", OrgType: "agent", Status: 1},
	}
	for _, org := range orgs {
		if err := db.Create(org).Error; err != nil {
			t.Fatal(err)
		}
	}
	accounts := []*platformaccount.Account{
		{TenantID: orgs[1].ID, PlatformCode: "doubao", AccountName: "平台账号甲", CookiesCipher: "test"},
		{TenantID: orgs[1].ID, PlatformCode: "doubao", AccountName: "平台账号甲", LoginName: "doubao-login-2", CookiesCipher: "test"},
		{TenantID: orgs[0].ID, PlatformCode: "doubao", AccountName: "企业自有账号", LoginName: "enterprise-login", CookiesCipher: "test"},
		{TenantID: orgs[2].ID, PlatformCode: "doubao", AccountName: "其他组织账号", CookiesCipher: "test"},
	}
	for _, account := range accounts {
		if err := db.Create(account).Error; err != nil {
			t.Fatal(err)
		}
	}
	task := &metric.Task{TenantID: orgs[0].ID, Name: "账号排查", BrandName: "账号排查", Platforms: "doubao", Status: metric.TaskStatusDone}
	if err := db.Session(&gorm.Session{SkipHooks: true}).Create(task).Error; err != nil {
		t.Fatal(err)
	}
	questions := []*metric.Question{
		{TaskID: task.ID, TenantID: task.TenantID, Question: "平台托管询问"},
		{TaskID: task.ID, TenantID: task.TenantID, Question: "企业自有询问"},
		{TaskID: task.ID, TenantID: task.TenantID, Question: "未测"},
	}
	for _, question := range questions {
		if err := db.Create(question).Error; err != nil {
			t.Fatal(err)
		}
	}
	queries := []*metric.Query{
		{TaskID: task.ID, TenantID: task.TenantID, QuestionID: questions[0].ID, PlatformCode: "doubao", AccountID: accounts[0].ID, Status: metric.QueryStatusDone},
		{TaskID: task.ID, TenantID: task.TenantID, QuestionID: questions[1].ID, PlatformCode: "doubao", AccountID: accounts[2].ID, Status: metric.QueryStatusDone},
		{TaskID: task.ID, TenantID: task.TenantID, QuestionID: questions[2].ID, PlatformCode: "doubao", Status: metric.QueryStatusSkipped},
	}
	for _, query := range queries {
		if err := db.Create(query).Error; err != nil {
			t.Fatal(err)
		}
	}
	accountSvc := platformaccount.NewService(db, nil)
	names, err := accountSvc.MetricNamesByIDsForViewer(task.TenantID, orgs[1].ID, []int64{accounts[0].ID, accounts[2].ID, accounts[3].ID})
	if err != nil || names[accounts[0].ID] != "平台账号甲" || names[accounts[2].ID] != "企业自有账号" || names[accounts[3].ID] != "" {
		t.Fatalf("scoped account names=%v err=%v", names, err)
	}
	identities, err := accountSvc.MetricIdentitiesByIDsForViewer(task.TenantID, orgs[1].ID,
		[]int64{accounts[0].ID, accounts[1].ID, accounts[2].ID, accounts[3].ID})
	if err != nil || len(identities) != 3 || identities[accounts[0].ID].LoginName != "" ||
		identities[accounts[1].ID].LoginName != "doubao-login-2" || identities[accounts[3].ID].Source != "" {
		t.Fatalf("scoped account identities=%v err=%v", identities, err)
	}
	svc := metric.NewService(metric.NewRepository(db), nil, nil, nil, accountSvc, nil, nil, tenant.NewService(db), nil, nil, nil, nil, nil, nil, zap.NewNop())
	t.Cleanup(svc.Shutdown)
	handler := &MetricHandler{Svc: svc}
	get := func(role jwt.Role) []map[string]any {
		t.Helper()
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, fmt.Sprintf("/metric/tasks/%d", task.ID), nil)
		c.Params = gin.Params{{Key: "id", Value: fmt.Sprint(task.ID)}}
		c.Set(middleware.ContextKeyClaims, &jwt.GeoClaims{TenantID: task.TenantID, Role: string(role)})
		handler.GetTask(c)
		if w.Code != http.StatusOK {
			t.Fatalf("role=%s status=%d body=%s", role, w.Code, w.Body.String())
		}
		var body struct {
			Queries []map[string]any `json:"queries"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return body.Queries
	}
	admin := get(jwt.RoleOrgAdmin)
	if admin[0]["account_name"] != "平台账号甲" || admin[0]["account_id"] != float64(0) || admin[0]["proxy_id"] != float64(0) ||
		admin[0]["account_source"] != "platform" || admin[0]["account_reference_id"] != float64(accounts[0].ID) {
		t.Fatalf("managed admin response=%v", admin[0])
	}
	if _, ok := admin[0]["account_login_name"]; ok {
		t.Fatalf("missing login name was invented: %v", admin[0])
	}
	if admin[1]["account_name"] != "企业自有账号" || admin[1]["account_login_name"] != "enterprise-login" || admin[1]["account_source"] != "enterprise" {
		t.Fatalf("private admin response=%v", admin[1])
	}
	if _, ok := admin[2]["account_name"]; ok {
		t.Fatalf("skipped query named: %v", admin[2])
	}
	for _, query := range get(jwt.RoleOrgUser) {
		if query["account_id"] != float64(0) || query["proxy_id"] != float64(0) {
			t.Fatalf("ordinary member received raw account or proxy ID: %v", query)
		}
		for _, key := range []string{"account_name", "account_login_name", "account_source", "account_reference_id"} {
			if _, ok := query[key]; ok {
				t.Fatalf("ordinary member received %s: %v", key, query)
			}
		}
	}
	if err := db.Model(queries[0]).Update("account_id", accounts[1].ID).Error; err != nil {
		t.Fatal(err)
	}
	if switched := get(jwt.RoleOrgAdmin)[0]; switched["account_reference_id"] != float64(accounts[1].ID) ||
		switched["account_name"] != "平台账号甲" || switched["account_login_name"] != "doubao-login-2" {
		t.Fatalf("account switch returned identity %v", switched)
	}
	if err := db.Model(accounts[1]).Update("account_name", "已重命名账号").Error; err != nil {
		t.Fatal(err)
	}
	if got := get(jwt.RoleOrgAdmin)[0]["account_name"]; got != "已重命名账号" {
		t.Fatalf("renamed historical account returned name %v", got)
	}
	if err := db.Delete(accounts[1]).Error; err != nil {
		t.Fatal(err)
	}
	if deleted := get(jwt.RoleOrgAdmin)[0]; deleted["account_name"] != "已重命名账号" ||
		deleted["account_reference_id"] != float64(accounts[1].ID) || deleted["account_login_name"] != "doubao-login-2" {
		t.Fatalf("deleted historical account returned identity %v", deleted)
	}
	if err := db.Unscoped().Model(accounts[1]).Update("login_name", ".doubao.com").Error; err != nil {
		t.Fatal(err)
	}
	if legacy := get(jwt.RoleOrgAdmin)[0]; legacy["account_reference_id"] != float64(accounts[1].ID) || legacy["account_login_name"] != nil {
		t.Fatalf("legacy cookie domain was exposed as login identifier: %v", legacy)
	}
	const missingAccountID int64 = 999999999
	if err := db.Model(queries[0]).Update("account_id", missingAccountID).Error; err != nil {
		t.Fatal(err)
	}
	if missing := get(jwt.RoleOrgAdmin)[0]; missing["account_reference_id"] != float64(missingAccountID) ||
		missing["account_name"] != nil || missing["account_login_name"] != nil || missing["account_source"] != nil {
		t.Fatalf("missing historical account inferred identity %v", missing)
	}
	if missing := get(jwt.RoleOrgUser)[0]; missing["account_id"] != float64(0) || missing["proxy_id"] != float64(0) {
		t.Fatalf("hard-deleted platform account ID leaked to member: %v", missing)
	}
}
