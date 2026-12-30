package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/user"
	"github.com/yuanxujie/geo-system/internal/pkg/jwt"
)

type fakeUserService struct {
	rows             []user.User
	users            map[int64]*user.User
	listOpts         user.ListOpts
	createInput      user.CreateInput
	setStatusCalls   int
	setPasswordCalls int
	deleteCalls      int
}

func (f *fakeUserService) List(opts user.ListOpts) ([]user.User, int64, error) {
	f.listOpts = opts
	rows := make([]user.User, 0, len(f.rows))
	for _, row := range f.rows {
		if opts.TenantID != nil && row.TenantID != *opts.TenantID {
			continue
		}
		if opts.Role != "" && row.Role != opts.Role {
			continue
		}
		rows = append(rows, row)
	}
	return rows, int64(len(rows)), nil
}

func (f *fakeUserService) Create(in user.CreateInput) (*user.User, error) {
	f.createInput = in
	return &user.User{
		ID:          101,
		TenantID:    in.TenantID,
		Username:    in.Username,
		Email:       in.Email,
		Role:        string(in.Role),
		DisplayName: in.DisplayName,
		Status:      1,
	}, nil
}

func (f *fakeUserService) Get(id int64) (*user.User, error) {
	u, ok := f.users[id]
	if !ok {
		return nil, gorm.ErrRecordNotFound
	}
	copy := *u
	return &copy, nil
}

func (f *fakeUserService) SetPassword(_ int64, _ string) error {
	f.setPasswordCalls++
	return nil
}

func (f *fakeUserService) SetStatus(_ int64, _ int8) error {
	f.setStatusCalls++
	return nil
}

func (f *fakeUserService) Delete(_ int64) error {
	f.deleteCalls++
	return nil
}

func portalUserTestContext(method, path, body string, tenantID int64) (*gin.Context, *httptest.ResponseRecorder) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(method, path, bytes.NewBufferString(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(middleware.ContextKeyClaims, &jwt.GeoClaims{
		UserID:   1,
		TenantID: tenantID,
		Role:     string(jwt.RoleOrgAdmin),
	})
	return c, w
}

func TestPortalCreateForcesCallerTenantAndOrgUserRole(t *testing.T) {
	gin.SetMode(gin.TestMode)
	fake := &fakeUserService{}
	h := &UserHandler{Svc: fake}
	c, w := portalUserTestContext(http.MethodPost, "/api/v1/portal/users", `{
		"email":"member@example.com",
		"display_name":"Member",
		"password":"password123",
		"tenant_id":999,
		"role":"org_admin",
		"username":"forged"
	}`, 12)

	h.PortalCreate(c)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	if fake.createInput.TenantID != 12 || fake.createInput.Role != jwt.RoleOrgUser {
		t.Fatalf("create scope = tenant %d role %q, want tenant 12 role org_user", fake.createInput.TenantID, fake.createInput.Role)
	}
	if fake.createInput.Username != "member@example.com" || fake.createInput.Email != "member@example.com" {
		t.Fatalf("unexpected account identity: %+v", fake.createInput)
	}
}

func TestPortalListForcesCallerTenantAndOrgUserRole(t *testing.T) {
	gin.SetMode(gin.TestMode)
	fake := &fakeUserService{rows: []user.User{
		{ID: 1, TenantID: 12, Role: string(jwt.RoleOrgUser), Email: "member@example.com"},
		{ID: 2, TenantID: 12, Role: string(jwt.RoleOrgAdmin), Email: "owner@example.com"},
		{ID: 3, TenantID: 99, Role: string(jwt.RoleOrgUser), Email: "other@example.com"},
	}}
	h := &UserHandler{Svc: fake}
	c, w := portalUserTestContext(http.MethodGet, "/api/v1/portal/users?role=org_admin", "", 12)

	h.PortalList(c)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	if fake.listOpts.TenantID == nil || *fake.listOpts.TenantID != 12 || fake.listOpts.Role != string(jwt.RoleOrgUser) {
		t.Fatalf("list scope = %+v, want tenant 12 role org_user", fake.listOpts)
	}
	var body struct {
		Items []user.User `json:"items"`
		Total int         `json:"total"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if body.Total != 1 || len(body.Items) != 1 || body.Items[0].ID != 1 {
		t.Fatalf("unexpected list response: %+v", body)
	}
}

func TestPortalMemberMutationsRejectCrossTenantAndOwnerTargets(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tests := []struct {
		name       string
		target     user.User
		wantStatus int
		invoke     func(*UserHandler, *gin.Context)
		method     string
		body       string
	}{
		{
			name:       "status cross tenant",
			target:     user.User{ID: 20, TenantID: 99, Role: string(jwt.RoleOrgUser)},
			wantStatus: http.StatusNotFound,
			invoke:     func(h *UserHandler, c *gin.Context) { h.PortalSetStatus(c) },
			method:     http.MethodPatch,
			body:       `{"status":0}`,
		},
		{
			name:       "status owner target",
			target:     user.User{ID: 20, TenantID: 12, Role: string(jwt.RoleOrgAdmin)},
			wantStatus: http.StatusForbidden,
			invoke:     func(h *UserHandler, c *gin.Context) { h.PortalSetStatus(c) },
			method:     http.MethodPatch,
			body:       `{"status":0}`,
		},
		{
			name:       "password cross tenant",
			target:     user.User{ID: 20, TenantID: 99, Role: string(jwt.RoleOrgUser)},
			wantStatus: http.StatusNotFound,
			invoke:     func(h *UserHandler, c *gin.Context) { h.PortalResetPassword(c) },
			method:     http.MethodPost,
			body:       `{}`,
		},
		{
			name:       "password owner target",
			target:     user.User{ID: 20, TenantID: 12, Role: string(jwt.RoleOrgAdmin)},
			wantStatus: http.StatusForbidden,
			invoke:     func(h *UserHandler, c *gin.Context) { h.PortalResetPassword(c) },
			method:     http.MethodPost,
			body:       `{}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := &fakeUserService{users: map[int64]*user.User{20: &tt.target}}
			h := &UserHandler{Svc: fake}
			c, w := portalUserTestContext(tt.method, "/api/v1/portal/users/20", tt.body, 12)
			c.Params = gin.Params{{Key: "id", Value: "20"}}

			tt.invoke(h, c)

			if w.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d, body = %s", w.Code, tt.wantStatus, w.Body.String())
			}
			if fake.setStatusCalls != 0 || fake.setPasswordCalls != 0 {
				t.Fatalf("mutation reached service: status=%d password=%d", fake.setStatusCalls, fake.setPasswordCalls)
			}
		})
	}
}
