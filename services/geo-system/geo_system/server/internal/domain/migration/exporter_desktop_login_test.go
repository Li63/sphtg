package migration

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/pkg/crypto"
)

func TestExportDecryptsAADBoundPlatformCredential(t *testing.T) {
	cipher, err := crypto.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	bundle := platform.CookieBundle{SchemaVersion: 2, Domain: "https://example.com"}
	plain, err := json.Marshal(bundle)
	if err != nil {
		t.Fatal(err)
	}
	aad := []byte(fmt.Sprintf("platform-account:v2:%d:%d:%s:%d", 7, 11, "demo", 3))
	cipherText, err := cipher.EncryptWithAAD(plain, aad)
	if err != nil {
		t.Fatal(err)
	}
	row := map[string]any{
		"id": int64(11), "tenant_id": int64(7), "platform_code": []byte("demo"),
		"credential_version": int64(3), "bundle_schema_version": int64(2),
	}
	svc := NewExportService(nil, cipher, "", "", nil)
	got, err := svc.decryptSecretForExport(TableSpec{Table: "platform_accounts"}, "cookies_cipher", row, cipherText)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(plain) {
		t.Fatalf("unexpected plaintext: %s", got)
	}
	if row["credential_version"] != int64(0) || row["bundle_schema_version"] != int64(1) {
		t.Fatalf("destination metadata was not downgraded: %#v", row)
	}
}
