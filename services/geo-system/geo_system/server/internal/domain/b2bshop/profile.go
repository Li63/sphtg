package b2bshop

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"strings"
	"time"

	"gorm.io/gorm/clause"
)

func Items(data json.RawMessage) json.RawMessage {
	if len(data) == 0 || string(data) == "null" {
		return json.RawMessage(`[]`)
	}
	var record map[string]json.RawMessage
	if json.Unmarshal(data, &record) == nil {
		for _, key := range []string{"items", "list", "rows", "areas", "categories", "properties", "albums", "images"} {
			if value, ok := record[key]; ok {
				return Items(value)
			}
		}
	}
	return data
}

func (svc *Service) Dictionary(ctx context.Context, endpoint Endpoint, id int64, refresh bool) (json.RawMessage, error) {
	if id < 0 {
		return nil, ErrInvalid
	}
	params := Params{}
	switch endpoint {
	case AreaGet, CategoryGet:
		params["pid"] = id
	case CategoryProperties:
		if id == 0 {
			return nil, ErrInvalid
		}
		params["cid"] = id
	default:
		return nil, ErrInvalid
	}
	key := string(endpoint) + ":" + stringID(id)
	if !refresh {
		var cached DictCache
		result := svc.db.Where("cache_key = ? AND updated_at > ?", key, time.Now().Add(-24*time.Hour)).Limit(1).Find(&cached)
		if result.Error != nil {
			return nil, result.Error
		}
		if result.RowsAffected > 0 {
			return cached.PayloadJSON, nil
		}
	}
	data, err := svc.request(ctx, endpoint, params)
	if errors.Is(err, ErrRejected) && (endpoint == CategoryProperties || id > 0) {
		return json.RawMessage(`[]`), nil
	}
	if err != nil {
		return nil, err
	}
	cached := DictCache{CacheKey: key, PayloadJSON: Items(data), UpdatedAt: time.Now()}
	err = svc.db.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "cache_key"}}, DoUpdates: clause.AssignmentColumns([]string{"payload_json", "updated_at"})}).Create(&cached).Error
	return cached.PayloadJSON, err
}

func (svc *Service) Shop(ctx context.Context, tenantID int64) (*Shop, json.RawMessage, error) {
	shop, err := findShop(svc.db, tenantID)
	if err != nil || shop == nil || shop.Status != "active" {
		return shop, nil, err
	}
	remote, err := svc.request(ctx, CompanyGet, Params{"uid": shop.HyUID})
	return shop, remote, err
}

func subset(input Params, keys ...string) Params {
	values := Params{}
	for _, key := range keys {
		if value, ok := input[key]; ok && value != nil {
			values[key] = value
		}
	}
	return values
}

func mergeProfile(old json.RawMessage, values Params) Params {
	var merged Params
	if json.Unmarshal(old, &merged) != nil || merged == nil {
		return values
	}
	maps.Copy(merged, values)
	return merged
}

func (svc *Service) Profile(ctx context.Context, tenantID int64, endpoint Endpoint, input Params) (json.RawMessage, error) {
	shop, err := activeShop(svc.db, tenantID)
	if err != nil {
		return nil, err
	}
	params, changes := Params{}, Params{}
	switch endpoint {
	case CompanyPatch:
		if nested, present := input["company"]; present {
			input, _ = nested.(Params)
		}
		params = cleanProfile(input)
		changes = companyFields(mergeProfile(shop.CompanyPayloadJSON, params))
		addLicense(params, input, "license")
		if len(params) == 0 {
			return nil, ErrInvalid
		}
		if shop.HyCompanyID > 0 {
			params["id"] = shop.HyCompanyID
		}
	case PersonPatch:
		params = cleanProfile(input)
		raw, err := json.Marshal(mergeProfile(shop.PersonPayloadJSON, params))
		if err != nil {
			return nil, ErrInvalid
		}
		changes["person_payload_json"] = string(raw)
	case PersonGet, UserGet:
	case UserPatch:
		params = subset(input, "qq", "sinaweibo", "qqweibo")
		if password, ok := input["user_password"].(string); ok && password != "" {
			if svc.cipher == nil {
				return nil, ErrCredentials
			}
			cipher, err := svc.cipher.Encrypt([]byte(password))
			if err != nil {
				return nil, err
			}
			params["user_password"], changes["password_cipher"] = password, cipher
		}
	case ShopTDK:
		params = subset(input, "seo_title", "seo_keyword", "seo_description")
		for key, value := range params {
			if _, ok := value.(string); !ok {
				return nil, ErrInvalid
			}
			changes[key] = value
		}
	case ShopLook:
		kind, _ := input["itype"].(string)
		image, _ := input["url"].(string)
		if (kind != "logo" && kind != "image") || strings.TrimSpace(image) == "" {
			return nil, ErrInvalid
		}
		params = Params{"itype": kind, "url": image}
		if kind == "logo" {
			changes["logo_url"] = image
		} else {
			changes["banner_url"] = image
		}
	default:
		return nil, ErrInvalid
	}
	if len(params) == 0 && !endpoint.readOnly() {
		return nil, ErrInvalid
	}
	if endpoint == UserPatch || endpoint == UserGet {
		params["id"] = shop.HyUID
	} else {
		params["uid"] = shop.HyUID
	}
	data, err := svc.request(ctx, endpoint, params)
	if err != nil {
		return nil, err
	}
	if len(changes) > 0 {
		err = svc.db.Model(shop).Updates(changes).Error
	}
	if endpoint == UserPatch {
		return nil, err
	}
	return data, err
}

func (svc *Service) Media(ctx context.Context, tenantID int64, endpoint Endpoint, id int64, limit int, input Params) (json.RawMessage, error) {
	shop, err := activeShop(svc.db, tenantID)
	if err != nil {
		return nil, err
	}
	params := Params{"uid": shop.HyUID}
	switch endpoint {
	case CertGet:
		params["texu"] = 1
	case CertPatch:
		addLicense(params, input, "license")
		if params["license"] == nil || id <= 0 {
			return nil, ErrInvalid
		}
		params["id"] = id
	case AlbumGet:
	case AlbumPatch, AlbumPost:
		if name, ok := input["name"].(string); !ok || strings.TrimSpace(name) == "" {
			return nil, ErrInvalid
		}
		maps.Copy(params, subset(input, "name", "description", "isopen"))
		if endpoint == AlbumPatch {
			if id <= 0 {
				return nil, ErrInvalid
			}
			params["id"] = id
		}
	case ImageGet, ImagePost:
		if id < 0 {
			return nil, ErrInvalid
		}
		params["albumid"] = id
		if endpoint == ImageGet {
			params["limit"] = min(max(1, limit), 100)
			break
		}
		images, ok := input["images"].([]any)
		if !ok || len(images) == 0 {
			return nil, ErrInvalid
		}
		values := make([]Params, 0, len(images))
		for _, image := range images {
			fields, _ := image.(Params)
			raw, _ := fields["data_base64"].(string)
			tag, _ := fields["tag"].(string)
			if base64Data(raw) == "" {
				return nil, ErrInvalid
			}
			values = append(values, Params{"data": base64Data(raw), "tag": tag})
		}
		params["images"] = values
	default:
		return nil, ErrInvalid
	}
	return svc.request(ctx, endpoint, params)
}
