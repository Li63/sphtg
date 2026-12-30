package platformaccount

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/yuanxujie/geo-system/internal/pkg/crypto"
)

func TestSensitiveConfigDecryptAndResponseRedaction(t *testing.T) {
	cipher, err := crypto.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	plain := []byte("{\"contact_phone\":\"13800138000\",\"business_address\":\"测试地址\"}")
	cipherText, err := cipher.Encrypt(plain)
	if err != nil {
		t.Fatal(err)
	}
	svc := NewService(nil, cipher)
	account := &Account{ID: 7, SensitiveConfigCipher: cipherText}

	values, err := svc.DecodeSensitiveConfig(account)
	if err != nil {
		t.Fatal(err)
	}
	if values["contact_phone"] != "13800138000" || values["business_address"] != "测试地址" {
		t.Fatalf("解密结果不一致:%v", values)
	}
	state, err := svc.SensitiveConfigState(account)
	if err != nil {
		t.Fatal(err)
	}
	account.SensitiveConfig = state
	response, err := json.Marshal(account)
	if err != nil {
		t.Fatal(err)
	}
	text := string(response)
	if strings.Contains(text, "13800138000") || strings.Contains(text, "测试地址") || strings.Contains(text, cipherText) {
		t.Fatalf("账号响应泄漏敏感值:%s", text)
	}
	if !strings.Contains(text, "\"contact_phone\":{\"has_value\":true}") ||
		!strings.Contains(text, "\"business_address\":{\"has_value\":true}") {
		t.Fatalf("账号响应缺少 has_value 状态:%s", text)
	}
}

func TestSensitiveConfigEmptyLegacyRow(t *testing.T) {
	cipher, _ := crypto.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	svc := NewService(nil, cipher)
	for _, cipherText := range []string{"", "   "} {
		values, err := svc.DecodeSensitiveConfig(&Account{SensitiveConfigCipher: cipherText})
		if err != nil || len(values) != 0 {
			t.Fatalf("历史空列应兼容为空 map,values=%v err=%v", values, err)
		}
	}
}
