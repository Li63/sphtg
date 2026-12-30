// Package crypto 提供基于 AES-256-GCM 的对称加密能力。
//
// 设计：
//   - master_key 从 config.Crypto.MasterKey 注入；hex 编码 32 字节 (= 64 hex chars)
//   - 每次 Encrypt 生成新随机 nonce（12 字节）
//   - 密文格式：base64( nonce || ciphertext || gcm_tag )
//   - 解密时从密文头部取出 nonce
//
// 应用：
//   - sale_api_provider.api_key_cipher (LLM API key)
//   - sale_platform_account.cookies_cipher (平台 cookies)
//   - 任何敏感字段
package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
)

// keyLen AES-256 要求 32 字节密钥。
const keyLen = 32

// Cipher AES-256-GCM 加解密器。
type Cipher struct {
	aead cipher.AEAD
}

// New 用 hex 编码的 master key 构造 Cipher。
// hexKey 必须是 64 个 hex 字符（= 32 字节）。
func New(hexKey string) (*Cipher, error) {
	key, err := hex.DecodeString(hexKey)
	if err != nil {
		return nil, fmt.Errorf("decode master_key hex: %w", err)
	}
	if len(key) != keyLen {
		return nil, fmt.Errorf("master_key length: want %d bytes (64 hex chars), got %d", keyLen, len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("aes new cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("gcm new: %w", err)
	}
	return &Cipher{aead: aead}, nil
}

// Encrypt 加密 plaintext，返回 base64 编码的 (nonce || ciphertext || tag)。无附加数据(AAD)。
func (c *Cipher) Encrypt(plaintext []byte) (string, error) {
	return c.EncryptWithAAD(plaintext, nil)
}

// EncryptWithAAD 带「附加认证数据(AAD)」加密：AAD 不进密文,但参与 GCM 认证 —— 解密时必须传入【相同】AAD 才能成功。
//
// 用途=域分隔(domain separation):不同用途的密文打不同 AAD(如模板用 "prompt-template"),
// 使「只该解模板的解密器」无法解开用别的 AAD(或无 AAD)加密的机密字段(api_key/cookies 等),
// 即便它们共用同一把 master_key。收敛「解密 oracle」的爆炸半径。
func (c *Cipher) EncryptWithAAD(plaintext, aad []byte) (string, error) {
	nonce := make([]byte, c.aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", fmt.Errorf("gen nonce: %w", err)
	}
	// Seal 会把 nonce 作为 prefix 写入 dst：第一个参数是 dst，nonce 是第二个。
	// 这里手动 prefix nonce 让密文格式自描述。
	sealed := c.aead.Seal(nil, nonce, plaintext, aad)
	buf := make([]byte, 0, len(nonce)+len(sealed))
	buf = append(buf, nonce...)
	buf = append(buf, sealed...)
	return base64.StdEncoding.EncodeToString(buf), nil
}

// Decrypt 解密 base64 (nonce || ciphertext || tag)。无附加数据(AAD)。
func (c *Cipher) Decrypt(b64 string) ([]byte, error) {
	return c.DecryptWithAAD(b64, nil)
}

// DecryptWithAAD 带 AAD 解密：必须与加密时传入的 AAD 完全一致,否则 GCM 认证失败返回 error。
func (c *Cipher) DecryptWithAAD(b64 string, aad []byte) ([]byte, error) {
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return nil, fmt.Errorf("base64 decode: %w", err)
	}
	ns := c.aead.NonceSize()
	if len(raw) < ns+c.aead.Overhead() {
		return nil, errors.New("ciphertext too short")
	}
	nonce, sealed := raw[:ns], raw[ns:]
	plain, err := c.aead.Open(nil, nonce, sealed, aad)
	if err != nil {
		return nil, fmt.Errorf("gcm open: %w", err)
	}
	return plain, nil
}

// GenerateMasterKey 生成一个新的 hex 编码 master key（64 hex 字符 = 32 字节）。
// 用于安装向导自动生成密钥。
func GenerateMasterKey() (string, error) {
	b := make([]byte, keyLen)
	if _, err := io.ReadFull(rand.Reader, b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
