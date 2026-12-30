package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
	gojwt "github.com/golang-jwt/jwt/v5"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/b2bshop"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	"github.com/yuanxujie/geo-system/internal/pkg/jwt"
)

func TestB2BPortalMeAndGate(test *testing.T) {
	database, mock, err := sqlmock.New()
	if err != nil {
		test.Fatal(err)
	}
	defer database.Close()
	db, err := gorm.Open(mysql.New(mysql.Config{Conn: database, SkipInitializeWithVersion: true}), &gorm.Config{})
	if err != nil {
		test.Fatal(err)
	}
	for _, enabled := range []int{0, 1} {
		auth := AuthHandler{Tenants: tenant.NewService(db), B2BShopEnabled: func(id int64) bool { return id == 7 && enabled == 1 }}
		router := gin.New()
		router.Use(func(ctx *gin.Context) {
			ctx.Set(middleware.ContextKeyClaims, &jwt.GeoClaims{TenantID: 7, UserID: 8, Role: string(jwt.RoleOrgAdmin), RegisteredClaims: gojwt.RegisteredClaims{ExpiresAt: gojwt.NewNumericDate(time.Now().Add(time.Hour))}})
		})
		router.GET("/me", auth.PortalMe)
		router.POST("/b2b-shop/news", B2BShopGate(auth.B2BShopEnabled), func(ctx *gin.Context) { ctx.Status(http.StatusNoContent) })
		mock.ExpectQuery("SELECT .*organizations").WithArgs(7, 1).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(7))
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, httptest.NewRequest("GET", "/me", nil))
		var body struct {
			Tenant map[string]any `json:"tenant"`
		}
		if json.Unmarshal(recorder.Body.Bytes(), &body) != nil || body.Tenant["b2b_shop_enabled"] != float64(enabled) {
			test.Fatal(recorder.Body.String())
		}
		recorder = httptest.NewRecorder()
		router.ServeHTTP(recorder, httptest.NewRequest("POST", "/b2b-shop/news", nil))
		if enabled == 0 && recorder.Code != 403 || enabled == 1 && recorder.Code != 204 {
			test.Fatal(recorder.Code)
		}
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		test.Error(err)
	}
}

func TestB2BPurchaseFailureShowsOrderStatus(test *testing.T) {
	for _, scenario := range []struct {
		status string
		err    error
		code   int
	}{{"refunded", b2bshop.ErrRejected, 502}, {"unknown", b2bshop.ErrPending, 409}} {
		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		b2bPurchaseResult(ctx, "item", nil, b2bshop.Order{ID: 42, Status: scenario.status}, scenario.err)
		var body struct {
			Order b2bshop.Order `json:"order"`
			Error string        `json:"error"`
		}
		if recorder.Code != scenario.code || json.Unmarshal(recorder.Body.Bytes(), &body) != nil || body.Order.ID != 42 || body.Order.Status != scenario.status || body.Error == "" {
			test.Fatal(recorder.Code, recorder.Body.String())
		}
	}
}

func TestB2BOrderDoesNotExposeMargins(test *testing.T) {
	result := customerOrder(b2bshop.Order{GrossCents: 300, SuperProfitCents: 100, PlatformCostCents: 150, AgentProfitCents: 50})
	for _, key := range []string{"agent_profit_cents", "super_profit_cents", "platform_cost_cents"} {
		if _, found := result[key]; found {
			test.Fatal(key)
		}
	}
	if result["gross_cents"] != int64(300) {
		test.Fatal(result)
	}
}
