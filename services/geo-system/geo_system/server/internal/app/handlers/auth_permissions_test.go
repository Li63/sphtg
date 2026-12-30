package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	gojwt "github.com/golang-jwt/jwt/v5"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/pkg/jwt"
)

func TestPortalMePermissions(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tests := []struct {
		role     jwt.Role
		readOnly bool
	}{
		{role: jwt.RoleOrgAdmin, readOnly: false},
		{role: jwt.RoleOrgUser, readOnly: true},
	}
	for _, tt := range tests {
		t.Run(string(tt.role), func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/portal/me", nil)
			c.Set(middleware.ContextKeyClaims, &jwt.GeoClaims{
				UserID:   7,
				TenantID: 12,
				Role:     string(tt.role),
				RegisteredClaims: gojwt.RegisteredClaims{
					ExpiresAt: gojwt.NewNumericDate(time.Now().Add(time.Hour)),
				},
			})

			(&AuthHandler{}).PortalMe(c)
			if w.Code != http.StatusOK {
				t.Fatalf("status = %d, want %d", w.Code, http.StatusOK)
			}
			var body struct {
				Permissions struct {
					ReadOnly        bool `json:"read_only"`
					ManageMembers   bool `json:"manage_members"`
					BindSelfmedia   bool `json:"bind_selfmedia"`
					ViewFinance     bool `json:"view_finance"`
					ViewMediaSquare bool `json:"view_media_square"`
				} `json:"permissions"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode response: %v", err)
			}
			p := body.Permissions
			if p.ReadOnly != tt.readOnly || p.ManageMembers == tt.readOnly ||
				!p.BindSelfmedia || p.ViewFinance == tt.readOnly || p.ViewMediaSquare == tt.readOnly {
				t.Fatalf("unexpected permissions: %+v", p)
			}
		})
	}
}
