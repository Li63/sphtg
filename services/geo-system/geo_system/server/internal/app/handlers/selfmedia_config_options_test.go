package handlers

import (
	"errors"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/domain/selfmedia"
)

func configOptionsTestContext(target string) *gin.Context {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest("GET", target, nil)
	return c
}

func TestAccountConfigOptionsQueryContract(t *testing.T) {
	c := configOptionsTestContext("/api/v1/portal/selfmedia/accounts/12/config-options?field=street_id&city_code=108&category_code=103&zone_id=9")
	in, err := accountConfigOptionsInputFromQuery(c)
	if err != nil {
		t.Fatal(err)
	}
	if in.Field != "street_id" || in.CityCode != "108" || in.CategoryCode != "103" || in.ZoneID != "9" {
		t.Fatalf("查询合同解析错误:%+v", in)
	}
}

func TestAccountConfigOptionsQueryRejectsUnknownOrSensitiveKeys(t *testing.T) {
	for _, target := range []string{
		"/config-options?field=zone_id&city_code=108&category_code=103&contact_phone=1",
		"/config-options?field=zone_id&city_code=108&category_code=103&business_address=x",
		"/config-options?field=zone_id&city_code=108&city_code=109&category_code=103",
	} {
		_, err := accountConfigOptionsInputFromQuery(configOptionsTestContext(target))
		if !errors.Is(err, selfmedia.ErrConfigOptionsInvalid) {
			t.Errorf("未拒绝非法 query %s: %v", target, err)
		}
	}
}

func TestAccountConfigOptionsQueryAcceptsTaojianghuTopicParent(t *testing.T) {
	c := configOptionsTestContext("/config-options?field=category_code&topic_id=122601")
	in, err := accountConfigOptionsInputFromQuery(c)
	if err != nil {
		t.Fatal(err)
	}
	if in.Field != "category_code" || in.TopicID != "122601" {
		t.Fatalf("淘江湖动态选项父级解析错误:%+v", in)
	}
}
