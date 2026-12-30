package selfmedia

import "testing"

// TestLoginURLAddr 预检地址解析:按 scheme 补默认端口;解析不出来必须返回空串
// (预检是兜底诊断,绝不因 URL 形态问题拦下正常登录流程)。
func TestLoginURLAddr(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"https://passport.csdn.net/v1/register/pc/login", "passport.csdn.net:443"},
		{"http://example.com/login", "example.com:80"},
		{"https://example.com:8443/login", "example.com:8443"},
		{"", ""},
		{"::::not-a-url", ""},
	}
	for _, c := range cases {
		if got := loginURLAddr(c.in); got != c.want {
			t.Errorf("loginURLAddr(%q)=%q,期望 %q", c.in, got, c.want)
		}
	}
}

func TestActorCanAccessOwnedResource(t *testing.T) {
	const (
		tenantA = int64(11)
		tenantB = int64(12)
		userA   = int64(101)
		userB   = int64(102)
	)
	tests := []struct {
		name           string
		actorTenant    int64
		actorUser      int64
		tenantWide     bool
		resourceTenant int64
		createdBy      int64
		want           bool
	}{
		{name: "member owns resource", actorTenant: tenantA, actorUser: userA, resourceTenant: tenantA, createdBy: userA, want: true},
		{name: "same tenant different member", actorTenant: tenantA, actorUser: userA, resourceTenant: tenantA, createdBy: userB},
		{name: "member cannot see historical owner zero", actorTenant: tenantA, actorUser: userA, resourceTenant: tenantA, createdBy: 0},
		{name: "member cross tenant", actorTenant: tenantA, actorUser: userA, resourceTenant: tenantB, createdBy: userA},
		{name: "admin sees same tenant member", actorTenant: tenantA, actorUser: userA, tenantWide: true, resourceTenant: tenantA, createdBy: userB, want: true},
		{name: "admin still blocked cross tenant", actorTenant: tenantA, actorUser: userA, tenantWide: true, resourceTenant: tenantB, createdBy: userB},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := actorCanAccessOwnedResource(tt.actorTenant, tt.actorUser, tt.tenantWide, tt.resourceTenant, tt.createdBy)
			if got != tt.want {
				t.Fatalf("actorCanAccessOwnedResource()=%v, want %v", got, tt.want)
			}
		})
	}
}
