package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/domain/selfmedia"
)

func TestAdminDesktopAutoApprovalListsNewPlatformsAsRevokedWithoutEvents(t *testing.T) {
	conn, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	db, err := gorm.Open(mysql.New(mysql.Config{Conn: conn, SkipInitializeWithVersion: true}),
		&gorm.Config{DisableAutomaticPing: true})
	if err != nil {
		t.Fatal(err)
	}
	codes := []string{"csdn", "baijiahao", "sohu", "toutiao", "jianshu", "zhihu", "eastmoney"}
	for _, code := range codes {
		mock.ExpectQuery("SELECT .* FROM `desktop_platform_auto_approval_states`").
			WithArgs(code, 1).
			WillReturnRows(sqlmock.NewRows([]string{"platform_code", "status", "event_id"}))
	}
	svc := selfmedia.NewService(db, nil, nil, nil, nil, nil, nil, "", "", zap.NewNop())
	defer svc.Shutdown()
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	(&SelfMediaHandler{Svc: svc}).AdminListDesktopAutoApproval(ctx)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status=%d response=%s", recorder.Code, recorder.Body.String())
	}
	var response struct {
		Items []selfmedia.DesktopAutoApproval `json:"items"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if len(response.Items) != len(codes) {
		t.Fatalf("listed %d platforms, want %d", len(response.Items), len(codes))
	}
	for i, item := range response.Items {
		if item.PlatformCode != codes[i] || item.Status != selfmedia.DesktopAutoRevoked {
			t.Fatalf("item %d=%+v, want %s revoked", i, item, codes[i])
		}
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
