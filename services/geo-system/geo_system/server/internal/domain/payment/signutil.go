package payment

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"sort"
	"strings"
)

// 通道签名通用工具:RSA 密钥解析 + RSA-SHA256(RSA2)签名/验签 + 待签名串拼接。
// 被支付宝/微信/银联复用。

// parseRSAPrivateKey 解析 RSA 私钥,支持 PEM(PKCS1/PKCS8)或裸 base64(PKCS8/PKCS1)。
func parseRSAPrivateKey(s string) (*rsa.PrivateKey, error) {
	der, err := pemOrBase64(s)
	if err != nil {
		return nil, err
	}
	if k, e := x509.ParsePKCS1PrivateKey(der); e == nil {
		return k, nil
	}
	if k, e := x509.ParsePKCS8PrivateKey(der); e == nil {
		if rk, ok := k.(*rsa.PrivateKey); ok {
			return rk, nil
		}
		return nil, errors.New("not an RSA private key")
	}
	return nil, errors.New("parse rsa private key failed (need PKCS1/PKCS8)")
}

// parseRSAPublicKey 解析 RSA 公钥,支持 PEM/裸 base64 的 PKIX 公钥或 X.509 证书(取其公钥)。
func parseRSAPublicKey(s string) (*rsa.PublicKey, error) {
	der, err := pemOrBase64(s)
	if err != nil {
		return nil, err
	}
	if pub, e := x509.ParsePKIXPublicKey(der); e == nil {
		if rk, ok := pub.(*rsa.PublicKey); ok {
			return rk, nil
		}
	}
	if cert, e := x509.ParseCertificate(der); e == nil {
		if rk, ok := cert.PublicKey.(*rsa.PublicKey); ok {
			return rk, nil
		}
	}
	if k, e := x509.ParsePKCS1PublicKey(der); e == nil {
		return k, nil
	}
	return nil, errors.New("parse rsa public key failed")
}

// pemOrBase64 把 PEM 或裸 base64(可含换行)解成 DER 字节。
func pemOrBase64(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "-----BEGIN") {
		block, _ := pem.Decode([]byte(s))
		if block == nil {
			return nil, errors.New("invalid PEM block")
		}
		return block.Bytes, nil
	}
	clean := strings.NewReplacer("\n", "", "\r", "", " ", "", "\t", "").Replace(s)
	return base64.StdEncoding.DecodeString(clean)
}

// rsaSignSHA256 RSA2(SHA256withRSA)签名,返回 base64。
func rsaSignSHA256(priv *rsa.PrivateKey, data string) (string, error) {
	h := sha256.Sum256([]byte(data))
	sig, err := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, h[:])
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(sig), nil
}

// rsaVerifySHA256 RSA2 验签;sigBase64 为 base64 签名。
func rsaVerifySHA256(pub *rsa.PublicKey, data, sigBase64 string) error {
	sig, err := base64.StdEncoding.DecodeString(sigBase64)
	if err != nil {
		return err
	}
	h := sha256.Sum256([]byte(data))
	return rsa.VerifyPKCS1v15(pub, crypto.SHA256, h[:], sig)
}

// signSourceContent 生成待签名串:剔除 sign/sign_type 和空值,按 key 升序拼 "k=v&..."。
// 用于支付宝、银联等"键值排序拼接"签名风格。
func signSourceContent(params map[string]string) string {
	keys := make([]string, 0, len(params))
	for k, v := range params {
		if k == "sign" || k == "sign_type" || v == "" {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var sb strings.Builder
	for i, k := range keys {
		if i > 0 {
			sb.WriteByte('&')
		}
		sb.WriteString(k)
		sb.WriteByte('=')
		sb.WriteString(params[k])
	}
	return sb.String()
}
