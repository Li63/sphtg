package handlers

import (
	"net/http"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/yuanxujie/geo-system/internal/domain/proxy"
	"github.com/yuanxujie/geo-system/internal/domain/selfmedia"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	"github.com/yuanxujie/geo-system/internal/pkg/jwt"
)

func poolHandlers(t *testing.T) (*AgentAdminHandler, *SelfMediaHandler, sqlmock.Sqlmock) {
	t.Helper()
	conn, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Error(err)
		}
		_ = conn.Close()
	})
	db, err := gorm.Open(mysql.New(mysql.Config{Conn: conn, SkipInitializeWithVersion: true}), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatal(err)
	}
	tenants, pool := tenant.NewService(db), proxy.NewService(db, nil)
	svc := selfmedia.NewService(db, nil, nil, nil, tenants, nil, pool, "", "", zap.NewNop())
	t.Cleanup(svc.Shutdown)
	return &AgentAdminHandler{Tenants: tenants, ProxySvc: pool}, &SelfMediaHandler{Tenants: tenants, Svc: svc}, mock
}

func withPoolParam(handler gin.HandlerFunc) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		ctx.Params = gin.Params{{Key: "id", Value: "9"}}
		handler(ctx)
	}
}

func TestAgentPoolAdminContracts(t *testing.T) {
	admin, _, mock := poolHandlers(t)
	expectAgent := func() {
		mock.ExpectQuery("FROM .organizations.").WillReturnRows(sqlmock.NewRows([]string{"id", "org_type", "proxy_pool_enabled"}).AddRow(9, "agent", 1))
	}
	expectAgent()
	mock.ExpectQuery("FROM .proxy_pool.*agent_proxy_pool").WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectQuery("FROM .proxy_pool.").WillReturnRows(sqlmock.NewRows([]string{"id"}))
	checkBulkResponse(t, withPoolParam(admin.ListAgentProxies), jwt.RoleSuperAdmin, "", http.StatusOK,
		`{"proxy_pool_enabled":1,"assigned_proxy_ids":[],"assigned_proxies":[],"available_proxies":[]}`)
	expectAgent()
	mock.ExpectBegin()
	mock.ExpectQuery("FROM .organizations.*FOR UPDATE").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(9))
	mock.ExpectExec("DELETE FROM .agent_proxy_pool.").WithArgs(9).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	mock.ExpectQuery("FROM .agent_proxy_pool.*GROUP BY").WillReturnRows(sqlmock.NewRows([]string{"agent_id", "total"}))
	checkBulkResponse(t, withPoolParam(admin.SetAgentProxies), jwt.RoleSuperAdmin, `{"proxy_ids":[]}`, http.StatusOK,
		`{"ok":true,"assigned_proxy_ids":[],"assigned_proxy_count":0}`)
	expectAgent()
	checkBulkResponse(t, withPoolParam(admin.SetProxyPoolEnabled), jwt.RoleSuperAdmin, `{"enabled":2}`, http.StatusBadRequest, "")
	expectAgent()
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE .organizations. SET .*proxy_pool_enabled.*org_type = ").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	checkBulkResponse(t, withPoolParam(admin.SetProxyPoolEnabled), jwt.RoleSuperAdmin, `{"enabled":0}`, http.StatusOK, `{"ok":true}`)
}

func TestAgentPoolOnlineForbiddenResponses(t *testing.T) {
	_, media, mock := poolHandlers(t)
	blocked := func(handler gin.HandlerFunc, body string) {
		mock.ExpectQuery("FROM organizations AS enterprise").WillReturnRows(sqlmock.NewRows([]string{"parent_agent_id", "proxy_pool_enabled"}).AddRow(9, 0))
		checkBulkResponse(t, handler, jwt.RoleOrgAdmin, body, http.StatusForbidden,
			`{"code":"online_publish_disabled","error":"所属代理商未开启平台代理 IP 池，当前仅支持桌面客户端发布"}`)
	}
	mock.ExpectQuery("FROM .organizations.").WillReturnRows(sqlmock.NewRows([]string{"id", "selfmedia_enabled"}).AddRow(7, 1))
	blocked(withPoolParam(media.ChangeExecutionChannel), `{"execution_channel":"online"}`)
	auto := &AutomationHandler{Selfmedia: media.Svc}
	blocked(auto.PortalSave, `{"name":"test","selfmedia":{"enabled":true,"account_ids":[1]}}`)
	batch := &BatchTaskHandler{Selfmedia: media.Svc}
	blocked(batch.BulkCreate, `{"name":"test","keyword_group_ids":[1],"prompt_template_ids":[2],"auto_publish":true,"publish_config":{"selfmedia":{"enabled":true,"account_ids":[1]},"selfmedia_execution_channel":"online"}}`)
	checkBulkResponse(t, func(ctx *gin.Context) {
		if allowSelfmediaChannel(ctx, media.Svc, 7, "desktop") {
			ctx.Status(http.StatusOK)
		}
	}, jwt.RoleOrgAdmin, "", http.StatusOK, "")
}
