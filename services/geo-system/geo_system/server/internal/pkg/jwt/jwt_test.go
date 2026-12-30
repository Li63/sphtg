package jwt

import (
	"testing"
	"time"
)

func TestSignAndParse(t *testing.T) {
	s, err := New("test-secret-must-be-long-enough", "geo-server")
	if err != nil {
		t.Fatalf("new signer: %v", err)
	}

	tok, err := s.Sign(42, 7, RoleOrgAdmin, time.Hour)
	if err != nil {
		t.Fatalf("sign: %v", err)
	}

	claims, err := s.Parse(tok)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if claims.UserID != 42 || claims.TenantID != 7 || claims.Role != string(RoleOrgAdmin) {
		t.Fatalf("claims mismatch: %+v", claims)
	}
}

func TestSignVersionedAndParse(t *testing.T) {
	s, err := New("test-secret-must-be-long-enough", "geo-server")
	if err != nil {
		t.Fatalf("new signer: %v", err)
	}
	tok, err := s.SignVersioned(42, 7, RoleOrgUser, 3, time.Hour)
	if err != nil {
		t.Fatalf("sign versioned: %v", err)
	}
	claims, err := s.Parse(tok)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if claims.SessionVersion != 3 {
		t.Fatalf("session version = %d, want 3", claims.SessionVersion)
	}
}

func TestSignImpersonatedVersionedAndParse(t *testing.T) {
	s, err := New("test-secret-must-be-long-enough", "geo-server")
	if err != nil {
		t.Fatalf("new signer: %v", err)
	}
	tok, err := s.SignImpersonatedVersioned(42, 7, RoleOrgAdmin, 9, 3, time.Hour)
	if err != nil {
		t.Fatalf("sign impersonated versioned: %v", err)
	}
	claims, err := s.Parse(tok)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if claims.SessionVersion != 9 || claims.Impersonator != 3 {
		t.Fatalf("claims mismatch: %+v", claims)
	}
}

func TestRejectsExpired(t *testing.T) {
	s, _ := New("test-secret-must-be-long-enough", "geo-server")
	tok, _ := s.Sign(1, 1, RoleOrgUser, time.Millisecond)
	time.Sleep(20 * time.Millisecond)
	if _, err := s.Parse(tok); err == nil {
		t.Fatal("expected expired error")
	}
}

func TestRejectsWrongIssuer(t *testing.T) {
	a, _ := New("test-secret", "issuer-a")
	b, _ := New("test-secret", "issuer-b")
	tok, _ := a.Sign(1, 1, RoleOrgUser, time.Hour)
	if _, err := b.Parse(tok); err == nil {
		t.Fatal("expected issuer mismatch")
	}
}

func TestRejectsInvalidRole(t *testing.T) {
	s, _ := New("k", "geo-server")
	if _, err := s.Sign(1, 1, Role("admin"), time.Hour); err == nil {
		t.Fatal("expected invalid role rejected")
	}
}

func TestRejectsZeroTTL(t *testing.T) {
	s, _ := New("k", "geo-server")
	if _, err := s.Sign(1, 1, RoleOrgUser, 0); err == nil {
		t.Fatal("expected zero ttl rejected")
	}
}

func TestAudienceScopedTokenCannotBeParsedAsPortalToken(t *testing.T) {
	signer, err := New("test-secret-that-is-long-enough", "geo-test")
	if err != nil {
		t.Fatal(err)
	}
	token, err := signer.SignVersionedAudience(7, 9, RoleOrgAdmin, 3, "geo-desktop", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	claims, err := signer.ParseAudience(token, "geo-desktop")
	if err != nil || claims.UserID != 7 || claims.TenantID != 9 {
		t.Fatalf("desktop parse failed: claims=%+v err=%v", claims, err)
	}
	if _, err := signer.ParseAudience(token, "other-audience"); err == nil {
		t.Fatal("expected wrong audience to be rejected")
	}
	if _, err := signer.Parse(token); err == nil {
		t.Fatal("expected audience-scoped token to be rejected by portal parser")
	}
}

func TestTokensIssuedInSameSecondAreUnique(t *testing.T) {
	signer, err := New("test-secret-that-is-long-enough", "geo-test")
	if err != nil {
		t.Fatal(err)
	}
	first, err := signer.SignVersionedAudience(7, 9, RoleOrgUser, 3, "geo-desktop", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	second, err := signer.SignVersionedAudience(7, 9, RoleOrgUser, 3, "geo-desktop", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if first == second {
		t.Fatal("separately issued tokens must have distinct jti values")
	}
}
