package metric

import (
	"errors"
	"testing"

	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
)

func TestResolveCredentialExecutionRouteDoesNotRequireCredentialEgressMetadata(t *testing.T) {
	svc := &Service{}
	_, _, err := svc.resolveCredentialExecutionRoute(&platformaccount.Account{TenantID: 7})
	if !errors.Is(err, ErrProxyUnavailable) {
		t.Fatalf("resolve current route err=%v, want ErrProxyUnavailable", err)
	}
}

func TestResolveCredentialExecutionRouteRejectsNilAccount(t *testing.T) {
	svc := &Service{}
	_, _, err := svc.resolveCredentialExecutionRoute(nil)
	if !errors.Is(err, ErrProxyUnavailable) {
		t.Fatalf("resolve nil account err=%v, want ErrProxyUnavailable", err)
	}
}
