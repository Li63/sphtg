package b2bshop

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"maps"
	"strconv"
	"strings"
	"unicode/utf8"

	"gorm.io/gorm"
)

type Overview struct {
	Enabled        bool  `json:"enabled"`
	BalanceCents   int64 `json:"balance_cents"`
	OpenPriceCents int64 `json:"open_price_cents"`
	NewsPriceCents int64 `json:"news_price_cents"`
	CanOpen        bool  `json:"can_open"`
	CanPublishNews bool  `json:"can_publish_news"`
	Shop           *Shop `json:"shop"`
	NewsCount      int64 `json:"news_count"`
}

func findShop(db *gorm.DB, tenantID int64) (*Shop, error) {
	var shop Shop
	result := db.Where("tenant_id = ?", tenantID).Limit(1).Find(&shop)
	if result.Error != nil || result.RowsAffected == 0 {
		return nil, result.Error
	}
	return &shop, nil
}

func activeShop(db *gorm.DB, tenantID int64) (*Shop, error) {
	shop, err := findShop(db, tenantID)
	if err != nil {
		return nil, err
	}
	if shop == nil || shop.Status != "active" || shop.HyUID <= 0 {
		return nil, ErrInactive
	}
	return shop, nil
}

func (svc *Service) Overview(tenantID int64) (Overview, error) {
	prices, err := tenantQuote(svc.db, tenantID, false)
	if err != nil {
		return Overview{}, err
	}
	balance, err := svc.wallet.Get(tenantID)
	if err != nil {
		return Overview{}, err
	}
	shop, err := findShop(svc.db, tenantID)
	if err != nil {
		return Overview{}, err
	}
	result := Overview{
		Enabled: prices.enabled, Shop: shop, BalanceCents: balance,
		OpenPriceCents: prices.open, NewsPriceCents: prices.news,
		CanOpen:        balance > 0 && balance >= prices.open,
		CanPublishNews: balance > 0 && balance >= prices.news && shop != nil && shop.Status == "active",
	}
	err = svc.db.Model(&NewsArticle{}).Where("tenant_id = ?", tenantID).Count(&result.NewsCount).Error
	return result, err
}

func remoteID(data json.RawMessage, keys ...string) int64 {
	var record map[string]json.RawMessage
	if json.Unmarshal(data, &record) == nil && record != nil {
		for _, key := range keys {
			if value, ok := record[key]; ok {
				if id := remoteID(value); id > 0 {
					return id
				}
			}
		}
		return 0
	}
	var value json.Number
	if json.Unmarshal(data, &value) != nil {
		return 0
	}
	id, err := value.Int64()
	if err != nil {
		return 0
	}
	return id
}

type OpenInput struct {
	IdemKey      string `json:"idem_key"`
	UserMobile   string `json:"user_mobile"`
	UserPassword string `json:"user_password"`
	CategoryID   int64  `json:"categoryid"`
	AreaID       int64  `json:"areaid"`
	Company      Params `json:"company"`
}

func (svc *Service) register(ctx context.Context, client *Client, tenantID int64, input OpenInput) (*Shop, error) {
	var shop *Shop
	var create bool
	err := svc.db.Transaction(func(tx *gorm.DB) error {
		prices, err := tenantQuote(tx, tenantID, true)
		if err != nil {
			return err
		}
		if !prices.enabled {
			return ErrDisabled
		}
		shop, err = findShop(tx, tenantID)
		if err != nil {
			return err
		}
		if shop != nil {
			if shop.Status == "active" {
				return ErrActive
			}
			if shop.OpenOrderID != 0 || shop.Status == "unopened" && shop.UserMobile != "" {
				return ErrPending
			}
			if shop.HyUID != 0 && shop.UserMobile != input.UserMobile {
				return ErrMobile
			}
		}
		if err := checkFunds(tx, tenantID, prices.open); err != nil {
			return err
		}
		if shop != nil && shop.HyUID > 0 {
			return nil
		}
		if input.UserPassword == "" {
			return ErrInvalid
		}
		encrypted, err := svc.cipher.Encrypt([]byte(input.UserPassword))
		if err != nil {
			return err
		}
		if shop == nil {
			shop = &Shop{TenantID: tenantID, PersonalCertStatus: "unsubmitted", EnterpriseCertStatus: "unsubmitted"}
		}
		shop.Status, shop.UserMobile, shop.PasswordCipher = "unopened", input.UserMobile, encrypted
		create = true
		return tx.Save(shop).Error
	})
	if err != nil || !create {
		return shop, err
	}
	data, err := client.Call(ctx, UserPost, Params{"user_mobile": input.UserMobile, "user_password": input.UserPassword})
	if errors.Is(err, ErrRejected) {
		if updateErr := svc.db.Model(shop).Updates(Params{"status": "failed", "password_cipher": ""}).Error; updateErr != nil {
			return nil, updateErr
		}
		return nil, err
	}
	uid := remoteID(data, "userid", "uid", "id", "user_id")
	if err != nil || uid <= 0 {
		return nil, ErrPending
	}
	shop.HyUID, shop.Status = uid, "user_created"
	return shop, svc.db.Model(shop).Updates(Params{"status": shop.Status, "hy_uid": uid}).Error
}

func cleanProfile(input Params) Params {
	values := maps.Clone(input)
	scrub(values)
	for key := range values {
		switch strings.ToLower(key) {
		case "id", "uid", "user_id", "userid", "companyid", "company_id", "token", "password", "user_password", "password_cipher", "license", "license2", "license_base64", "license2_base64":
			delete(values, key)
		}
	}
	return values
}

func companyFields(values Params) Params {
	raw, _ := json.Marshal(values)
	fields := Params{"company_payload_json": string(raw)}
	for _, key := range []string{"coname", "name", "company_name", "companyname", "title"} {
		if name, ok := values[key].(string); ok {
			fields["company_name"] = name
			break
		}
	}
	for key, column := range map[string]string{"categoryid": "category_id", "areaid": "area_id"} {
		if value, ok := values[key]; ok {
			raw, _ := json.Marshal(value)
			if id := remoteID(raw); id > 0 {
				fields[column] = id
			}
		}
	}
	return fields
}

func addLicense(params, input Params, key string) {
	value, _ := input[key+"_base64"].(string)
	if value == "" {
		value, _ = input[key].(string)
	}
	if value != "" {
		params[key] = base64Data(value)
	}
}

func base64Data(value string) string {
	if strings.HasPrefix(value, "data:") {
		_, value, _ = strings.Cut(value, ",")
	}
	return value
}

func (svc *Service) Open(ctx context.Context, tenantID, operatorID int64, input OpenInput) (*Shop, Order, error) {
	order := Order{TenantID: tenantID, BizType: ShopOpen, IdemKey: input.IdemKey, OperatorID: operatorID}
	exists, err := order.existing(svc.db)
	if err != nil {
		return nil, Order{}, err
	}
	if exists {
		shop, err := findShop(svc.db, tenantID)
		if err != nil {
			return nil, order, err
		}
		return shop, order, order.outcome()
	}
	input.UserMobile = strings.TrimSpace(input.UserMobile)
	values := cleanProfile(input.Company)
	if input.UserMobile == "" || len(input.UserMobile) > 32 || input.CategoryID <= 0 || input.AreaID <= 0 || len(values) == 0 {
		return nil, Order{}, ErrInvalid
	}
	values["categoryid"], values["areaid"] = input.CategoryID, input.AreaID
	fields := companyFields(values)
	if name, _ := fields["company_name"].(string); utf8.RuneCountInString(name) > 255 {
		return nil, Order{}, ErrInvalid
	}
	client, err := svc.client(ctx, false)
	if err != nil {
		return nil, Order{}, err
	}
	shop, err := svc.register(ctx, client, tenantID, input)
	if err != nil {
		return nil, Order{}, err
	}
	err = svc.db.Transaction(func(tx *gorm.DB) error {
		prices, err := tenantQuote(tx, tenantID, true)
		if err != nil {
			return err
		}
		exists, err = order.existing(tx)
		if err != nil || exists {
			return err
		}
		current, err := activeCandidate(tx, tenantID)
		if err != nil {
			return err
		}
		if current.HyUID != shop.HyUID {
			return ErrPending
		}
		order.RefID = shop.ID
		if err := svc.charge(tx, &order, prices); err != nil {
			return err
		}
		fields["open_order_id"], fields["status"] = order.ID, "user_created"
		return tx.Model(shop).Updates(fields).Error
	})
	if err != nil {
		return nil, Order{}, err
	}
	if !exists {
		values["uid"] = shop.HyUID
		addLicense(values, input.Company, "license")
		data, remoteErr := client.Call(ctx, CompanyPost, values)
		err = svc.settle(&order, remoteID(data, "companyid", "company_id", "id", "cid"), remoteErr)
	} else {
		err = order.outcome()
	}
	if err != nil {
		return nil, order, err
	}
	shop, err = findShop(svc.db, tenantID)
	return shop, order, err
}

func activeCandidate(tx *gorm.DB, tenantID int64) (*Shop, error) {
	shop, err := findShop(tx, tenantID)
	if err != nil {
		return nil, err
	}
	if shop == nil || shop.OpenOrderID != 0 || shop.Status == "active" || shop.HyUID <= 0 {
		return nil, ErrPending
	}
	return shop, nil
}

type NewsInput struct {
	IdemKey         string `json:"idem_key"`
	SourceArticleID int64  `json:"source_article_id"`
	NewsFields
}

func (input NewsFields) valid() bool {
	return strings.TrimSpace(input.Subject) != "" && utf8.RuneCountInString(input.Subject) <= 512 && strings.TrimSpace(input.Content) != ""
}
func (input NewsFields) params(uid int64) Params {
	p := Params{"uid": uid, "subject": input.Subject, "surface": input.Surface, "tags": input.Tags, "content": input.Content}
	if input.Markdown == nil || *input.Markdown != 0 {
		p["markdown"] = 1
	}
	return p
}

func (svc *Service) article(tenantID, id int64) (NewsArticle, error) {
	var item NewsArticle
	err := svc.db.Where("tenant_id = ? AND id = ?", tenantID, id).First(&item).Error
	return item, err
}

func (svc *Service) Publish(ctx context.Context, tenantID, operatorID int64, input NewsInput) (NewsArticle, Order, error) {
	order := Order{TenantID: tenantID, BizType: NewsPublish, IdemKey: input.IdemKey, OperatorID: operatorID}
	var item NewsArticle
	exists, err := order.existing(svc.db)
	if err != nil {
		return item, order, err
	}
	if !exists {
		if !input.valid() || input.SourceArticleID < 0 {
			return item, order, ErrInvalid
		}
		client, err := svc.client(ctx, false)
		if err != nil {
			return item, order, err
		}
		var shop *Shop
		err = svc.db.Transaction(func(tx *gorm.DB) error {
			prices, err := tenantQuote(tx, tenantID, true)
			if err != nil {
				return err
			}
			exists, err = order.existing(tx)
			if err != nil || exists {
				return err
			}
			shop, err = activeShop(tx, tenantID)
			if err != nil {
				return err
			}
			digest := sha256.Sum256([]byte(strings.TrimSpace(input.Content)))
			item = NewsArticle{
				TenantID: tenantID, ShopID: shop.ID, SourceArticleID: input.SourceArticleID,
				PublishDigest: hex.EncodeToString(digest[:]), NewsFields: input.NewsFields, Status: "pending",
			}
			prior := tx.Model(&NewsArticle{}).Where("tenant_id = ? AND status <> ?", tenantID, "failed")
			if input.SourceArticleID > 0 {
				prior = prior.Where("(publish_digest = ? OR source_article_id = ?)", item.PublishDigest, input.SourceArticleID)
			} else {
				prior = prior.Where("publish_digest = ?", item.PublishDigest)
			}
			var count int64
			if err := prior.Count(&count).Error; err != nil {
				return err
			}
			if count > 0 {
				return ErrDuplicate
			}
			if err := tx.Create(&item).Error; err != nil {
				return err
			}
			order.RefID = item.ID
			if err := svc.charge(tx, &order, prices); err != nil {
				return err
			}
			return tx.Model(&item).Update("order_id", order.ID).Error
		})
		if err != nil {
			return NewsArticle{}, Order{}, err
		}
		if !exists {
			data, remoteErr := client.Call(ctx, NewsPost, input.params(shop.HyUID))
			newsID := remoteID(data, "newsid", "news_id", "id")
			if remoteErr == nil && newsID <= 0 {
				log.Printf("[b2bshop] companynews_post succeeded without numeric newsid: tenant=%d order=%d data=%.300s", tenantID, order.ID, string(data))
			}
			if err := svc.settle(&order, newsID, remoteErr); err != nil {
				return item, order, err
			}
		}
	}
	if err := order.outcome(); err != nil {
		return item, order, err
	}
	item, err = svc.article(tenantID, order.RefID)
	return item, order, err
}

func (svc *Service) News(tenantID int64, page, size int) ([]NewsArticle, int64, error) {
	query := svc.db.Model(&NewsArticle{}).Where("tenant_id = ?", tenantID)
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var items []NewsArticle
	err := pageQuery(query, page, size).Find(&items).Error
	return items, total, err
}

func (svc *Service) NewsDetail(ctx context.Context, tenantID, id int64) (NewsArticle, json.RawMessage, error) {
	item, err := svc.article(tenantID, id)
	if err != nil || item.HyNewsID <= 0 {
		return item, nil, err
	}
	shop, err := activeShop(svc.db, tenantID)
	if err != nil {
		return item, nil, err
	}
	client, err := svc.Client(ctx)
	if err != nil {
		return item, nil, err
	}
	data, err := client.CompanyNews(ctx, shop.HyUID, item.HyNewsID)
	return item, data, err
}

func (svc *Service) EditNews(ctx context.Context, tenantID, id int64, input NewsFields) (NewsArticle, error) {
	item, err := svc.article(tenantID, id)
	if err != nil {
		return item, err
	}
	if !input.valid() || item.Status != "published" || item.HyNewsID <= 0 {
		return item, ErrInvalid
	}
	shop, err := activeShop(svc.db, tenantID)
	if err != nil {
		return item, err
	}
	values := input.params(shop.HyUID)
	values["id"] = item.HyNewsID
	if _, err := svc.request(ctx, NewsPatch, values); err != nil {
		return item, err
	}
	item.NewsFields = input
	err = svc.db.Model(&item).Where("tenant_id = ?", tenantID).Select("subject", "surface", "tags", "content").Updates(&item).Error
	return item, err
}

func stringID(value int64) string { return strconv.FormatInt(value, 10) }
