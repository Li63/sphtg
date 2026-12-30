package b2bshop

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/yuanxujie/geo-system/internal/domain/wallet"
	"github.com/yuanxujie/geo-system/internal/pkg/crypto"
)

type mockTransport struct{ handler http.Handler }

func (transport mockTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	recorder := httptest.NewRecorder()
	transport.handler.ServeHTTP(recorder, request)
	return recorder.Result(), nil
}

type fixture struct {
	*Service
	mock                  sqlmock.Sqlmock
	base, password, token string
}

func setup(test *testing.T, respond func(Endpoint, Params, string) string) *fixture {
	test.Helper()
	database, mock, err := sqlmock.New()
	if err != nil {
		test.Fatal(err)
	}
	test.Cleanup(func() {
		if err := mock.ExpectationsWereMet(); err != nil {
			test.Error(err)
		}
		database.Close()
	})
	db, err := gorm.Open(mysql.New(mysql.Config{Conn: database, SkipInitializeWithVersion: true}), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		test.Fatal(err)
	}
	cipher, err := crypto.New(strings.Repeat("ab", 32))
	if err != nil {
		test.Fatal(err)
	}
	service := NewService(db, cipher, wallet.NewService(db, nil))
	upstream := http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != "POST" || request.Header.Get("Content-Type") != "application/x-www-form-urlencoded" || request.ParseForm() != nil || len(request.PostForm) != 1 || len(request.PostForm["param"]) != 1 {
			test.Error("invalid form")
			writer.WriteHeader(400)
			return
		}
		var params Params
		if json.Unmarshal([]byte(request.PostForm.Get("param")), &params) != nil {
			test.Error("invalid JSON")
			return
		}
		endpoint := Endpoint(strings.TrimSuffix(strings.TrimPrefix(request.URL.Path, "/collaboration_"), ".do"))
		if request.URL.Path != "/collaboration_"+string(endpoint)+".do" {
			test.Error(request.URL.Path)
		}
		if respond == nil {
			test.Errorf("unexpected upstream call: %s", endpoint)
			return
		}
		fmt.Fprint(writer, respond(endpoint, params, request.URL.Query().Get("token")))
	})
	base := "http://127.0.0.1"
	if listener, err := net.Listen("tcp", "127.0.0.1:0"); err == nil {
		listener.Close()
		server := httptest.NewServer(upstream)
		test.Cleanup(server.Close)
		base = server.URL
	} else {
		service.http.Transport = mockTransport{upstream}
	}
	password, err := cipher.Encrypt([]byte("secret"))
	if err != nil {
		test.Fatal(err)
	}
	token, err := cipher.Encrypt([]byte("cached"))
	if err != nil {
		test.Fatal(err)
	}
	return &fixture{service, mock, base, password, token}
}

func (fixture *fixture) credentials(token string) {
	fixture.mock.ExpectQuery("SELECT .*b2b_provider_configs").WillReturnRows(sqlmock.NewRows([]string{"id", "base_url", "username", "channel_id", "password_cipher", "token_cache", "token_expires_at"}).AddRow(1, fixture.base, "tester", "42", fixture.password, token, time.Now().Add(time.Hour)))
}

func (fixture *fixture) exec(pattern string, id int64) {
	fixture.mock.ExpectExec(pattern).WillReturnResult(sqlmock.NewResult(id, 1))
}
func (fixture *fixture) write(pattern string) {
	fixture.mock.ExpectBegin()
	fixture.exec(pattern, 1)
	fixture.mock.ExpectCommit()
}

func TestSignatureTokenCacheAndReadRetry(test *testing.T) {
	var auth, reads, writes atomic.Int32
	fixture := setup(test, func(endpoint Endpoint, params Params, token string) string {
		switch endpoint {
		case "channel_autherize":
			if token != "" || params["id"] != "42" || params["hash"] != "3f2fc4d019eaeabbd6dfee6083edfac0" || len(params) != 2 {
				test.Error("bad signature", params)
			}
			auth.Add(1)
			return `{"status":"1","data":{"token":"a+b/&"}}`
		case "channel_get":
			if params["type"] != "channel" {
				test.Error(params)
			}
			if reads.Add(1) == 2 {
				return `{"status":"0","msg":"token失效"}`
			}
			if token != "a+b/&" {
				test.Error(token)
			}
			return `{"status":1,"data":{"name":"中文","nested":[{"password":"hide"}]}}`
		case "companynews_post":
			writes.Add(1)
			return `{"status":0,"data":"token expired"}`
		default:
			test.Error(endpoint)
			return ""
		}
	})
	fixture.credentials("")
	fixture.write("UPDATE .*b2b_provider_configs")
	client, err := fixture.client(test.Context(), false)
	if err != nil {
		test.Fatal(err)
	}
	result, err := client.Call(test.Context(), ChannelGet, Params{"type": "channel"})
	if err != nil || strings.Contains(string(result), "hide") || !strings.Contains(string(result), "中文") {
		test.Fatal(string(result), err)
	}
	fixture.credentials(client.cache)
	fixture.write("UPDATE .*b2b_provider_configs")
	fixture.credentials("")
	fixture.write("UPDATE .*b2b_provider_configs")
	if _, err := fixture.Channel(test.Context(), "channel", false); err != nil {
		test.Fatal(err)
	}
	fixture.write("UPDATE .*b2b_provider_configs")
	if _, err := client.Call(test.Context(), NewsPost, Params{"subject": "中文"}); err != ErrRejected {
		test.Fatal(err)
	}
	if auth.Load() != 2 || reads.Load() != 3 || writes.Load() != 1 {
		test.Fatalf("auth=%d read=%d write=%d", auth.Load(), reads.Load(), writes.Load())
	}
}

func TestProviderAndShopSecrets(test *testing.T) {
	raw, err := json.Marshal([]any{ProviderConfig{PasswordCipher: "secret", TokenCache: "secret", HasPassword: true}, Shop{PasswordCipher: "secret"}})
	if err != nil || strings.Contains(string(raw), "secret") || !strings.Contains(string(raw), `"has_password":true`) {
		test.Fatal(string(raw), err)
	}
	if validURL("http://api.huangye88.com") || validURL("https://user:password@example.org") || validURL("https://example.org?token=foo") {
		test.Fatal("unsafe URL accepted")
	}
}
