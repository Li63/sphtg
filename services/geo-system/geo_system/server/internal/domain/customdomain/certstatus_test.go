package customdomain

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// writeTestCert 在 dir/<domain>/ 下落一张自签 fullchain.pem(可选 .manual 标记),供状态机读取测试。
func writeTestCert(t *testing.T, dir, domain string, notAfter time.Time, manual bool) {
	t.Helper()
	d := filepath.Join(dir, domain)
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: domain},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     notAfter,
		DNSNames:     []string{domain},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	if err := os.WriteFile(filepath.Join(d, "fullchain.pem"), pemBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if manual {
		if err := os.WriteFile(filepath.Join(d, ".manual"), []byte("1"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func ptr(tm time.Time) *time.Time { return &tm }

func TestBuildDomainTLSStatus_Unbound(t *testing.T) {
	st := BuildDomainTLSStatus(TLSStatusInput{Domain: "", CertDir: t.TempDir()})
	if st.State != "unbound" {
		t.Fatalf("state = %q, want unbound", st.State)
	}
}

func TestBuildDomainTLSStatus_Awaiting(t *testing.T) {
	st := BuildDomainTLSStatus(TLSStatusInput{
		Domain:   "crm.example.com",
		Eligible: false,
		Blockers: []string{"完成 DNS 校验", "填写 ICP 备案号"},
		CertDir:  t.TempDir(), // 空目录 = 无证书
		Now:      time.Now(),
	})
	if st.State != "awaiting" {
		t.Fatalf("state = %q, want awaiting", st.State)
	}
	if st.CertIssued {
		t.Fatalf("CertIssued = true, want false")
	}
	if len(st.Blockers) != 2 {
		t.Fatalf("blockers = %v, want 2 entries", st.Blockers)
	}
}

func TestBuildDomainTLSStatus_Issuing(t *testing.T) {
	since := time.Now().Add(-2 * time.Minute) // 刚满足条件不久
	st := BuildDomainTLSStatus(TLSStatusInput{
		Domain:        "crm.example.com",
		Eligible:      true,
		EligibleSince: ptr(since),
		CertDir:       t.TempDir(),
		Now:           time.Now(),
	})
	if st.State != "issuing" {
		t.Fatalf("state = %q, want issuing", st.State)
	}
	if st.WaitedSecs == nil || *st.WaitedSecs < 100 {
		t.Fatalf("WaitedSecs = %v, want ~120", st.WaitedSecs)
	}
	if st.EtaSecs == nil || *st.EtaSecs <= 0 {
		t.Fatalf("EtaSecs = %v, want positive upper bound", st.EtaSecs)
	}
}

func TestBuildDomainTLSStatus_Delayed(t *testing.T) {
	since := time.Now().Add(-30 * time.Minute) // 远超 cron 周期 + 余量仍无证书
	st := BuildDomainTLSStatus(TLSStatusInput{
		Domain:        "crm.example.com",
		Eligible:      true,
		EligibleSince: ptr(since),
		CertDir:       t.TempDir(),
		Now:           time.Now(),
	})
	if st.State != "delayed" {
		t.Fatalf("state = %q, want delayed", st.State)
	}
}

func TestBuildDomainTLSStatus_Issued(t *testing.T) {
	dir := t.TempDir()
	domain := "crm.example.com"
	notAfter := time.Now().Add(60 * 24 * time.Hour)
	writeTestCert(t, dir, domain, notAfter, false)

	st := BuildDomainTLSStatus(TLSStatusInput{
		Domain:   domain,
		Eligible: true, // 即便满足条件,落盘已有证书优先判为 issued
		CertDir:  dir,
		Now:      time.Now(),
	})
	if st.State != "issued" {
		t.Fatalf("state = %q, want issued", st.State)
	}
	if !st.CertIssued || st.Manual {
		t.Fatalf("CertIssued=%v Manual=%v, want true/false", st.CertIssued, st.Manual)
	}
	if st.NotAfter == "" || st.DaysRemaining == nil {
		t.Fatalf("expiry not parsed: NotAfter=%q DaysRemaining=%v", st.NotAfter, st.DaysRemaining)
	}
	if *st.DaysRemaining < 55 || *st.DaysRemaining > 60 {
		t.Fatalf("DaysRemaining = %d, want ~59", *st.DaysRemaining)
	}
}

func TestBuildDomainTLSStatus_Manual(t *testing.T) {
	dir := t.TempDir()
	domain := "crm.example.com"
	writeTestCert(t, dir, domain, time.Now().Add(365*24*time.Hour), true)

	st := BuildDomainTLSStatus(TLSStatusInput{
		Domain:  domain,
		CertDir: dir,
		Now:     time.Now(),
	})
	if st.State != "manual" {
		t.Fatalf("state = %q, want manual", st.State)
	}
	if !st.Manual {
		t.Fatalf("Manual = false, want true")
	}
}

// TestReadCertFile_PathTraversalGuard 非法域名(含路径穿越)不得拼出目录、必须返回零值。
func TestReadCertFile_PathTraversalGuard(t *testing.T) {
	for _, bad := range []string{"../etc", "a/b", "..", "no-dot", ""} {
		cf := ReadCertFile(t.TempDir(), bad)
		if cf.Exists || cf.Manual {
			t.Fatalf("domain %q: got %+v, want zero value", bad, cf)
		}
	}
}
