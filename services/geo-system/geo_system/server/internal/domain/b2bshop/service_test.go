package b2bshop

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/yuanxujie/geo-system/internal/domain/wallet"
)

type encryptedValue struct {
	fixture *fixture
	plain   string
}

func (expected encryptedValue) Match(value driver.Value) bool {
	text, ok := value.(string)
	if !ok || text == expected.plain {
		return false
	}
	plain, err := expected.fixture.cipher.Decrypt(text)
	return err == nil && string(plain) == expected.plain
}

func TestConfigEncryptsAndInvalidatesToken(test *testing.T) {
	fixture := setup(test, nil)
	fixture.mock.ExpectBegin()
	fixture.credentials(fixture.token)
	fixture.exec("DELETE FROM .*b2b_dict_cache", 0)
	fixture.mock.ExpectExec("UPDATE .*b2b_provider_configs").WithArgs(fixture.base, "42", "tester", encryptedValue{fixture, "new-secret"}, "", nil, 1, 0, 0, 0, 0, 0, 2000, 300, 1).WillReturnResult(sqlmock.NewResult(0, 1))
	fixture.mock.ExpectCommit()
	if err := fixture.SaveConfig(json.RawMessage(`{"password":"new-secret","global_enabled":1,"direct_open_cents":2000,"direct_news_cents":300}`)); err != nil {
		test.Fatal(err)
	}
	fixture.mock.ExpectBegin()
	fixture.credentials(fixture.token)
	fixture.mock.ExpectRollback()
	if err := fixture.SaveConfig(json.RawMessage(`{"cost_open_cents":-1}`)); err != ErrInvalid {
		test.Fatal(err)
	}
}

func TestPlatformClearsOverrideAndPreservesAgentSettings(test *testing.T) {
	fixture := setup(test, nil)
	fixture.mock.ExpectBegin()
	fixture.credentials(fixture.token)
	fixture.mock.ExpectQuery("SELECT .*organizations").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(9))
	fixture.mock.ExpectQuery("SELECT .*b2b_agent_configs").WillReturnRows(sqlmock.NewRows([]string{"id", "agent_tenant_id", "platform_agent_enabled", "portal_visible", "customer_open_cents", "customer_news_cents", "override_agent_open_cents", "override_agent_news_cents"}).AddRow(2, 9, 1, 1, 2400, 400, 1900, 250))
	fixture.mock.ExpectExec("UPDATE .*b2b_agent_configs").WithArgs(9, 0, nil, 250, 1, 2400, 400, 2).WillReturnResult(sqlmock.NewResult(0, 1))
	fixture.mock.ExpectCommit()
	err := fixture.SaveAgent(9, json.RawMessage(`{"platform_agent_enabled":0,"override_agent_open_cents":null,"portal_visible":0,"customer_open_cents":1}`), true)
	if err != nil {
		test.Fatal(err)
	}
}

func TestOverviewBoundariesAndDuplicateSource(test *testing.T) {
	fixture := setup(test, nil)
	for _, balance := range []int64{0, 299, 300, 1999, 2000} {
		fixture.quote(0, 1, 1, 1, 1)
		fixture.balance(balance)
		fixture.shop("active", "")
		fixture.mock.ExpectQuery("SELECT count.*b2b_news_articles").WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(3))
		result, err := fixture.Overview(7)
		if err != nil || result.NewsCount != 3 || result.CanOpen != (balance >= 2000) || result.CanPublishNews != (balance >= 300) {
			test.Fatal(result, err)
		}
	}
	fixture.order(Order{TenantID: 7, BizType: NewsPublish, IdemKey: "new-key"}, "")
	fixture.credentials(fixture.token)
	fixture.mock.ExpectBegin()
	fixture.quote(0, 1, 1, 1, 1)
	fixture.order(Order{TenantID: 7, BizType: NewsPublish, IdemKey: "new-key"}, "")
	fixture.shop("active", "")
	fixture.mock.ExpectQuery("SELECT count.*b2b_news_articles.*publish_digest.*source_article_id").WithArgs(7, "failed", sqlmock.AnyArg(), 99).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	fixture.mock.ExpectRollback()
	_, _, err := fixture.Publish(test.Context(), 7, 8, NewsInput{IdemKey: "new-key", SourceArticleID: 99, NewsFields: NewsFields{Subject: "标题", Content: "内容"}})
	if err != ErrDuplicate {
		test.Fatal(err)
	}
}

func TestCompanyPatchRejectsMissingFields(test *testing.T) {
	fixture := setup(test, nil)
	for _, input := range []Params{nil, {"company": nil}, {"company": "invalid"}, {"id": 1, "uid": 2}} {
		fixture.shop("active", "")
		if _, err := fixture.Profile(test.Context(), 7, CompanyPatch, input); err != ErrInvalid {
			test.Fatal(err)
		}
	}
}

func TestFreeProfileAndMediaOperations(test *testing.T) {
	for _, row := range []struct {
		endpoint Endpoint
		input    Params
		required string
		expected any
		updates  bool
	}{
		{CompanyPatch, Params{"company": Params{"coname": "店铺", "id": 1, "uid": 2}}, "id", float64(81), true},
		{UserPatch, Params{"user_password": "changed", "id": 42}, "id", float64(91), true},
		{UserGet, nil, "id", float64(91), false},
		{PersonGet, nil, "uid", float64(91), false},
		{PersonPatch, Params{"name": "姓名", "uid": 22}, "uid", float64(91), true},
		{ShopTDK, Params{"seo_title": "标题", "seo_description": "描述"}, "seo_title", "标题", true},
		{ShopLook, Params{"itype": "image", "url": "https://example.org/picture"}, "itype", "image", true},
		{AlbumGet, nil, "uid", float64(91), false},
		{AlbumPost, Params{"name": "产品"}, "name", "产品", false},
		{AlbumPatch, Params{"name": "产品图"}, "id", float64(53), false},
		{ImageGet, nil, "limit", float64(20), false},
		{ImagePost, Params{"images": []any{Params{"data_base64": "data:image/png;base64,YQ==", "tag": "图片"}}}, "albumid", float64(53), false},
		{CertGet, nil, "texu", float64(1), false},
		{CertPatch, Params{"license_base64": "YQ=="}, "license", "YQ==", false},
	} {
		test.Run(string(row.endpoint), func(test *testing.T) {
			fixture := setup(test, func(endpoint Endpoint, params Params, token string) string {
				if endpoint != row.endpoint || params[row.required] != row.expected || token != "cached" {
					test.Errorf("%s: %+v", endpoint, params)
				}
				if endpoint != UserPatch && endpoint != UserGet && params["uid"] != float64(91) {
					test.Error("wrong tenant", params)
				}
				return `{"status":1,"data":{"user_password":"secret"}}`
			})
			fixture.shop("active", "")
			fixture.credentials(fixture.token)
			if row.updates {
				fixture.write("UPDATE .*b2b_shops")
			}
			var data json.RawMessage
			var err error
			switch row.endpoint {
			case AlbumGet, AlbumPost, AlbumPatch, ImageGet, ImagePost, CertGet, CertPatch:
				data, err = fixture.Media(test.Context(), 7, row.endpoint, 53, 20, row.input)
			default:
				data, err = fixture.Profile(test.Context(), 7, row.endpoint, row.input)
			}
			if err != nil || strings.Contains(string(data), "secret") {
				test.Fatal(string(data), err)
			}
		})
	}
}

func TestCertReadAndRemoteApprovalGuard(test *testing.T) {
	fixture := setup(test, func(endpoint Endpoint, params Params, token string) string {
		if endpoint != CertGet {
			test.Error("should not submit approved company")
		}
		if params["type"] == "3" {
			return `{"status":1,"data":{"status":"approved"}}`
		}
		return `{"status":1,"data":{"status":"pending"}}`
	})
	fixture.shop("active", "pending")
	fixture.credentials(fixture.token)
	fixture.write("UPDATE .*b2b_shops.*personal_cert_status")
	fixture.credentials(fixture.token)
	fixture.write("UPDATE .*b2b_shops.*enterprise_cert_status")
	certs, err := fixture.Certs(test.Context(), 7)
	if err != nil || certs["personal_cert_status"] != "pending" || certs["enterprise_cert_status"] != "approved" {
		test.Fatal(certs, err)
	}
	fixture.shop("active", "pending")
	fixture.credentials(fixture.token)
	fixture.write("UPDATE .*b2b_shops.*enterprise_cert_status")
	if _, err := fixture.SubmitCert(test.Context(), 7, true, false, Params{"name": "企业", "idcard": "test", "license_base64": "YQ=="}); err != ErrApproved {
		test.Fatal(err)
	}
}

func TestDictionaryCache(test *testing.T) {
	fixture := setup(test, func(endpoint Endpoint, params Params, token string) string {
		if endpoint != CategoryProperties || params["cid"] != float64(4) {
			test.Error(endpoint, params)
		}
		return `{"status":1,"data":{"items":[{"name":"分类"}]}}`
	})
	fixture.credentials(fixture.token)
	fixture.write("INSERT INTO .*b2b_dict_cache.*ON DUPLICATE KEY")
	items, err := fixture.Dictionary(test.Context(), CategoryProperties, 4, true)
	if err != nil {
		test.Fatal(err)
	}
	fixture.mock.ExpectQuery("SELECT .*b2b_dict_cache").WillReturnRows(sqlmock.NewRows([]string{"payload_json"}).AddRow([]byte(items)))
	again, err := fixture.Dictionary(test.Context(), CategoryProperties, 4, false)
	if err != nil || string(items) != string(again) || !strings.Contains(string(again), "分类") {
		test.Fatal(string(again), err)
	}
}

func (fixture *fixture) quote(agentID int64, global, direct, platform, portal int) {
	fixture.mock.ExpectQuery("SELECT .*organizations").WillReturnRows(sqlmock.NewRows([]string{"parent_agent_id"}).AddRow(agentID))
	fixture.mock.ExpectQuery("SELECT .*b2b_provider_configs").WillReturnRows(sqlmock.NewRows([]string{"global_enabled", "direct_portal_visible", "direct_open_cents", "direct_news_cents", "agent_open_cents", "agent_news_cents", "cost_open_cents", "cost_news_cents"}).AddRow(global, direct, 2000, 300, 2000, 300, 100, 50))
	if agentID > 0 {
		rows := sqlmock.NewRows([]string{"agent_tenant_id", "platform_agent_enabled", "portal_visible", "customer_open_cents", "customer_news_cents", "override_agent_open_cents"})
		if platform >= 0 {
			rows.AddRow(agentID, platform, portal, 2400, 400, 1900)
		}
		fixture.mock.ExpectQuery("SELECT .*b2b_agent_configs").WillReturnRows(rows)
	}
}

func (fixture *fixture) balance(amount int64) {
	fixture.mock.ExpectQuery("SELECT .*wallet_balances").WillReturnRows(sqlmock.NewRows([]string{"balance_cents"}).AddRow(amount))
}

func (fixture *fixture) shop(status, cert string) {
	rows := sqlmock.NewRows([]string{"id", "tenant_id", "status", "hy_uid", "hy_company_id", "user_mobile", "enterprise_cert_status"})
	if status != "" {
		rows.AddRow(11, 7, status, 91, 81, "13900000000", cert)
	}
	fixture.mock.ExpectQuery("SELECT .*b2b_shops").WillReturnRows(rows)
}

func (fixture *fixture) article() {
	fixture.mock.ExpectQuery("SELECT .*b2b_news_articles").WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "shop_id", "hy_news_id", "status", "order_id"}).AddRow(12, 7, 11, 71, "published", 33))
}

func (fixture *fixture) order(order Order, status string) {
	rows := sqlmock.NewRows([]string{"id", "idem_key", "tenant_id", "agent_tenant_id", "biz_type", "ref_id", "gross_cents", "platform_cost_cents", "super_profit_cents", "agent_profit_cents", "status", "operator_id"})
	if status != "" {
		rows.AddRow(33, order.key(), 7, order.AgentTenantID, order.BizType, order.RefID, order.GrossCents, order.PlatformCostCents, order.SuperProfitCents, order.AgentProfitCents, status, 8)
	}
	query := fixture.mock.ExpectQuery("SELECT .*b2b_orders")
	if status != "paid" {
		query.WithArgs(order.key(), 7, order.BizType, 1)
	}
	query.WillReturnRows(rows)
}

func (fixture *fixture) movement(tenantID, delta, after int64, biz string) {
	if delta > 0 {
		fixture.exec("INSERT INTO .*wallet_balances", 1)
	} else {
		fixture.exec("UPDATE .*wallet_balances.*balance_cents >=", 1)
	}
	fixture.balance(after)
	fixture.mock.ExpectExec("INSERT INTO .*wallet_transactions").WithArgs(tenantID, delta, after, biz, "b2b_order", 33, sqlmock.AnyArg(), 8, sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(1, 1))
}

func (fixture *fixture) share(order Order, sign int64) {
	event := "b2b_" + order.BizType
	if sign < 0 {
		event += "_refund"
	}
	fixture.mock.ExpectExec("INSERT INTO .*revenue_shares").WithArgs(event, "b2b_order", 33, 7, order.AgentTenantID, sign*order.GrossCents, 0, sign*order.PlatformCostCents, sign*order.SuperProfitCents, sign*order.AgentProfitCents, sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(1, 1))
}

func (fixture *fixture) payment(order Order, table string) {
	fixture.balance(3000)
	fixture.mock.ExpectExec("INSERT INTO .*b2b_orders").WithArgs(order.key(), 7, order.AgentTenantID, order.BizType, order.RefID, order.GrossCents, order.PlatformCostCents, order.SuperProfitCents, order.AgentProfitCents, 0, "paid", "", 8, sqlmock.AnyArg(), sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(33, 1))
	fixture.movement(7, -order.GrossCents, 3000-order.GrossCents, "b2b_"+order.BizType)
	fixture.exec("UPDATE .*"+table, 1)
	fixture.mock.ExpectCommit()
}

func (fixture *fixture) settlement(order Order, table, status string) {
	fixture.mock.ExpectBegin()
	fixture.order(order, "paid")
	if status == "refunded" {
		fixture.movement(7, order.GrossCents, 3000, "refund")
	} else if status == "succeeded" {
		if order.AgentProfitCents > 0 {
			fixture.movement(order.AgentTenantID, order.AgentProfitCents, order.AgentProfitCents, "agent_earning")
		}
		fixture.share(order, 1)
	}
	fixture.mock.ExpectExec("UPDATE .*b2b_orders").WithArgs(0, sqlmock.AnyArg(), status, sqlmock.AnyArg(), 33).WillReturnResult(sqlmock.NewResult(0, 1))
	if table != "b2b_shops" || status != "unknown" {
		fixture.exec("UPDATE .*"+table, 1)
	}
	fixture.mock.ExpectCommit()
}

func openInput() OpenInput {
	return OpenInput{IdemKey: "open", UserMobile: "13900000000", UserPassword: "user-secret", CategoryID: 4, AreaID: 5, Company: Params{"coname": "测试公司", "uid": 999, "license_base64": "YQ=="}}
}

func TestShopOpenAndReplay(test *testing.T) {
	for _, scenario := range []struct {
		agent  int64
		status string
		want   error
	}{{0, "succeeded", nil}, {9, "succeeded", nil}, {9, "refunded", ErrRejected}, {0, "unknown", ErrPending}} {
		test.Run(fmt.Sprint(scenario.agent, scenario.status), func(test *testing.T) {
			var users, companies atomic.Int32
			fixture := setup(test, func(endpoint Endpoint, params Params, token string) string {
				if token != "cached" {
					test.Error("wrong token")
				}
				switch endpoint {
				case "user_post":
					users.Add(1)
					if params["user_password"] != "user-secret" {
						test.Error("missing user password")
					}
					return `{"status":1,"data":{"uid":"91"}}`
				case "company_post":
					companies.Add(1)
					if params["uid"] != float64(91) || params["license"] != "YQ==" || params["coname"] != "测试公司" {
						test.Error(params)
					}
					if scenario.status == "refunded" {
						return `{"status":"0","msg":"bad"}`
					}
					if scenario.status == "unknown" {
						return `{"message":"bad"}`
					}
					return `{"status":1,"data":{"companyid":81}}`
				default:
					test.Error(endpoint)
					return ""
				}
			})
			order := Order{TenantID: 7, IdemKey: "open", BizType: ShopOpen, RefID: 11, AgentTenantID: scenario.agent, GrossCents: 2000, PlatformCostCents: 100, SuperProfitCents: 1900}
			if scenario.agent != 0 {
				order.GrossCents, order.SuperProfitCents, order.AgentProfitCents = 2400, 1800, 500
			}
			fixture.order(order, "")
			fixture.credentials(fixture.token)
			fixture.mock.ExpectBegin()
			fixture.quote(scenario.agent, 1, 1, 1, 1)
			fixture.shop("", "")
			fixture.balance(3000)
			fixture.exec("INSERT INTO .*b2b_shops", 11)
			fixture.mock.ExpectCommit()
			fixture.write("UPDATE .*b2b_shops.*hy_uid")
			fixture.mock.ExpectBegin()
			fixture.quote(scenario.agent, 1, 1, 1, 1)
			fixture.order(order, "")
			fixture.shop("user_created", "")
			fixture.payment(order, "b2b_shops")
			fixture.settlement(order, "b2b_shops", scenario.status)
			if scenario.want == nil {
				fixture.shop("active", "")
			}
			for attempt := 0; attempt < 2; attempt++ {
				if attempt == 1 {
					fixture.order(order, scenario.status)
					fixture.shop("active", "")
				}
				shop, paid, err := fixture.Open(test.Context(), 7, 8, openInput())
				if err != scenario.want || paid.Status != scenario.status || paid.IdemKey != "open" || paid.AgentProfitCents != order.AgentProfitCents {
					test.Fatalf("%+v %v", paid, err)
				}
				if err == nil && (shop.Status != "active" || shop.HyCompanyID != 81) {
					test.Fatal(shop)
				}
			}
			if users.Load() != 1 || companies.Load() != 1 {
				test.Fatal("replayed upstream write")
			}
		})
	}
}

func TestNewsChargeRefundAndFreeEdit(test *testing.T) {
	for _, status := range []string{"succeeded", "refunded", "unknown"} {
		test.Run(status, func(test *testing.T) {
			var posts, edits atomic.Int32
			fixture := setup(test, func(endpoint Endpoint, params Params, token string) string {
				if params["uid"] != float64(91) {
					test.Error(params)
				}
				switch endpoint {
				case "companynews_post":
					posts.Add(1)
					if status == "refunded" {
						return `{"status":0}`
					}
					if status == "unknown" {
						return "<html>timeout"
					}
					return `{"status":"1","data":"71"}`
				case "companynews_patch":
					edits.Add(1)
					if params["id"] != float64(71) || params["subject"] != "修改" {
						test.Error(params)
					}
					return `{"status":1}`
				default:
					test.Error(endpoint)
					return ""
				}
			})
			order := Order{TenantID: 7, IdemKey: "news", BizType: NewsPublish, RefID: 12, AgentTenantID: 9, GrossCents: 400, PlatformCostCents: 50, SuperProfitCents: 250, AgentProfitCents: 100}
			fixture.order(order, "")
			fixture.credentials(fixture.token)
			fixture.mock.ExpectBegin()
			fixture.quote(9, 1, 1, 1, 1)
			fixture.order(order, "")
			fixture.shop("active", "")
			fixture.mock.ExpectQuery("SELECT count.*b2b_news_articles.*publish_digest").WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
			fixture.exec("INSERT INTO .*b2b_news_articles", 12)
			fixture.payment(order, "b2b_news_articles")
			fixture.settlement(order, "b2b_news_articles", status)
			input := NewsInput{IdemKey: "news", NewsFields: NewsFields{Subject: "标题", Content: "内容"}}
			for attempt := 0; attempt < 2; attempt++ {
				if attempt == 1 {
					fixture.order(order, status)
				}
				if status == "succeeded" {
					fixture.article()
				}
				item, paid, err := fixture.Publish(test.Context(), 7, 8, input)
				if paid.Status != status || err != paid.outcome() {
					test.Fatalf("%+v: %v", paid, err)
				}
				if err == nil && item.HyNewsID != 71 {
					test.Fatal(item)
				}
			}
			if posts.Load() != 1 {
				test.Fatal("duplicate publication")
			}
			if status == "succeeded" {
				fixture.article()
				fixture.shop("active", "")
				fixture.credentials(fixture.token)
				fixture.write("UPDATE .*b2b_news_articles")
				input.Subject = "修改"
				if _, err := fixture.EditNews(test.Context(), 7, 12, input.NewsFields); err != nil || edits.Load() != 1 {
					test.Fatal(err)
				}
			}
		})
	}
}

func TestRefundDoesNotCreditAgentBeforeSuccess(test *testing.T) {
	fixture := setup(test, nil)
	order := Order{ID: 33, TenantID: 7, IdemKey: "news", BizType: NewsPublish, RefID: 12, AgentTenantID: 9, GrossCents: 400, PlatformCostCents: 50, SuperProfitCents: 250, AgentProfitCents: 100}
	fixture.mock.ExpectBegin()
	fixture.order(order, "paid")
	fixture.movement(7, 400, 3000, "refund")
	fixture.mock.ExpectExec("UPDATE .*b2b_orders").WithArgs(0, sqlmock.AnyArg(), "refunded", sqlmock.AnyArg(), 33).WillReturnResult(sqlmock.NewResult(0, 1))
	fixture.exec("UPDATE .*b2b_news_articles", 1)
	fixture.mock.ExpectCommit()
	if err := fixture.settle(&order, 0, ErrRejected); err != ErrRejected || order.AgentRecoveryCents != 0 {
		test.Fatal(err, order)
	}
	fixture.mock.ExpectBegin()
	fixture.mock.ExpectQuery("SELECT .*b2b_orders.*FOR UPDATE").WillReturnRows(sqlmock.NewRows([]string{"id", "status"}).AddRow(33, "refunded"))
	fixture.mock.ExpectCommit()
	if err := fixture.settle(&order, 0, ErrRejected); err != ErrRejected {
		test.Fatal(err)
	}
}

func TestBalanceAndEnterpriseCertGuards(test *testing.T) {
	fixture := setup(test, nil)
	fixture.order(Order{TenantID: 7, BizType: ShopOpen, IdemKey: "open"}, "")
	fixture.credentials(fixture.token)
	fixture.mock.ExpectBegin()
	fixture.quote(0, 1, 1, 1, 1)
	fixture.shop("", "")
	fixture.balance(1999)
	fixture.mock.ExpectRollback()
	if _, _, err := fixture.Open(test.Context(), 7, 8, openInput()); err != wallet.ErrInsufficientBalance {
		test.Fatal(err)
	}
	fixture.balance(0)
	if err := checkFunds(fixture.db, 7, 0); err != wallet.ErrInsufficientBalance {
		test.Fatal(err)
	}
	for _, patch := range []bool{true, false} {
		fixture.shop("active", "approved")
		if _, err := fixture.SubmitCert(test.Context(), 7, true, patch, nil); err != ErrApproved {
			test.Fatal(err)
		}
	}
}

func TestVisibilityAndRetailFloor(test *testing.T) {
	fixture := setup(test, nil)
	for _, row := range []struct {
		parent                           int64
		global, direct, platform, portal int
		visible                          bool
	}{{0, 1, 1, 0, 0, true}, {0, 1, 0, 0, 0, false}, {0, 0, 1, 0, 0, false}, {9, 1, 0, -1, 0, true}, {9, 1, 0, 0, 1, false}, {9, 1, 1, 1, 0, false}, {9, 0, 1, 1, 1, false}, {9, 1, 0, 1, 1, true}} {
		fixture.quote(row.parent, row.global, row.direct, row.platform, row.portal)
		if fixture.IsPortalVisible(7) != row.visible {
			test.Errorf("%+v", row)
		}
	}
	for _, body := range []string{`{"portal_visible":1,"customer_open_cents":1999,"customer_news_cents":300}`, `{"portal_visible":1,"customer_open_cents":2000,"customer_news_cents":299,"override_agent_news_cents":1}`} {
		fixture.mock.ExpectBegin()
		fixture.mock.ExpectQuery("SELECT .*b2b_provider_configs").WillReturnRows(sqlmock.NewRows([]string{"agent_open_cents", "agent_news_cents"}).AddRow(2000, 300))
		fixture.mock.ExpectQuery("SELECT .*organizations").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(9))
		fixture.mock.ExpectQuery("SELECT .*b2b_agent_configs").WillReturnRows(sqlmock.NewRows([]string{"id"}))
		fixture.mock.ExpectRollback()
		if err := fixture.SaveAgent(9, json.RawMessage(body), false); err != ErrPrice {
			test.Fatal(err)
		}
	}
	agent := defaultAgent(9)
	prices := agent.price(ProviderConfig{AgentOpenCents: 2000, AgentNewsCents: 300})
	if prices.CustomerNewsCents != 300 || prices.CustomerOpenCents != 2000 {
		test.Fatal(prices)
	}
	if strings.Contains(fmt.Sprint(cleanProfile(Params{"user_password": "secret", "license_base64": "secret"})), "secret") {
		test.Fatal("stored sensitive information")
	}
}
