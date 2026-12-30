package meiti

import (
	"context"
	"crypto/hmac"
	"errors"
	"strconv"
	"time"

	"gorm.io/gorm"
)

func chaoEventFieldsValid(fields map[string]any, root bool) bool {
	for key, value := range fields {
		switch nested := value.(type) {
		case map[string]any:
			if !root || key != "payload" || !chaoEventFieldsValid(nested, false) {
				return false
			}
		case []any:
			return false
		}
	}
	return true
}

func (c *Client) verifyChaoEvent(params map[string]any, now time.Time) error {
	if _, ok := params["payload"].(map[string]any); !ok || !chaoEventFieldsValid(params, true) {
		return errors.New("事件数据格式无效")
	}
	appid, _ := params["appid"].(string)
	if !c.isChaojimeijieV2() || c.appSecret == "" || appid == "" || appid != c.appKey {
		return errors.New("事件平台凭证不匹配")
	}
	if algorithm, exists := params["algorithm"]; exists && algorithm != "sha256" {
		return errors.New("事件签名算法无效")
	}
	stamp := anyToStr(params["timestamp"])
	seconds, err := strconv.ParseInt(stamp, 10, 64)
	if err != nil || len(stamp) != 10 || seconds < now.Unix()-300 || seconds > now.Unix()+300 {
		return errors.New("事件时间戳无效")
	}
	signature, _ := params["signature"].(string)
	if len(signature) != 64 || !hmac.Equal([]byte(signature), []byte(chaoSignature(params, c.appSecret))) {
		return errors.New("事件签名无效")
	}
	return nil
}

func chaoEventID(value any) (int64, error) {
	raw := anyToStr(value)
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 || raw != strconv.FormatInt(id, 10) {
		return 0, errors.New("事件标识无效")
	}
	return id, nil
}

func (s *Service) NotifyChaojimeijieEvent(ctx context.Context, providerID int64, params map[string]any) (err error) {
	defer func() { s.logCallbackErr("event", err) }()
	if providerID <= 0 {
		return errors.New("事件平台标识无效")
	}
	row, err := s.creds.GetByID(providerID)
	if err != nil {
		return err
	}
	client, err := s.creds.client(row)
	if err != nil {
		return err
	}
	if err := client.verifyChaoEvent(params, time.Now()); err != nil {
		return err
	}
	payload, _ := params["payload"].(map[string]any)
	modelID, err := strconv.Atoi(anyToStr(payload["type"]))
	if err != nil || (modelID != ModelNews && modelID != ModelWeMedia) {
		return errors.New("事件媒体类型无效")
	}
	switch anyToStr(params["event"]) {
	case "1":
		id, err := chaoEventID(payload["id"])
		if err != nil {
			return err
		}
		if row.Enabled != 1 {
			return nil
		}
		return s.sync.syncOneChao(ctx, client, providerID, modelID, id, parseExcludeKeywords(row.ExcludeKeywords))
	case "2":
		id, err := chaoEventID(payload["sn"])
		if err != nil {
			return err
		}
		status, err := client.GetOrderStatus(ctx, modelID, id)
		if err != nil {
			return err
		}
		err = s.applyExternalStatusForProvider(providerID, id, status)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return s.onCallbackOrderMiss(providerID, "order_progress", id, status)
		}
		return err
	default:
		return errors.New("不支持的事件类型")
	}
}
