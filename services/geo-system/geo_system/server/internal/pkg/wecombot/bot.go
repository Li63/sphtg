// Package wecombot provides the shared transport for WeCom group notifications.
package wecombot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/yuanxujie/geo-system/internal/pkg/safehttp"
)

func ValidateURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || !strings.EqualFold(u.Host, "qyapi.weixin.qq.com") ||
		u.EscapedPath() != "/cgi-bin/webhook/send" || u.User != nil || u.Fragment != "" {
		return errors.New("请输入企业微信机器人 HTTPS webhook 地址")
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil || len(q) != 1 || len(q["key"]) != 1 || strings.TrimSpace(q.Get("key")) == "" || len(q.Get("key")) > 128 {
		return errors.New("企业微信机器人地址缺少有效 key")
	}
	return nil
}

func NewClient() *http.Client {
	client := safehttp.NewClient(safehttp.Options{RequireHTTPS: true, Timeout: 10 * time.Second})
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return client
}

// Rejection is an explicit negative receipt. Other errors do not prove non-delivery.
type Rejection int

func (code Rejection) Error() string { return fmt.Sprintf("企业微信返回错误码 %d", int(code)) }

// Post sends to a previously validated URL. Never propagate errors containing the
// request URL (bot key), the response body, or the message itself.
func Post(ctx context.Context, client *http.Client, rawURL, kind, content string) error {
	body, err := json.Marshal(map[string]any{"msgtype": kind, kind: map[string]string{"content": content}})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSpace(rawURL), bytes.NewReader(body))
	if err != nil {
		return errors.New("企业微信机器人地址无效")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return errors.New("企业微信网络请求失败")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("企业微信返回 HTTP %d", resp.StatusCode)
	}
	var receipt struct {
		ErrCode *int `json:"errcode"`
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4097))
	if err != nil || len(data) > 4096 || json.Unmarshal(data, &receipt) != nil || receipt.ErrCode == nil {
		return errors.New("企业微信回执无效")
	}
	if *receipt.ErrCode != 0 {
		return Rejection(*receipt.ErrCode)
	}
	return nil
}
