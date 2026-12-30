package meiti

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/yuanxujie/geo-system/internal/domain/article"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
	"github.com/yuanxujie/geo-system/internal/pkg/crypto"
)

func chaoTestService(t *testing.T) (*Service, sqlmock.Sqlmock) {
	t.Helper()
	conn, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Error(err)
		}
		conn.Close()
	})
	db, err := gorm.Open(mysql.New(mysql.Config{Conn: conn, SkipInitializeWithVersion: true}), &gorm.Config{
		DisableAutomaticPing: true, SkipDefaultTransaction: true, Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatal(err)
	}
	cipher, err := crypto.New(strings.Repeat("01", 32))
	if err != nil {
		t.Fatal(err)
	}
	repo := NewResourceRepository(db)
	return NewService(db, NewCredentialsService(db, cipher), repo, NewSyncService(db, repo, nil), nil, nil, nil, nil), mock
}

func expectChaoProvider(mock sqlmock.Sqlmock, row Credentials) {
	mock.ExpectQuery("SELECT .* FROM `meiti_providers`").WithArgs(row.ID, 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "name", "protocol", "app_key_cipher", "app_secret_cipher", "base_url", "enabled"}).
			AddRow(row.ID, row.Name, row.Protocol, row.AppKeyCipher, row.AppSecretCipher, row.BaseURL, row.Enabled))
}

func TestChaoCredentials(t *testing.T) {
	service, mock := chaoTestService(t)
	creds := service.Credentials()
	in := SaveInput{Name: "平台", AppKey: "demo", AppSecret: "test-secret", BaseURL: "https://api.kuaiyibo.cn/", Protocol: ProtocolChaojimeijieV2}
	mock.ExpectExec("INSERT INTO `meiti_providers` .*`app_secret_cipher`,`protocol`").WillReturnResult(sqlmock.NewResult(9, 1))
	row, err := creds.Create(in)
	if err != nil {
		t.Fatal(err)
	}
	if row.Enabled != 0 || row.AppSecretCipher == in.AppSecret || row.AppKeyCipher == in.AppKey {
		t.Fatal("unexpected credential storage")
	}
	client, err := creds.client(row)
	if err != nil || client.appKey != in.AppKey || client.appSecret != in.AppSecret || client.isKuaiyiboV2() || !client.isChaojimeijieV2() {
		t.Fatalf("credential round trip: %v", err)
	}
	view, err := creds.view(row, nil)
	if err != nil || !view.AppSecretSet || !view.AppKeySet || !view.SupportsRefund || view.Protocol != in.Protocol {
		t.Fatalf("view=%+v err=%v", view, err)
	}
	data, _ := json.Marshal(view)
	for _, sensitive := range []string{in.AppKey, in.AppSecret, row.AppKeyCipher, row.AppSecretCipher, `"app_secret":`} {
		if strings.Contains(string(data), sensitive) {
			t.Fatal("credential leaked")
		}
	}
	for _, test := range []struct{ protocol, base, want string }{
		{"", row.BaseURL, ProtocolKuaiyibo}, {"", "https://other.example.com", ProtocolLegacy},
		{ProtocolLegacy, row.BaseURL, ProtocolLegacy}, {ProtocolKuaiyibo, "https://other.example.com", ProtocolKuaiyibo},
	} {
		other := *row
		other.Protocol, other.BaseURL, other.AppSecretCipher = test.protocol, test.base, ""
		public, _ := creds.view(&other, nil)
		client, err := creds.client(&other)
		if err != nil || public.Protocol != test.want || public.AppSecretSet || public.SupportsRefund != (test.want != ProtocolKuaiyibo) || client.isKuaiyiboV2() == public.SupportsRefund {
			t.Fatalf("%+v: %+v %v", test, public, err)
		}
	}
	for _, missing := range []string{"app_key", "base_url", "app_secret"} {
		bad := *row
		switch missing {
		case "app_key":
			bad.AppKeyCipher = ""
		case "base_url":
			bad.BaseURL = ""
		case "app_secret":
			bad.AppSecretCipher = " "
		}
		expectChaoProvider(mock, bad)
		if err := creds.SetEnabled(row.ID, true); err == nil || !strings.Contains(err.Error(), "app_secret") {
			t.Fatalf("missing %s: %v", missing, err)
		}
	}
	expectChaoProvider(mock, *row)
	mock.ExpectExec("UPDATE `meiti_providers` SET `enabled`").WillReturnResult(sqlmock.NewResult(0, 1))
	if err := creds.SetEnabled(row.ID, true); err != nil {
		t.Fatal(err)
	}
	row.Enabled = 1
	expectChaoProvider(mock, *row)
	mock.ExpectExec("UPDATE `meiti_providers` SET `base_url`=.*`protocol`=.*WHERE id = ").
		WithArgs(row.BaseURL, "", 0, "", "", row.Name, ProtocolChaojimeijieV2, 0, sqlmock.AnyArg(), row.ID).
		WillReturnResult(sqlmock.NewResult(0, 1))
	if err := creds.Update(row.ID, SaveInput{Name: row.Name, BaseURL: row.BaseURL, AppSecret: " "}); err != nil {
		t.Fatal(err)
	}
	row.Protocol, row.AppSecretCipher = ProtocolLegacy, ""
	expectChaoProvider(mock, *row)
	in.AppSecret = ""
	if err := creds.Update(row.ID, in); err == nil || !strings.Contains(err.Error(), "app_secret") {
		t.Fatalf("protocol switch bypassed gate: %v", err)
	}
	in.Protocol = "unknown"
	if _, err := creds.Create(in); err == nil {
		t.Fatal("unknown protocol accepted")
	}
}

func expectChaoInsert(mock sqlmock.Sqlmock, modelID int, id int64) {
	mock.ExpectQuery("SELECT .* FROM `meiti_resources`").WithArgs(9, modelID, id, 1).WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectExec("INSERT INTO `meiti_resources`").WillReturnResult(sqlmock.NewResult(id, 1))
}

func TestChaoSync(t *testing.T) {
	service, mock := chaoTestService(t)
	client := chaoTestClient(t, func(writer http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet || req.URL.Query().Get("size") != "200" {
			t.Error("wrong method or size")
		}
		switch req.URL.Path + "/" + req.Form.Get("page") {
		case "/api/media/resource/1":
			io.WriteString(writer, `{"code":200,"data":{"total":201,"items":[`)
			for id := 100; id < 299; id++ {
				fmt.Fprintf(writer, `{"id":%d,"name":"排除","price":6,"status":2},`, id)
			}
			io.WriteString(writer, `{"id":71,"name":"媒体","status":2,"price":5}]}}`)
		case "/api/media/resource/2":
			io.WriteString(writer, `{"code":200,"data":{"total":201,"items":[{"id":72,"name":"暂停","status":4,"price":3}]}}`)
		case "/api/we-media/resource/1":
			io.WriteString(writer, `{"code":200,"data":{"total":1,"items":[{"id":71,"name":"账号","status":2,"price":4}]}}`)
		default:
			t.Errorf("unexpected page: %v", req.URL.Path)
		}
	})
	mock.ExpectExec("INSERT INTO `meiti_sync_log`").WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectExec("DELETE FROM `meiti_resources` .*model_id NOT IN").WithArgs(9, 1, 2).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec("DELETE FROM `meiti_resources` .*name LIKE").WillReturnResult(sqlmock.NewResult(0, 0))
	expectChaoInsert(mock, ModelNews, 71)
	expectChaoInsert(mock, ModelNews, 72)
	mock.ExpectExec("DELETE FROM `meiti_resources` .*fetched_at").WithArgs(9, ModelNews, sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(0, 0))
	expectChaoInsert(mock, ModelWeMedia, 71)
	mock.ExpectExec("DELETE FROM `meiti_resources` .*fetched_at").WithArgs(9, ModelWeMedia, sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec("UPDATE `meiti_sync_log`").WillReturnResult(sqlmock.NewResult(0, 1))
	count, err := service.sync.SyncAll(context.Background(), client, 9, TriggerManual, 0, []string{"排除"})
	progress := service.SyncProgress(9)
	if err != nil || count != 3 || progress.Result != ResultSuccess || progress.Affected != 3 || !progress.Finished {
		t.Fatalf("sync: %d, %+v, %v", count, progress, err)
	}
}

func TestChaoIncompleteSyncDoesNotPurge(t *testing.T) {
	service, _ := chaoTestService(t)
	ctx := context.Background()
	for _, items := range []string{`[]`, `[{"id":8},{"id":8}]`} {
		client := chaoTestClient(t, func(writer http.ResponseWriter, req *http.Request) {
			if req.URL.Path != "/api/media/resource" {
				t.Errorf("unexpected request: %s", req.URL.Path)
			}
			fmt.Fprintf(writer, `{"code":200,"data":{"total":2,"items":%s}}`, items)
		})
		if _, _, err := service.sync.syncModel(ctx, client, 9, ModelNews, nil, time.Now()); err == nil || !strings.Contains(err.Error(), "跳过下架清理") {
			t.Fatalf("invalid page should not trigger cleanup: %v", err)
		}
		if err := service.sync.SyncOne(ctx, client, 9, ModelQA, 1); err != nil {
			t.Fatal(err)
		}
	}
}

type chaoTestPreview struct{ ArticleContentProvider }

func (chaoTestPreview) RenderForOrder(tenantID, articleID int64) (string, string, error) {
	return "<p>private</p>", fmt.Sprintf("https://geo.example.org/%d/%d", tenantID, articleID), nil
}

func TestChaoDispatchExternal(t *testing.T) {
	for _, test := range []struct {
		name   string
		status int
		body   string
	}{
		{"accepted", 200, `{"code":200,"data":{"partner_sn":"partner-42"}}`},
		{"rejected", 200, `{"code":409,"message":"private reason"}`},
		{"server error", 503, `{"code":409,"message":"private reason"}`},
		{"missing receipt", 200, `{"code":200,"data":{}}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			service, mock := chaoTestService(t)
			service.content = chaoTestPreview{}
			var submitted atomic.Int32
			client := chaoTestClient(t, func(writer http.ResponseWriter, req *http.Request) {
				submitted.Add(1)
				if req.Method != http.MethodPost || req.URL.Path != "/api/media/order" || req.PostForm.Get("content") != "https://geo.example.org/7/8" || req.PostForm.Get("sn") != "42" || req.PostForm.Get("remark") != "备注" || req.PostForm.Get("owner") != "客户" {
					t.Error("dispatch did not send preview and order metadata")
				}
				writer.WriteHeader(test.status)
				io.WriteString(writer, test.body)
			})
			key, _ := service.creds.encryptOptional(client.appKey)
			secret, _ := service.creds.encryptOptional(client.appSecret)
			expectChaoProvider(mock, Credentials{ID: 9, Enabled: 1, Protocol: client.protocol, BaseURL: client.baseURL, AppKeyCipher: key, AppSecretCipher: secret})
			extra := OrderExtra{ProviderID: 9, ModelID: ModelNews, ResourceID: 99, Remark: "备注", Owner: "客户"}
			record := publish.Record{ID: 42, TenantID: 7}
			record.Extra, _ = json.Marshal(extra)
			mock.ExpectExec("UPDATE `publish_records` SET").WillReturnResult(sqlmock.NewResult(0, 1))
			err := service.dispatchExternal(context.Background(), &record, &article.Article{ID: 8, Title: "标题"}, &extra)
			if submitted.Load() != 1 || strings.Contains(record.ErrorMessage, "private reason") {
				t.Fatal("retry or leaked error")
			}
			if test.name == "rejected" {
				if !isDefiniteRejection(err) || record.Status != publish.StatusFailed || record.ErrorCode != "external_rejected" {
					t.Fatalf("rejection: %v, %s", err, record.Status)
				}
				return
			}
			var saved OrderExtra
			if json.Unmarshal(record.Extra, &saved) != nil || saved.ExternalStatus != ExtPending || record.Status != publish.StatusRunning {
				t.Fatalf("invalid pending state: %s", record.Extra)
			}
			if test.name == "accepted" {
				if err != nil || saved.ResourceOrderID != "partner-42" || saved.ResourceOrderNum != "partner-42" {
					t.Fatalf("receipt: %v, %s", err, record.Extra)
				}
			} else if err == nil || isDefiniteRejection(err) || saved.ReconcileNote == "" || saved.ResourceOrderID != "" {
				t.Fatalf("incorrect uncertain state: %v, %s", err, record.Extra)
			}
		})
	}
}

func TestChaoEventProcessing(t *testing.T) {
	service, mock := chaoTestService(t)
	client := chaoTestClient(t, func(writer http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet {
			t.Error("events should only query upstream")
		}
		switch req.URL.Path {
		case "/api/we-media/resource/query":
			if req.Form.Get("id[]") != "17" {
				t.Error("missing id[]")
			}
			io.WriteString(writer, `{"code":200,"data":[{"id":17,"name":"账号","status":2,"price":"12"}]}`)
		case "/api/media/resource/query":
			io.WriteString(writer, `{"code":200,"data":[]}`)
		case "/api/media/order/query":
			fmt.Fprintf(writer, `{"code":200,"data":[{"sn":%q,"status":3}]}`, req.Form.Get("sn[]"))
		default:
			t.Errorf("unexpected path: %s", req.URL.Path)
		}
	})
	key, _ := service.creds.encryptOptional(client.appKey)
	secret, _ := service.creds.encryptOptional(client.appSecret)
	row := Credentials{ID: 9, Enabled: 1, Protocol: client.protocol, BaseURL: client.baseURL, AppKeyCipher: key, AppSecretCipher: secret}
	notify := func(event int, payload map[string]any) {
		t.Helper()
		params := map[string]any{"event": event, "appid": client.appKey, "payload": payload, "timestamp": time.Now().Unix(), "algorithm": "sha256"}
		params["signature"] = chaoSignature(params, client.appSecret)
		if err := service.NotifyChaojimeijieEvent(context.Background(), row.ID, params); err != nil {
			t.Fatal(err)
		}
	}
	expectChaoProvider(mock, row)
	expectChaoInsert(mock, ModelWeMedia, 17)
	notify(1, map[string]any{"type": 2, "id": 17})
	expectChaoProvider(mock, row)
	mock.ExpectExec("UPDATE `meiti_resources` SET `status`").WithArgs(0, sqlmock.AnyArg(), 9, 1, 18).WillReturnResult(sqlmock.NewResult(0, 1))
	notify(1, map[string]any{"type": 1, "id": 18})
	row.Enabled = 0
	expectChaoProvider(mock, row)
	notify(1, map[string]any{"type": 2, "id": 17})
	expectChaoProvider(mock, row)
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT .* FROM `publish_records` .*FOR UPDATE").WithArgs(42, PlatformCode, 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "extra"}).AddRow(42, []byte(`{"provider_id":9,"model_id":1}`)))
	mock.ExpectExec("UPDATE `publish_records` SET `extra`").WithArgs(sqlmock.AnyArg(), "running", sqlmock.AnyArg(), 42).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	notify(2, map[string]any{"type": 1, "sn": "42"})
	expectChaoProvider(mock, row)
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT .* FROM `publish_records`").WithArgs(int64(5000000042), PlatformCode, 1).WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectRollback()
	mock.ExpectExec("INSERT INTO `meiti_node_callback_outbox`").WithArgs(9, 5, 42, "order_progress", ExtArranged, "", nil, sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(1, 1))
	notify(2, map[string]any{"type": 1, "sn": "5000000042"})
	expectChaoProvider(mock, row)
	if err := service.NotifyChaojimeijieEvent(context.Background(), row.ID, map[string]any{"appid": "demo"}); err == nil {
		t.Fatal("unsigned event accepted")
	}
	expectChaoProvider(mock, row)
	if _, err := service.decryptForm(row.ID, nil); err == nil || !strings.Contains(err.Error(), "协议") {
		t.Fatal("legacy callback not blocked")
	}
}
