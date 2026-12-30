package wechatmp

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"sort"
	"strconv"
	"strings"
)

// verifySignature 校验微信服务器 URL 验证 / 消息推送签名(明文模式):
// sort([token, timestamp, nonce]) → 拼接 → SHA1 → 与 signature 比对。
func verifySignature(token, signature, timestamp, nonce string) bool {
	if token == "" || signature == "" {
		return false
	}
	arr := []string{token, timestamp, nonce}
	sort.Strings(arr)
	h := sha1.Sum([]byte(strings.Join(arr, "")))
	return subtle.ConstantTimeCompare([]byte(hex.EncodeToString(h[:])), []byte(signature)) == 1
}

// eventMessage 公众号事件回调 XML(明文模式;关注/取关/扫码所需字段)。
//
// 注:安全模式(EncodingAESKey 加密)留作后续——届时需先用 EncodingAESKey AES 解出明文 XML 再 Unmarshal。
type eventMessage struct {
	XMLName      xml.Name `xml:"xml"`
	ToUserName   string   `xml:"ToUserName"` // 公众号原始 ID
	FromUserName string   `xml:"FromUserName"` // 关注者 / 发消息用户 openid
	CreateTime   int64    `xml:"CreateTime"`
	MsgType      string   `xml:"MsgType"`  // event / text / ...
	Event        string   `xml:"Event"`    // subscribe / unsubscribe / SCAN / CLICK / VIEW
	EventKey     string   `xml:"EventKey"` // 关注带参:qrscene_<scene>;已关注再扫码:<scene>;CLICK:菜单 key
	Ticket       string   `xml:"Ticket"`
	// 普通消息(需求4 自动回复):文本消息内容 + 消息 id(去重用)。
	Content string `xml:"Content"`
	MsgID   int64  `xml:"MsgId"`
}

func parseEvent(body []byte) (*eventMessage, error) {
	var m eventMessage
	if err := xml.Unmarshal(body, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

// sceneFromEventKey 从 EventKey 提取 scene:关注事件是 "qrscene_<scene>",扫码事件是 "<scene>"。
func sceneFromEventKey(key string) string {
	return strings.TrimPrefix(strings.TrimSpace(key), "qrscene_")
}

// ── 安全模式(消息加解密,标准 WXBizMsgCrypt) ──────────────────────────────────
//
// 公众号「服务器配置」选「安全模式/兼容模式」时,事件 POST body 是 <xml><Encrypt>...</Encrypt></xml>,
// 且 query 多带 msg_signature/encrypt_type=aes。需先验 msg_signature、再 AES 解出明文事件 XML。

// encryptedEnvelope 安全模式下事件 POST 的外层 XML。
type encryptedEnvelope struct {
	XMLName xml.Name `xml:"xml"`
	Encrypt string   `xml:"Encrypt"`
}

// calcMsgSignature 安全模式消息签名:SHA1(sort([token, timestamp, nonce, encrypt]))。
// 入站校验(verifyMsgSignature)与出站回复(buildEncryptedReplyXML)共用。
func calcMsgSignature(token, timestamp, nonce, encrypt string) string {
	arr := []string{token, timestamp, nonce, encrypt}
	sort.Strings(arr)
	h := sha1.Sum([]byte(strings.Join(arr, "")))
	return hex.EncodeToString(h[:])
}

// verifyMsgSignature 校验安全模式消息签名。
func verifyMsgSignature(token, msgSignature, timestamp, nonce, encrypt string) bool {
	if token == "" || msgSignature == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(calcMsgSignature(token, timestamp, nonce, encrypt)), []byte(msgSignature)) == 1
}

// aesKeyFromEncodingAESKey 把 43 字符 EncodingAESKey 还原成 32 字节 AES key:base64(EncodingAESKey + "=")。
func aesKeyFromEncodingAESKey(encodingAESKey string) ([]byte, error) {
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encodingAESKey) + "=")
	if err != nil {
		return nil, err
	}
	if len(key) != 32 {
		return nil, errors.New("EncodingAESKey 解码后必须为 32 字节")
	}
	return key, nil
}

// decryptMessage 解密安全模式 Encrypt,返回明文事件 XML 与消息所属 appid(供校验)。
//
// 算法(WXBizMsgCrypt):AES-256-CBC(key=base64(EncodingAESKey+"="), iv=key[:16]),去 PKCS7 padding 后,
// 明文 = 16 字节随机 || 4 字节网络序 msg_len || msg || appid。
func decryptMessage(encodingAESKey, encrypt string) (plainXML []byte, appID string, err error) {
	key, err := aesKeyFromEncodingAESKey(encodingAESKey)
	if err != nil {
		return nil, "", err
	}
	ciphertext, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encrypt))
	if err != nil {
		return nil, "", err
	}
	if len(ciphertext) == 0 || len(ciphertext)%aes.BlockSize != 0 {
		return nil, "", errors.New("密文长度非法")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, "", err
	}
	plain := make([]byte, len(ciphertext))
	cipher.NewCBCDecrypter(block, key[:aes.BlockSize]).CryptBlocks(plain, ciphertext)
	plain, err = pkcs7Unpad(plain)
	if err != nil {
		return nil, "", err
	}
	// 16 随机 + 4 长度(大端) + msg + appid
	if len(plain) < 20 {
		return nil, "", errors.New("明文过短")
	}
	msgLen := int(binary.BigEndian.Uint32(plain[16:20]))
	if 20+msgLen > len(plain) {
		return nil, "", errors.New("msg_len 越界")
	}
	msg := plain[20 : 20+msgLen]
	appID = string(plain[20+msgLen:])
	return msg, appID, nil
}

// cryptBlockSize 微信 WXBizMsgCrypt 的 PKCS7 填充块大小固定为 **32**(各语言官方 SDK 一致),
// 注意它不等于 AES 块(16):pad 取值范围 [1,32]。审查 high:此前误用 aes.BlockSize(16)作上界,
// 导致真实 pad∈17..32(约 50% 安全模式消息)被误判 padding 非法而静默丢弃。
const cryptBlockSize = 32

// pkcs7Unpad 去 PKCS7 填充(按微信 32 字节块)。
func pkcs7Unpad(b []byte) ([]byte, error) {
	n := len(b)
	if n == 0 {
		return nil, errors.New("空数据")
	}
	pad := int(b[n-1])
	if pad < 1 || pad > cryptBlockSize || pad > n {
		return nil, errors.New("padding 非法")
	}
	if !bytes.Equal(b[n-pad:], bytes.Repeat([]byte{byte(pad)}, pad)) {
		return nil, errors.New("padding 校验失败")
	}
	return b[:n-pad], nil
}

// parseEncryptedEnvelope 解析安全模式外层 XML 取 Encrypt。
func parseEncryptedEnvelope(body []byte) (string, error) {
	var e encryptedEnvelope
	if err := xml.Unmarshal(body, &e); err != nil {
		return "", err
	}
	if e.Encrypt == "" {
		return "", errors.New("无 Encrypt 字段")
	}
	return e.Encrypt, nil
}

// ── 出站(被动回复;需求4 自动回复) ──────────────────────────────────────────

// cdataField 让 encoding/xml 把字符串字段输出成 <Tag><![CDATA[...]]></Tag>(微信被动回复要求)。
type cdataField struct {
	Value string `xml:",cdata"`
}

func cd(v string) cdataField { return cdataField{Value: v} }

// textReplyXML 文本被动回复明文 XML(微信:ToUserName=收信用户 openid,FromUserName=公众号原始 ID)。
type textReplyXML struct {
	XMLName      xml.Name   `xml:"xml"`
	ToUserName   cdataField `xml:"ToUserName"`
	FromUserName cdataField `xml:"FromUserName"`
	CreateTime   int64      `xml:"CreateTime"`
	MsgType      cdataField `xml:"MsgType"`
	Content      cdataField `xml:"Content"`
}

// buildTextReplyXML 构造文本被动回复明文 XML。toUser=用户 openid,fromUser=公众号原始 ID。
func buildTextReplyXML(toUser, fromUser, content string, createTime int64) ([]byte, error) {
	return xml.Marshal(textReplyXML{
		ToUserName:   cd(toUser),
		FromUserName: cd(fromUser),
		CreateTime:   createTime,
		MsgType:      cd("text"),
		Content:      cd(content),
	})
}

// encryptedReplyXML 安全模式被动回复外层 XML。
type encryptedReplyXML struct {
	XMLName      xml.Name   `xml:"xml"`
	Encrypt      cdataField `xml:"Encrypt"`
	MsgSignature cdataField `xml:"MsgSignature"`
	TimeStamp    int64      `xml:"TimeStamp"`
	Nonce        cdataField `xml:"Nonce"`
}

// encryptMessage 安全模式出站加密(decryptMessage 的逆):
// 明文 = 16 随机 + 4 字节大端 msg_len + msg + appid,PKCS7 按 32 填充,AES-256-CBC(iv=key[:16]),base64。
func encryptMessage(encodingAESKey, appID string, plain []byte) (string, error) {
	key, err := aesKeyFromEncodingAESKey(encodingAESKey)
	if err != nil {
		return "", err
	}
	var randBuf [16]byte
	if _, err := rand.Read(randBuf[:]); err != nil {
		return "", err
	}
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], uint32(len(plain)))
	raw := make([]byte, 0, 16+4+len(plain)+len(appID))
	raw = append(raw, randBuf[:]...)
	raw = append(raw, lenBuf[:]...)
	raw = append(raw, plain...)
	raw = append(raw, []byte(appID)...)
	raw = pkcs7Pad(raw, cryptBlockSize)
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	out := make([]byte, len(raw))
	cipher.NewCBCEncrypter(block, key[:aes.BlockSize]).CryptBlocks(out, raw)
	return base64.StdEncoding.EncodeToString(out), nil
}

// pkcs7Pad 微信 32 字节块 PKCS7 填充(与 pkcs7Unpad 对应)。
func pkcs7Pad(b []byte, blockSize int) []byte {
	pad := blockSize - len(b)%blockSize
	if pad == 0 {
		pad = blockSize
	}
	return append(b, bytes.Repeat([]byte{byte(pad)}, pad)...)
}

// buildEncryptedReplyXML 把明文回复 XML 加密成安全模式外层 XML(Encrypt + MsgSignature + TimeStamp + Nonce)。
func buildEncryptedReplyXML(token, encodingAESKey, appID string, plainXML []byte, timestamp int64, nonce string) ([]byte, error) {
	encrypt, err := encryptMessage(encodingAESKey, appID, plainXML)
	if err != nil {
		return nil, err
	}
	ts := strconvI64(timestamp)
	sig := calcMsgSignature(token, ts, nonce, encrypt)
	return xml.Marshal(encryptedReplyXML{
		Encrypt:      cd(encrypt),
		MsgSignature: cd(sig),
		TimeStamp:    timestamp,
		Nonce:        cd(nonce),
	})
}

func strconvI64(v int64) string {
	return strconv.FormatInt(v, 10)
}
