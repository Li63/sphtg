package middleware_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/auth"
	"github.com/yuanxujie/geo-system/internal/domain/user"
	"github.com/yuanxujie/geo-system/internal/pkg/jwt"
)

// TestSessionInvalidationOnNextRequest_Integration 验证数据库安全变更会让旧 JWT
// 在下一次 HTTP 请求立即返回 401。测试只连接显式提供的专用 MySQL，并在事务中回滚数据。
//
// 运行：GEO_TEST_MYSQL_DSN='...' go test ./internal/app/middleware -run SessionInvalidationOnNextRequest -v
func TestSessionInvalidationOnNextRequest_Integration(t *testing.T) {
	dsn := os.Getenv("GEO_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("未设 GEO_TEST_MYSQL_DSN(专用 MySQL)，跳过会话失效集成测试")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatalf("连接测试 MySQL 失败:%v", err)
	}
	if err := db.AutoMigrate(&user.User{}); err != nil {
		t.Fatalf("AutoMigrate users 失败:%v", err)
	}

	signer, err := jwt.New("session-invalidation-test-secret", "geo-server-test")
	if err != nil {
		t.Fatal(err)
	}
	errRollback := errors.New("rollback session invalidation test")
	err = db.Transaction(func(tx *gorm.DB) error {
		seed := time.Now().UnixNano()
		member := &user.User{
			TenantID:     seed & 0x1fffffff,
			Username:     fmt.Sprintf("member-%d", seed),
			Email:        fmt.Sprintf("member-%d@example.invalid", seed),
			PasswordHash: "unused",
			Role:         string(jwt.RoleOrgUser),
			Status:       1,
		}
		if err := tx.Create(member).Error; err != nil {
			t.Fatalf("创建测试成员失败:%v", err)
		}

		users := user.NewService(tx)
		authSvc := auth.NewService(tx, nil, signer, users, time.Hour, time.Hour)
		router := gin.New()
		router.GET("/protected", middleware.Auth(middleware.AuthConfig{
			Svc:        authSvc,
			AllowRoles: []jwt.Role{jwt.RoleOrgUser, jwt.RoleOrgAdmin},
		}), func(c *gin.Context) {
			c.Status(http.StatusNoContent)
		})

		request := func(token string) (int, string) {
			req := httptest.NewRequest(http.MethodGet, "/protected", nil)
			req.Header.Set("Authorization", "Bearer "+token)
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)
			var body struct {
				Code string `json:"code"`
			}
			_ = json.Unmarshal(w.Body.Bytes(), &body)
			return w.Code, body.Code
		}
		issueCurrent := func() string {
			var current user.User
			if err := tx.First(&current, member.ID).Error; err != nil {
				t.Fatal(err)
			}
			token, err := signer.SignVersioned(
				current.ID,
				current.TenantID,
				jwt.Role(current.Role),
				current.SessionVersion,
				time.Hour,
			)
			if err != nil {
				t.Fatal(err)
			}
			return token
		}
		assertRequest := func(token string, wantStatus int) {
			t.Helper()
			gotStatus, gotCode := request(token)
			if gotStatus != wantStatus {
				t.Fatalf("请求状态=%d code=%q，期望=%d", gotStatus, gotCode, wantStatus)
			}
			if wantStatus == http.StatusUnauthorized && gotCode != "session_revoked" {
				t.Fatalf("失效请求 code=%q，期望 session_revoked", gotCode)
			}
		}

		initialToken := issueCurrent()
		assertRequest(initialToken, http.StatusNoContent)

		if err := users.SetStatus(member.ID, 0); err != nil {
			t.Fatal(err)
		}
		assertRequest(initialToken, http.StatusUnauthorized)

		if err := users.SetStatus(member.ID, 1); err != nil {
			t.Fatal(err)
		}
		assertRequest(initialToken, http.StatusUnauthorized)
		reenabledToken := issueCurrent()
		assertRequest(reenabledToken, http.StatusNoContent)

		if err := users.SetPassword(member.ID, "replacement-password"); err != nil {
			t.Fatal(err)
		}
		assertRequest(reenabledToken, http.StatusUnauthorized)
		passwordToken := issueCurrent()
		assertRequest(passwordToken, http.StatusNoContent)

		if err := users.SetRole(member.ID, jwt.RoleOrgAdmin); err != nil {
			t.Fatal(err)
		}
		assertRequest(passwordToken, http.StatusUnauthorized)
		assertRequest(issueCurrent(), http.StatusNoContent)

		return errRollback
	})
	if err != nil && !errors.Is(err, errRollback) {
		t.Fatal(err)
	}
}
