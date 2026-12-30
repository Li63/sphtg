package b2bshop

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type Params = map[string]any
type Endpoint string

const (
	authorize          Endpoint = "channel_autherize"
	ChannelGet         Endpoint = "channel_get"
	ChannelCharge      Endpoint = "channel_chargeitem"
	AreaGet            Endpoint = "area_get"
	CategoryGet        Endpoint = "category_get"
	CategoryProperties Endpoint = "category_getproperties"
	UserPost           Endpoint = "user_post"
	UserPatch          Endpoint = "user_patch"
	UserGet            Endpoint = "user_get"
	PersonPatch        Endpoint = "person_patch"
	PersonGet          Endpoint = "person_get"
	CompanyPost        Endpoint = "company_post"
	CompanyPatch       Endpoint = "company_patch"
	CompanyGet         Endpoint = "company_get"
	CertPost           Endpoint = "chengxin_post"
	CertPatch          Endpoint = "chengxin_patch"
	CertGet            Endpoint = "chengxin_get"
	AlbumPost          Endpoint = "album_post"
	AlbumPatch         Endpoint = "album_patch"
	AlbumGet           Endpoint = "album_get"
	ImagePost          Endpoint = "image_post"
	ImageGet           Endpoint = "image_get"
	ShopTDK            Endpoint = "shangpu_patch"
	ShopLook           Endpoint = "shangpu_look"
	NewsPost           Endpoint = "companynews_post"
	NewsPatch          Endpoint = "companynews_patch"
	NewsGet            Endpoint = "companynews_get"
)

func (endpoint Endpoint) readOnly() bool {
	switch endpoint {
	case ChannelGet, AreaGet, CategoryGet, CategoryProperties, UserGet, PersonGet, CompanyGet, CertGet, AlbumGet, ImageGet, NewsGet:
		return true
	}
	return false
}

type Client struct {
	http           *http.Client
	baseURL, token string
	service        *Service
	cache          string
}

func md5Hex(value string) string {
	digest := md5.Sum([]byte(value))
	return hex.EncodeToString(digest[:])
}

var errToken = errors.New("黄页88令牌失效")

func (client *Client) post(ctx context.Context, endpoint Endpoint, params Params) (json.RawMessage, error) {
	if params == nil {
		params = Params{}
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(params); err != nil {
		return nil, ErrInvalid
	}
	raw := bytes.TrimSpace(buf.Bytes())
	target := client.baseURL + "/collaboration_" + string(endpoint) + ".do"
	if endpoint != authorize {
		target += "?token=" + url.QueryEscape(client.token)
	}
	form := url.Values{"param": {string(raw)}}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, target, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, ErrCredentials
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux i686) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/44.0.2403.125 Safari/537.36")
	response, err := client.http.Do(request)
	if err != nil {
		return nil, ErrRemote
	}
	defer response.Body.Close()
	const limit = 16 << 20
	body, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	var envelope struct {
		Status json.RawMessage `json:"status"`
		Data   json.RawMessage `json:"data"`
	}
	if err != nil || len(body) > limit || response.StatusCode/100 != 2 || json.Unmarshal(body, &envelope) != nil {
		if endpoint != authorize {
			log.Printf("[b2bshop] upstream abnormal response: endpoint=%s status=%d err=%v body=%.300s", endpoint, response.StatusCode, err, string(body))
		}
		return nil, ErrRemote
	}
	switch string(envelope.Status) {
	case "0", `"0"`:
		message := strings.ToLower(string(body))
		if strings.Contains(message, "token") || strings.Contains(message, "令牌") || strings.Contains(message, "授权过期") || strings.Contains(message, "身份认证") {
			return nil, errToken
		}
		var reason string
		if json.Unmarshal(envelope.Data, &reason) == nil {
			reason = strings.TrimSpace(reason)
		}
		if reason != "" {
			runes := []rune(reason)
			if len(runes) > 200 {
				reason = string(runes[:200])
			}
			return nil, fmt.Errorf("%w：%s", ErrRejected, reason)
		}
		return nil, ErrRejected
	case "1", `"1"`:
		if endpoint == authorize {
			return envelope.Data, nil
		}
		return publicData(envelope.Data), nil
	}
	return nil, ErrRemote
}

func publicData(data json.RawMessage) json.RawMessage {
	var value any
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if decoder.Decode(&value) != nil {
		return nil
	}
	scrub(value)
	raw, _ := json.Marshal(value)
	return raw
}

func scrub(value any) {
	switch fields := value.(type) {
	case Params:
		for key, child := range fields {
			lower := strings.ToLower(key)
			if strings.Contains(lower, "password") || strings.Contains(lower, "token") || lower == "pwd" || lower == "passwd" || lower == "hash" {
				delete(fields, key)
			} else {
				scrub(child)
			}
		}
	case []any:
		for _, child := range fields {
			scrub(child)
		}
	}
}

func (svc *Service) client(ctx context.Context, force bool) (*Client, error) {
	svc.authMu.Lock()
	defer svc.authMu.Unlock()
	config, err := svc.Config()
	if err != nil {
		return nil, err
	}
	if config.ChannelID == "" || config.Username == "" || !config.HasPassword || svc.cipher == nil || !validURL(config.BaseURL) {
		return nil, ErrCredentials
	}
	client := &Client{http: svc.http, baseURL: config.BaseURL, service: svc, cache: config.TokenCache}
	if !force && config.TokenExpiresAt != nil && config.TokenExpiresAt.After(time.Now()) {
		if token, err := svc.cipher.Decrypt(config.TokenCache); err == nil && len(token) > 0 {
			client.token = string(token)
			return client, nil
		}
	}
	password, err := svc.cipher.Decrypt(config.PasswordCipher)
	if err != nil {
		return nil, ErrCredentials
	}
	hash := md5Hex(config.ChannelID + config.Username + md5Hex(string(password)))
	data, err := client.post(ctx, authorize, Params{"id": config.ChannelID, "hash": hash})
	if err != nil {
		return nil, ErrCredentials
	}
	var result struct {
		Token string `json:"token"`
	}
	if json.Unmarshal(data, &result) != nil || result.Token == "" {
		return nil, ErrCredentials
	}
	client.token = result.Token
	client.cache, err = svc.cipher.Encrypt([]byte(result.Token))
	if err != nil {
		return nil, err
	}
	saved := svc.db.Model(&ProviderConfig{}).Where("id = 1 AND channel_id = ? AND username = ? AND base_url = ? AND password_cipher = ?", config.ChannelID, config.Username, config.BaseURL, config.PasswordCipher).Updates(Params{"token_cache": client.cache, "token_expires_at": time.Now().Add(time.Hour)})
	if saved.Error != nil {
		return nil, saved.Error
	}
	if saved.RowsAffected != 1 {
		return nil, ErrCredentials
	}
	return client, nil
}

func (client *Client) Call(ctx context.Context, endpoint Endpoint, params Params) (json.RawMessage, error) {
	data, err := client.post(ctx, endpoint, params)
	if !errors.Is(err, errToken) {
		return data, err
	}
	service := client.service
	invalidated := service.db.Model(&ProviderConfig{}).Where("id = 1 AND token_cache = ?", client.cache).Updates(Params{"token_cache": "", "token_expires_at": nil})
	if !endpoint.readOnly() {
		return nil, ErrRejected
	}
	if invalidated.Error != nil {
		return nil, invalidated.Error
	}
	fresh, err := service.client(ctx, false)
	if err != nil {
		return nil, err
	}
	data, err = fresh.post(ctx, endpoint, params)
	if errors.Is(err, errToken) {
		return nil, ErrCredentials
	}
	return data, err
}

func (svc *Service) Client(ctx context.Context) (*Client, error) {
	return svc.client(ctx, false)
}

func (client *Client) DictionaryByID(ctx context.Context, endpoint Endpoint, id int64) (json.RawMessage, error) {
	if (endpoint != AreaGet && endpoint != CategoryGet) || id <= 0 {
		return nil, ErrInvalid
	}
	return client.Call(ctx, endpoint, Params{"id": id})
}

func (client *Client) CompanyNews(ctx context.Context, uid, id int64) (json.RawMessage, error) {
	if uid <= 0 || id < 0 {
		return nil, ErrInvalid
	}
	params := Params{"uid": uid}
	if id > 0 {
		params["id"] = id
	}
	return client.Call(ctx, NewsGet, params)
}

func (svc *Service) request(ctx context.Context, endpoint Endpoint, params Params) (json.RawMessage, error) {
	client, err := svc.client(ctx, false)
	if err != nil {
		return nil, err
	}
	return client.Call(ctx, endpoint, params)
}

func (svc *Service) Channel(ctx context.Context, kind string, test bool) (json.RawMessage, error) {
	if kind != "channel" && kind != "charge" && kind != "record" {
		return nil, ErrInvalid
	}
	client, err := svc.client(ctx, test)
	if err != nil {
		return nil, err
	}
	return client.Call(ctx, ChannelGet, Params{"type": kind})
}

func (svc *Service) ChargeItem(ctx context.Context, uid int64) (json.RawMessage, error) {
	if uid <= 0 {
		return nil, ErrInvalid
	}
	return svc.request(ctx, ChannelCharge, Params{"uid": uid})
}
