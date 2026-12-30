package crypto

import "crypto/rand"

// pwAlphabet 去除易混淆字符(0/O、1/l/I)的安全字符集,便于人工转述自动下发的初始密码。
const pwAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789@#%+="

// GenPassword 生成 n 位强随机密码(crypto/rand)。用于"留空自动生成初始密码"的场景:
// 仅在创建响应里回显一次,库内只存 bcrypt 哈希(与 license_key 同理)。
// n<10 视为 10,保证最低强度;采用拒绝采样消除取模偏置。
func GenPassword(n int) (string, error) {
	if n < 10 {
		n = 10
	}
	alen := len(pwAlphabet)
	// 只接受落在 [0, limit) 的随机字节,丢弃尾部偏置区,使每个字符等概率。
	limit := 256 - (256 % alen)
	out := make([]byte, n)
	buf := make([]byte, 1)
	for i := 0; i < n; {
		if _, err := rand.Read(buf); err != nil {
			return "", err
		}
		if int(buf[0]) >= limit {
			continue
		}
		out[i] = pwAlphabet[int(buf[0])%alen]
		i++
	}
	return string(out), nil
}
