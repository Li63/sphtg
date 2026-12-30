package convert

import (
	"strings"
	"testing"

	"github.com/yuanxujie/geo-system/internal/pkg/crypto"
)

func TestInClause(t *testing.T) {
	ph, args := inClause([]int64{7})
	if ph != "?" || len(args) != 1 || args[0].(int64) != 7 {
		t.Fatalf("single: ph=%q args=%v", ph, args)
	}
	ph, args = inClause([]int64{3, 9, 12})
	if ph != "?,?,?" {
		t.Fatalf("multi placeholders=%q", ph)
	}
	if len(args) != 3 || args[0].(int64) != 3 || args[2].(int64) != 12 {
		t.Fatalf("multi args=%v", args)
	}
}

// ValidateMasterKey 必须在「连库之前」就拦下格式非法的 master_key:
// crypto.New 对非 64-hex 直接报错,故传 nil DB 也不会被触达(若被触达会 panic)。
func TestValidateMasterKey_RejectsMalformedKeyBeforeDB(t *testing.T) {
	for _, bad := range []string{"", "not-hex", "abcd", strings.Repeat("z", 64)} {
		ok, tested, err := ValidateMasterKey(nil, bad)
		if err == nil {
			t.Fatalf("key %q: 期望格式错误,得 ok=%v tested=%v err=nil", bad, ok, tested)
		}
		if ok || tested {
			t.Fatalf("key %q: 格式错误时不应声称已校验/通过 (ok=%v tested=%v)", bad, ok, tested)
		}
	}
}

// 文档化 ValidateMasterKey 的核心前提:同 key 能解、异 key 解不开(AES-256-GCM 认证)。
// 这是「试解密校验」成立的依据——本测不连库,仅验证底层 cipher 行为契约。
func TestMasterKeyTrialDecryptContract(t *testing.T) {
	k1, _ := crypto.GenerateMasterKey()
	k2, _ := crypto.GenerateMasterKey()
	c1, err := crypto.New(k1)
	if err != nil {
		t.Fatal(err)
	}
	ct, err := c1.Encrypt([]byte("node-local-secret"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c1.Decrypt(ct); err != nil {
		t.Fatalf("同密钥应能解开: %v", err)
	}
	c2, _ := crypto.New(k2)
	if _, err := c2.Decrypt(ct); err == nil {
		t.Fatal("异密钥不应解开(否则试解密校验会假阳)")
	}
}
