package crypto

import (
	"bytes"
	"testing"
)

func TestRoundTrip(t *testing.T) {
	key, err := GenerateMasterKey()
	if err != nil {
		t.Fatalf("gen key: %v", err)
	}
	c, err := New(key)
	if err != nil {
		t.Fatalf("new cipher: %v", err)
	}

	plain := []byte("sk-deepseek-abcd1234567890")
	ct, err := c.Encrypt(plain)
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	if ct == "" {
		t.Fatal("empty ciphertext")
	}

	got, err := c.Decrypt(ct)
	if err != nil {
		t.Fatalf("decrypt: %v", err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatalf("roundtrip mismatch: got %q want %q", got, plain)
	}
}

func TestRejectsWrongKeyLength(t *testing.T) {
	for _, hex := range []string{"", "abcd", "deadbeef"} {
		if _, err := New(hex); err == nil {
			t.Errorf("New(%q) should fail", hex)
		}
	}
}

func TestRejectsCorruptedCiphertext(t *testing.T) {
	key, _ := GenerateMasterKey()
	c, _ := New(key)
	ct, _ := c.Encrypt([]byte("hello"))

	// 篡改一个字符
	tampered := ct[:len(ct)-2] + "AA"
	if _, err := c.Decrypt(tampered); err == nil {
		t.Fatal("expected gcm open to fail on tampered ciphertext")
	}
}

func TestDifferentNoncesPerCall(t *testing.T) {
	key, _ := GenerateMasterKey()
	c, _ := New(key)
	a, _ := c.Encrypt([]byte("same input"))
	b, _ := c.Encrypt([]byte("same input"))
	if a == b {
		t.Fatal("nonces must differ → ciphertext must differ")
	}
}

// TestAADDomainSeparation 锁定「域分隔」安全属性(防复刻 S2):
// 用 AAD 加密的密文,只能用【相同】AAD 解开;用别的 AAD 或无 AAD 解密必须失败。
// 这正是 applyEncTemplate 只能解模板密文、解不开 api_key/cookie(nil-AAD)密文的根据。
func TestAADDomainSeparation(t *testing.T) {
	key, _ := GenerateMasterKey()
	c, _ := New(key)
	plain := []byte("受保护的提示词模板正文 {{topic}}")
	aad := []byte("prompt-template")

	ct, err := c.EncryptWithAAD(plain, aad)
	if err != nil {
		t.Fatalf("encrypt with aad: %v", err)
	}

	// 同 AAD 解密:成功且一致。
	got, err := c.DecryptWithAAD(ct, aad)
	if err != nil {
		t.Fatalf("decrypt with same aad should succeed: %v", err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatalf("aad roundtrip mismatch: got %q want %q", got, plain)
	}

	// 无 AAD(模拟 api_key/cookie 解密路径)解模板密文:必须失败。
	if _, err := c.Decrypt(ct); err == nil {
		t.Fatal("decrypt without aad must fail on aad-sealed ciphertext (domain separation broken)")
	}
	// 错误 AAD:必须失败。
	if _, err := c.DecryptWithAAD(ct, []byte("api-key")); err == nil {
		t.Fatal("decrypt with wrong aad must fail (domain separation broken)")
	}

	// 反向:无 AAD 加密(api_key/cookie 的现有口径)的密文,用模板 AAD 解必须失败 ——
	// 即 applyEncTemplate 拿到 api_key 密文也解不开。
	nilAADct, _ := c.Encrypt(plain)
	if _, err := c.DecryptWithAAD(nilAADct, aad); err == nil {
		t.Fatal("template-aad decrypt must fail on nil-aad (api_key-style) ciphertext")
	}
}
