package stationgroup

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/yuanxujie/geo-system/internal/pkg/safehttp"
)

func TestClientRejectsUnsafeBaseURLBeforeRequest(t *testing.T) {
	t.Parallel()

	bad := []string{
		"http://api.example.com",
		"https://127.0.0.1:8400",
		"https://api.example.com?token=secret",
		"https://api.example.com#fragment",
		"https://user:pass@api.example.com",
	}
	for _, baseURL := range bad {
		baseURL := baseURL
		t.Run(baseURL, func(t *testing.T) {
			t.Parallel()
			err := NewClient(baseURL, "key").Ping(context.Background())
			if err == nil || !strings.Contains(err.Error(), "站群实例地址不安全") {
				t.Fatalf("Ping(%q) 应在请求前拒绝，实际 %v", baseURL, err)
			}
		})
	}
}

func TestStationGroupClientAllowsExplicitDevelopmentHost(t *testing.T) {
	t.Parallel()

	cli := NewClient("http://127.0.0.1:8400", "key", "127.0.0.1")
	if err := safeClientBaseURL(cli); err != nil {
		t.Fatalf("显式开发白名单应允许 HTTP 内网实例: %v", err)
	}
}

func safeClientBaseURL(cli *Client) error {
	return safehttp.ValidateURL(cli.base, cli.urlRules)
}

func TestStationGroupClientUsesSafeTransport(t *testing.T) {
	t.Parallel()

	cli := NewClient("https://api.example.com", "key")
	transport, ok := cli.http.Transport.(*http.Transport)
	if !ok || transport.DialContext == nil {
		t.Fatalf("Client 必须使用带安全 DialContext 的 Transport: %#v", cli.http.Transport)
	}
	if cli.http.CheckRedirect == nil {
		t.Fatal("Client 必须配置安全重定向策略")
	}
}

func TestRegionListMatchesWebGroupProjection(t *testing.T) {
	t.Parallel()

	var got RegionList
	raw := []byte(`{"total":1,"page":1,"page_size":20,"list":[{"id":440300,"name":"深圳市","province":"广东省","city":"深圳市","level":2}]}`)
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("地域响应应能解码: %v", err)
	}
	if len(got.List) != 1 || got.List[0].Level != 2 || got.List[0].Province != "广东省" || got.List[0].City != "深圳市" {
		t.Fatalf("地域安全投影字段不完整: %#v", got)
	}
}
