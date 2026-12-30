package crypto

import (
	"strings"
	"testing"
)

func TestGenPassword(t *testing.T) {
	// 长度下限:小于 10 提升到 10。
	if got, _ := GenPassword(4); len(got) != 10 {
		t.Fatalf("GenPassword(4) 长度应被提升到 10,实际 %d", len(got))
	}
	if got, _ := GenPassword(14); len(got) != 14 {
		t.Fatalf("GenPassword(14) 长度应为 14,实际 %d", len(got))
	}

	// 字符集:只允许安全字符,且不含易混淆 0/O/1/l/I。
	for _, bad := range []string{"0", "O", "1", "l", "I"} {
		p, _ := GenPassword(64)
		if strings.Contains(p, bad) {
			t.Errorf("密码不应含易混淆字符 %q: %s", bad, p)
		}
	}
	p, _ := GenPassword(200)
	for _, ch := range p {
		if !strings.ContainsRune(pwAlphabet, ch) {
			t.Errorf("出现字符集外字符: %q", ch)
		}
	}

	// 唯一性:连续生成不应重复(熵足够)。
	seen := map[string]bool{}
	for range 1000 {
		v, err := GenPassword(14)
		if err != nil {
			t.Fatal(err)
		}
		if seen[v] {
			t.Fatalf("1000 次生成出现重复: %s", v)
		}
		seen[v] = true
	}
}
