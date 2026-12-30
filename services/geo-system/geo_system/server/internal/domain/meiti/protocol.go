// protocol.go 媒体采购网对接协议:PHP 序列化 + AES-256-CBC + md5 签名。
//
// 对接文档约定(出站请求):
//  1. data 关联数组 → PHP serialize 得到 $plain
//  2. iv = 随机 16 字节;cipher = AES-256-CBC(key=app_key, iv, PKCS7) 加密 $plain
//  3. value = base64(cipher);info = {"iv": base64(iv), "value": value}
//  4. response = base64(json_encode(info));sign = md5(response)
//  5. POST application/x-www-form-urlencoded:response / sign / app_key
//
// 入站回调(上游主动通知)是上述过程的逆运算:
//
//	base64_decode(response) → json → {iv,value} → openssl_decrypt(value, base64) → unserialize
//
// 之所以必须自己实现 PHP serialize/unserialize:上游用 Laravel/PHP,
// 把数组 serialize 后再加密;Go 侧没有现成等价物,字段含中文必须按 UTF-8 字节长度计长。
package meiti

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
)

// aesKeyLen AES-256 固定 32 字节密钥。
const aesKeyLen = 32

// normalizeAESKey 把 app_key 规整成 32 字节,与 PHP openssl 行为对齐:
//   - 超过 32 字节 → 截断到前 32 字节
//   - 不足 32 字节 → 末尾补 0x00
//
// 测试 app_key "004f...7481" 恰为 32 个 ASCII 字符(=32 字节),直接使用。
func normalizeAESKey(appKey string) []byte {
	key := make([]byte, aesKeyLen)
	copy(key, []byte(appKey))
	return key
}

// pkcs7Pad 按块大小补齐(PHP openssl 默认 PKCS7)。
func pkcs7Pad(data []byte, blockSize int) []byte {
	pad := blockSize - len(data)%blockSize
	if pad == 0 {
		pad = blockSize
	}
	return append(data, bytes.Repeat([]byte{byte(pad)}, pad)...)
}

// pkcs7Unpad 去除 PKCS7 填充并做合法性校验。
func pkcs7Unpad(data []byte, blockSize int) ([]byte, error) {
	n := len(data)
	if n == 0 || n%blockSize != 0 {
		return nil, errors.New("pkcs7: 非法长度")
	}
	pad := int(data[n-1])
	if pad == 0 || pad > blockSize {
		return nil, errors.New("pkcs7: 非法填充")
	}
	for _, b := range data[n-pad:] {
		if int(b) != pad {
			return nil, errors.New("pkcs7: 填充字节不一致")
		}
	}
	return data[:n-pad], nil
}

// aesCBCEncrypt AES-256-CBC + PKCS7 加密,返回原始密文(未 base64)。
func aesCBCEncrypt(plain, key, iv []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	if len(iv) != block.BlockSize() {
		return nil, fmt.Errorf("aes: iv 长度需为 %d", block.BlockSize())
	}
	padded := pkcs7Pad(plain, block.BlockSize())
	out := make([]byte, len(padded))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(out, padded)
	return out, nil
}

// aesCBCDecrypt AES-256-CBC 解密并去 PKCS7。
func aesCBCDecrypt(ciphertext, key, iv []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	bs := block.BlockSize()
	if len(iv) != bs {
		return nil, fmt.Errorf("aes: iv 长度需为 %d", bs)
	}
	if len(ciphertext) == 0 || len(ciphertext)%bs != 0 {
		return nil, errors.New("aes: 密文长度非块整数倍")
	}
	out := make([]byte, len(ciphertext))
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(out, ciphertext)
	return pkcs7Unpad(out, bs)
}

// signedPayload 出站请求最终 POST 的三字段。
type signedPayload struct {
	Response string // base64(json({iv,value}))
	Sign     string // md5(Response)
	AppKey   string
}

// encryptRequest 把请求 data 序列化加密签名,产出 POST 三字段。
//
// data 的值都是字符串(含 prop 这种"值本身是 JSON 字符串"的字段);
// 上游 unserialize 后即得到等价 PHP 关联数组。
func encryptRequest(appKey string, data map[string]string) (signedPayload, error) {
	if strings.TrimSpace(appKey) == "" {
		return signedPayload{}, errors.New("app_key 未配置")
	}
	plain := phpSerializeStringMap(data)
	iv := make([]byte, aes.BlockSize)
	if _, err := io.ReadFull(rand.Reader, iv); err != nil {
		return signedPayload{}, fmt.Errorf("生成 iv 失败: %w", err)
	}
	ciphertext, err := aesCBCEncrypt([]byte(plain), normalizeAESKey(appKey), iv)
	if err != nil {
		return signedPayload{}, err
	}
	info := struct {
		IV    string `json:"iv"`
		Value string `json:"value"`
	}{
		IV:    base64.StdEncoding.EncodeToString(iv),
		Value: base64.StdEncoding.EncodeToString(ciphertext),
	}
	infoJSON, err := marshalNoEscape(info)
	if err != nil {
		return signedPayload{}, err
	}
	response := base64.StdEncoding.EncodeToString(infoJSON)
	return signedPayload{
		Response: response,
		Sign:     md5Hex(response),
		AppKey:   appKey,
	}, nil
}

// decryptCallback 把入站回调的 response 解密 + unserialize 成关联数组。
//
// 同时校验 sign == md5(response):防止伪造/篡改。
func decryptCallback(appKey, response, sign string) (map[string]any, error) {
	if strings.TrimSpace(appKey) == "" {
		return nil, errors.New("app_key 未配置")
	}
	if response == "" {
		return nil, errors.New("回调缺少 response")
	}
	// 强制验签:sign 必须存在且 == md5(response)。空 sign 一律拒绝(不留免验签后门)。
	if sign == "" || !hmacConstEqual(sign, md5Hex(response)) {
		return nil, errors.New("回调签名缺失或校验失败")
	}
	infoJSON, err := base64.StdEncoding.DecodeString(response)
	if err != nil {
		return nil, fmt.Errorf("回调 response base64 解码失败: %w", err)
	}
	var info struct {
		IV    string `json:"iv"`
		Value string `json:"value"`
	}
	if err := json.Unmarshal(infoJSON, &info); err != nil {
		return nil, fmt.Errorf("回调 response JSON 解析失败: %w", err)
	}
	iv, err := base64.StdEncoding.DecodeString(info.IV)
	if err != nil {
		return nil, fmt.Errorf("回调 iv 解码失败: %w", err)
	}
	ciphertext, err := base64.StdEncoding.DecodeString(info.Value)
	if err != nil {
		return nil, fmt.Errorf("回调 value 解码失败: %w", err)
	}
	plain, err := aesCBCDecrypt(ciphertext, normalizeAESKey(appKey), iv)
	if err != nil {
		return nil, fmt.Errorf("回调解密失败: %w", err)
	}
	val, _, err := phpUnserialize(string(plain), 0)
	if err != nil {
		return nil, fmt.Errorf("回调反序列化失败: %w", err)
	}
	m, ok := val.(map[string]any)
	if !ok {
		return nil, errors.New("回调数据不是关联数组")
	}
	return m, nil
}

// md5Hex 返回小写 hex 的 md5。
func md5Hex(s string) string {
	sum := md5.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}

// hmacConstEqual 常数时间字符串比较,避免签名比较计时侧信道。
func hmacConstEqual(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	var v byte
	for i := 0; i < len(a); i++ {
		v |= a[i] ^ b[i]
	}
	return v == 0
}

// marshalNoEscape json 编码且不转义 HTML 字符。
//
// base64 字母表只含 [A-Za-z0-9+/=],本不会触发 HTML 转义;
// 关 escape 仅为保证产出与 PHP json_encode 在字节层面尽量接近,便于排查。
func marshalNoEscape(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	// Encoder.Encode 会追加一个换行,去掉以免污染 base64 源串。
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

// ─── PHP serialize / unserialize ──────────────────────────────────

// phpSerializeStringMap 把 map[string]string 序列化为 PHP 关联数组字面量。
//
// 形如 a:N:{s:len:"k";s:len:"v";...};键按字典序输出(顺序不影响上游 unserialize,
// 仅为产出确定性、便于单测)。len 为 UTF-8 字节长度,中文按字节计。
func phpSerializeStringMap(m map[string]string) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	fmt.Fprintf(&b, "a:%d:{", len(keys))
	for _, k := range keys {
		writePHPString(&b, k)
		writePHPString(&b, m[k])
	}
	b.WriteByte('}')
	return b.String()
}

// writePHPString 写出 s:<字节长度>:"<内容>";
func writePHPString(b *strings.Builder, s string) {
	fmt.Fprintf(b, "s:%d:\"%s\";", len(s), s)
}

// phpUnserialize 解析 PHP serialize 串(从 offset 起),返回 (值, 新 offset, error)。
//
// 支持类型:s(字符串)/i(整数)/d(浮点)/b(布尔)/N(null)/a(数组)。
// 数组返回 map[string]any:整型键转字符串键(回调数据按键名读取即可,无需保留 PHP 整型键语义)。
func phpUnserialize(s string, offset int) (any, int, error) {
	if offset >= len(s) {
		return nil, offset, errors.New("unserialize: 越界")
	}
	switch s[offset] {
	case 'N': // N;
		if !strings.HasPrefix(s[offset:], "N;") {
			return nil, offset, errors.New("unserialize: 非法 null")
		}
		return nil, offset + 2, nil
	case 'b': // b:0; / b:1;
		end := strings.IndexByte(s[offset:], ';')
		if end < 0 {
			return nil, offset, errors.New("unserialize: bool 缺少 ;")
		}
		seg := s[offset+2 : offset+end]
		return seg == "1", offset + end + 1, nil
	case 'i': // i:N;
		end := strings.IndexByte(s[offset:], ';')
		if end < 0 {
			return nil, offset, errors.New("unserialize: int 缺少 ;")
		}
		n, err := strconv.ParseInt(s[offset+2:offset+end], 10, 64)
		if err != nil {
			return nil, offset, fmt.Errorf("unserialize: int 解析失败: %w", err)
		}
		return n, offset + end + 1, nil
	case 'd': // d:N;
		end := strings.IndexByte(s[offset:], ';')
		if end < 0 {
			return nil, offset, errors.New("unserialize: double 缺少 ;")
		}
		f, err := strconv.ParseFloat(s[offset+2:offset+end], 64)
		if err != nil {
			return nil, offset, fmt.Errorf("unserialize: double 解析失败: %w", err)
		}
		return f, offset + end + 1, nil
	case 's': // s:len:"....";
		return parsePHPString(s, offset)
	case 'a': // a:N:{...}
		return parsePHPArray(s, offset)
	}
	return nil, offset, fmt.Errorf("unserialize: 不支持的类型标记 %q", s[offset])
}

// parsePHPString 解析 s:<len>:"<bytes>"; 形态,按字节长度截取以正确处理中文。
func parsePHPString(s string, offset int) (any, int, error) {
	// 形如 s:LEN:"....";
	rest := s[offset+2:] // 跳过 's:'
	colon := strings.IndexByte(rest, ':')
	if colon < 0 {
		return nil, offset, errors.New("unserialize: string 缺少长度分隔")
	}
	n, err := strconv.Atoi(rest[:colon])
	if err != nil {
		return nil, offset, fmt.Errorf("unserialize: string 长度解析失败: %w", err)
	}
	// rest[colon+1] 应为 '"'
	if colon+1 >= len(rest) || rest[colon+1] != '"' {
		return nil, offset, errors.New("unserialize: string 缺少起始引号")
	}
	start := colon + 2 // 内容起点(相对 rest)
	if start+n+1 > len(rest) {
		return nil, offset, errors.New("unserialize: string 越界")
	}
	content := rest[start : start+n]
	// 内容后应为 '";'
	if rest[start+n] != '"' || start+n+1 >= len(rest) || rest[start+n+1] != ';' {
		return nil, offset, errors.New("unserialize: string 缺少结束标记")
	}
	newOffset := offset + 2 + start + n + 2 // 's:' + (colon..content..) + '";'
	return content, newOffset, nil
}

// parsePHPArray 解析 a:N:{ k v k v ... }。
func parsePHPArray(s string, offset int) (any, int, error) {
	rest := s[offset+2:] // 跳过 'a:'
	colon := strings.IndexByte(rest, ':')
	if colon < 0 {
		return nil, offset, errors.New("unserialize: array 缺少计数分隔")
	}
	count, err := strconv.Atoi(rest[:colon])
	if err != nil {
		return nil, offset, fmt.Errorf("unserialize: array 计数解析失败: %w", err)
	}
	if colon+1 >= len(rest) || rest[colon+1] != '{' {
		return nil, offset, errors.New("unserialize: array 缺少 {")
	}
	cur := offset + 2 + colon + 2 // 定位到 '{' 之后
	out := make(map[string]any, count)
	for i := 0; i < count; i++ {
		key, next, kerr := phpUnserialize(s, cur)
		if kerr != nil {
			return nil, offset, kerr
		}
		val, next2, verr := phpUnserialize(s, next)
		if verr != nil {
			return nil, offset, verr
		}
		out[anyToKey(key)] = val
		cur = next2
	}
	if cur >= len(s) || s[cur] != '}' {
		return nil, offset, errors.New("unserialize: array 缺少 }")
	}
	return out, cur + 1, nil
}

// anyToKey 把 PHP 数组键(string/int)统一成字符串键。
func anyToKey(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case int64:
		return strconv.FormatInt(t, 10)
	default:
		return fmt.Sprintf("%v", t)
	}
}
