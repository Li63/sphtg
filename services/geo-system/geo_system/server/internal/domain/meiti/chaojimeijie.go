package meiti

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

var chaoBrandPattern = regexp.MustCompile(`(?i)(https?://)?([a-z0-9-]+\.)?chaojimeijie\.com[^\s]*|chaojimeijie|超级媒介`)

// sanitizeChaoText 清除上游反馈或资源备注中可能出现的供应商品牌名与域名，保持企业端白标隔离。
func sanitizeChaoText(text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	return chaoBrandPattern.ReplaceAllString(text, "媒体平台")
}

func chaoPrefix(modelID int) (string, error) {
	switch modelID {
	case ModelNews:
		return "/media", nil
	case ModelWeMedia:
		return "/we-media", nil
	}
	return "", errors.New("该平台不支持此媒体类型")
}

func chaoCompare(left, right string) int {
	leftInt, leftErr := strconv.ParseInt(left, 10, 64)
	rightInt, rightErr := strconv.ParseInt(right, 10, 64)
	if leftErr == nil && rightErr == nil {
		return cmp.Compare(leftInt, rightInt)
	}
	leftFloat, leftErr := strconv.ParseFloat(left, 64)
	rightFloat, rightErr := strconv.ParseFloat(right, 64)
	if leftErr == nil && rightErr == nil {
		return cmp.Compare(leftFloat, rightFloat)
	}
	return strings.Compare(left, right)
}

func chaoCompareItems(left, right any) int {
	leftList, leftIsList := left.([]any)
	rightList, rightIsList := right.([]any)
	if leftIsList && rightIsList {
		if order := cmp.Compare(len(leftList), len(rightList)); order != 0 {
			return order
		}
		return slices.CompareFunc(leftList, rightList, chaoCompareItems)
	}
	leftMap, leftIsMap := left.(map[string]any)
	rightMap, rightIsMap := right.(map[string]any)
	if leftIsMap && rightIsMap {
		if order := cmp.Compare(len(leftMap), len(rightMap)); order != 0 {
			return order
		}
		for _, key := range chaoKeys(leftMap) {
			other, ok := rightMap[key]
			if !ok {
				return 0
			}
			if order := chaoCompareItems(leftMap[key], other); order != 0 {
				return order
			}
		}
		return 0
	}
	if leftIsList || leftIsMap {
		return 1
	}
	if rightIsList || rightIsMap {
		return -1
	}
	return chaoCompare(chaoFlatten(left), chaoFlatten(right))
}

func chaoKeys(data map[string]any) []string {
	keys := make([]string, 0, len(data))
	for key, item := range data {
		if key != "signature" && item != nil {
			keys = append(keys, key)
		}
	}
	slices.SortFunc(keys, chaoCompare)
	return keys
}

func chaoFlatten(value any) string {
	switch data := value.(type) {
	case map[string]any:
		var text strings.Builder
		for _, key := range chaoKeys(data) {
			text.WriteString(key)
			text.WriteByte('=')
			text.WriteString(chaoFlatten(data[key]))
		}
		return text.String()
	case []any:
		items := slices.DeleteFunc(slices.Clone(data), func(item any) bool { return item == nil })
		slices.SortStableFunc(items, chaoCompareItems)
		var text strings.Builder
		for _, item := range items {
			text.WriteString(chaoFlatten(item))
		}
		return text.String()
	case []string:
		items := slices.Clone(data)
		slices.SortStableFunc(items, chaoCompare)
		return strings.Join(items, "")
	case bool:
		if data {
			return "1"
		}
		return ""
	default:
		return anyToStr(value)
	}
}

func chaoSignature(params map[string]any, secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(chaoFlatten(params)))
	return hex.EncodeToString(mac.Sum(nil))
}

func (c *Client) chaoRequest(ctx context.Context, method, path string, params map[string]any, result any) error {
	if c.appKey == "" || c.appSecret == "" || c.baseURL == "" {
		return errors.New("媒体广场接口凭证不完整")
	}
	params["appid"] = c.appKey
	params["timestamp"] = strconv.FormatInt(time.Now().Unix(), 10)
	params["algorithm"] = "sha256"
	// 文档 PHP 示例对参数数组直接 flatten；按 PHP 表单解码后的原值签名，
	// 列表在签名中用 id/sn，传输时才加 [] 并由 Values.Encode 统一 urlencode 一次。
	form := url.Values{"signature": {chaoSignature(params, c.appSecret)}}
	for key, value := range params {
		if values, ok := value.([]string); ok {
			form[key+"[]"] = values
		} else if value != nil {
			form.Set(key, anyToStr(value))
		}
	}
	endpoint := c.baseURL + path
	var body io.Reader
	if method == http.MethodGet {
		endpoint += "?" + form.Encode()
	} else {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return errors.New("媒体广场接口地址无效")
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	client := *c.http
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return errors.New("媒体广场请求失败")
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 500 || resp.StatusCode/100 == 3 {
		return &APIError{HTTP: resp.StatusCode, Message: "媒体广场接口异常"}
	}
	var envelope struct {
		Code    *int            `json:"code"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil || json.Unmarshal(raw, &envelope) != nil || envelope.Code == nil {
		return errors.New("媒体广场响应无效")
	}
	if *envelope.Code != 200 {
		return &APIError{Code: strconv.Itoa(*envelope.Code), Message: envelope.Message, HTTP: resp.StatusCode, opaque: true}
	}
	if resp.StatusCode/100 != 2 {
		return errors.New("媒体广场响应状态异常")
	}
	if result != nil && (string(envelope.Data) == "null" || json.Unmarshal(envelope.Data, result) != nil) {
		return errors.New("媒体广场响应数据无效")
	}
	return nil
}
