package wechatmp

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"sort"
	"strings"
	"testing"
)

// mustSig 按 WXBizMsgCrypt 算正确签名:SHA1(sort([token,timestamp,nonce,encrypt]))。
func mustSig(token, ts, nonce, encrypt string) string {
	arr := []string{token, ts, nonce, encrypt}
	sort.Strings(arr)
	h := sha1.Sum([]byte(strings.Join(arr, "")))
	return hex.EncodeToString(h[:])
}

// testEncrypt 按 WXBizMsgCrypt 标准把明文 msg 加密成 Encrypt(仅测试用,验证 decryptMessage 的逆运算正确)。
func testEncrypt(t *testing.T, encodingAESKey, appID, msg string) string {
	t.Helper()
	key, err := aesKeyFromEncodingAESKey(encodingAESKey)
	if err != nil {
		t.Fatalf("aesKey: %v", err)
	}
	var buf []byte
	buf = append(buf, []byte("0123456789abcdef")...) // 16 字节随机(测试固定)
	lenBuf := make([]byte, 4)
	binary.BigEndian.PutUint32(lenBuf, uint32(len(msg)))
	buf = append(buf, lenBuf...)
	buf = append(buf, []byte(msg)...)
	buf = append(buf, []byte(appID)...)
	// PKCS7 pad —— 微信按 32 字节块填充(非 AES 的 16),pad∈[1,32](整除时取 32)。
	pad := cryptBlockSize - len(buf)%cryptBlockSize
	if pad == 0 {
		pad = cryptBlockSize
	}
	for i := 0; i < pad; i++ {
		buf = append(buf, byte(pad))
	}
	block, _ := aes.NewCipher(key)
	out := make([]byte, len(buf))
	cipher.NewCBCEncrypter(block, key[:aes.BlockSize]).CryptBlocks(out, buf)
	return base64.StdEncoding.EncodeToString(out)
}

func TestSafeModeRoundTrip(t *testing.T) {
	// 合法 EncodingAESKey = 43 字符(base64 of 32 字节去尾部 '=')。
	encodingAESKey := strings.TrimSuffix(base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef")), "=")
	appID := "wx1234567890abcdef"
	msg := `<xml><ToUserName>gh_x</ToUserName><FromUserName>oOpenId123</FromUserName><MsgType>event</MsgType><Event>subscribe</Event><EventKey>qrscene_bind_42</EventKey></xml>`

	enc := testEncrypt(t, encodingAESKey, appID, msg)
	plain, gotAppID, err := decryptMessage(encodingAESKey, enc)
	if err != nil {
		t.Fatalf("decrypt: %v", err)
	}
	if gotAppID != appID {
		t.Errorf("appid = %q, want %q", gotAppID, appID)
	}
	ev, err := parseEvent(plain)
	if err != nil {
		t.Fatalf("parseEvent: %v", err)
	}
	if ev.Event != "subscribe" || ev.FromUserName != "oOpenId123" {
		t.Errorf("event = %+v", ev)
	}
	if got := sceneFromEventKey(ev.EventKey); got != "bind_42" {
		t.Errorf("scene = %q, want bind_42", got)
	}
	if got := bindTenantFromScene(sceneFromEventKey(ev.EventKey)); got != 42 {
		t.Errorf("bindTenantFromScene = %d, want 42", got)
	}
}

// TestSafeModeVariousLengths 变 msg 长度,让 PKCS7 pad 覆盖 1..32(尤其 17..32 区间,
// 即旧 bug 用 aes.BlockSize=16 做上界会误判非法的那一半),修复后应全部 round-trip 成功。
func TestSafeModeVariousLengths(t *testing.T) {
	encodingAESKey := strings.TrimSuffix(base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef")), "=")
	appID := "wxAppId"
	for _, n := range []int{1, 7, 13, 20, 27, 33, 50, 64, 95} {
		msg := "<xml><Content>" + strings.Repeat("a", n) + "</Content></xml>"
		enc := testEncrypt(t, encodingAESKey, appID, msg)
		plain, gotAppID, err := decryptMessage(encodingAESKey, enc)
		if err != nil {
			t.Fatalf("n=%d decrypt failed: %v", n, err)
		}
		if gotAppID != appID || string(plain) != msg {
			t.Errorf("n=%d roundtrip mismatch: appid=%q", n, gotAppID)
		}
	}
}

// TestEncryptMessageRoundTrip 生产 encryptMessage(安全模式出站加密)→ decryptMessage 必须还原(需求4)。
func TestEncryptMessageRoundTrip(t *testing.T) {
	encodingAESKey := strings.TrimSuffix(base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef")), "=")
	appID := "wxReplyAppId"
	for _, n := range []int{0, 1, 12, 16, 31, 32, 33, 100} {
		msg := "<xml><Content>" + strings.Repeat("回", n) + "</Content></xml>"
		enc, err := encryptMessage(encodingAESKey, appID, []byte(msg))
		if err != nil {
			t.Fatalf("n=%d encrypt: %v", n, err)
		}
		plain, gotAppID, derr := decryptMessage(encodingAESKey, enc)
		if derr != nil {
			t.Fatalf("n=%d decrypt: %v", n, derr)
		}
		if gotAppID != appID || string(plain) != msg {
			t.Errorf("n=%d roundtrip mismatch: appid=%q msgMatch=%v", n, gotAppID, string(plain) == msg)
		}
	}
}

// TestBuildTextReplyXML 文本被动回复明文 XML 应可被解析回字段(含 CDATA)。
func TestBuildTextReplyXML(t *testing.T) {
	out, err := buildTextReplyXML("oUser123", "gh_official", "你好,欢迎关注", 1700000000)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	ev, perr := parseEvent(out)
	if perr != nil {
		t.Fatalf("parse back: %v (xml=%s)", perr, out)
	}
	if ev.ToUserName != "oUser123" || ev.FromUserName != "gh_official" {
		t.Errorf("to/from wrong: %+v", ev)
	}
	if ev.MsgType != "text" || ev.Content != "你好,欢迎关注" {
		t.Errorf("content wrong: %+v", ev)
	}
}

// TestBuildEncryptedReplyXML 安全模式被动回复:加密外层 → 取 Encrypt 解密 → 还原明文回复 + 签名自洽。
func TestBuildEncryptedReplyXML(t *testing.T) {
	encodingAESKey := strings.TrimSuffix(base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef")), "=")
	token, appID, nonce := "mytoken", "wxReplyAppId", "noncefoo"
	var ts int64 = 1700000123
	plain, _ := buildTextReplyXML("oUser", "gh_x", "测试回复", ts)
	out, err := buildEncryptedReplyXML(token, encodingAESKey, appID, plain, ts, nonce)
	if err != nil {
		t.Fatalf("build encrypted: %v", err)
	}
	encrypt, perr := parseEncryptedEnvelope(out)
	if perr != nil {
		t.Fatalf("parse envelope: %v (xml=%s)", perr, out)
	}
	// 签名自洽:外层 MsgSignature 必须 = SHA1(sort[token,ts,nonce,encrypt])。
	if !verifyMsgSignature(token, mustSig(token, "1700000123", nonce, encrypt), "1700000123", nonce, encrypt) {
		t.Error("自算签名应通过(自洽)")
	}
	dec, gotAppID, derr := decryptMessage(encodingAESKey, encrypt)
	if derr != nil {
		t.Fatalf("decrypt reply: %v", derr)
	}
	if gotAppID != appID || string(dec) != string(plain) {
		t.Errorf("reply roundtrip mismatch: appid=%q", gotAppID)
	}
}

func TestVerifyMsgSignature(t *testing.T) {
	// 与 verifySignature 同算法,多一个 encrypt 入参。自洽校验:正确顺序应通过。
	token, ts, nonce, encrypt := "tok", "1700000000", "abc", "ENCRYPTED"
	// 手工算一遍正确签名
	good := mustSig(token, ts, nonce, encrypt)
	if !verifyMsgSignature(token, good, ts, nonce, encrypt) {
		t.Error("正确 msg_signature 应通过")
	}
	if verifyMsgSignature(token, "deadbeef", ts, nonce, encrypt) {
		t.Error("错误 msg_signature 应拒绝")
	}
}
