package customsite

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/yuanxujie/geo-system/internal/domain/article"
)

type classificationStub struct {
	value string
	err   error
}

func (m classificationStub) GenerateTextWith(context.Context, int64, string, float64, int) (string, error) {
	return m.value, m.err
}

func TestClusterClassification(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/catalog/cities":
			w.Write([]byte(`[{"code":"4401","shortName":"广州","name":"广州市"},{"code":"1101","shortName":"北京","name":"北京市"}]`))
		case "/api/v1/catalog/industries":
			w.Write([]byte(`[{"slug":"it-tech","name":"IT科技"},{"slug":"finance","name":"财经金融"},{"slug":"other","name":"其他"}]`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer api.Close()
	c := &clusterClient{"", api.URL, "test", api.Client()}
	down := errors.New("test offline")
	for _, test := range []struct {
		title          string
		model          classificationStub
		city, industry string
		fail           bool
	}{
		{"广州人工智能观察", classificationStub{"", down}, "4401", "it-tech", false},
		{"北京广州两地比较", classificationStub{"finance", nil}, "", "finance", false},
		{"广州周记", classificationStub{"未确定", nil}, "4401", "other", false},
		{"行业调研", classificationStub{"", down}, "", "", true},
	} {
		s := &Service{clusterAI: test.model}
		city, industry, err := s.classifyCluster(context.Background(), c, &article.Article{Title: test.title}, "<p>用于测试的正文</p>", "")
		if (err != nil) != test.fail || city != test.city || industry != test.industry {
			t.Fatalf("%s: %s %s %v", test.title, city, industry, err)
		}
	}
}
func TestClusterIsolation(t *testing.T) {
	s := &Service{}
	s.ConfigureCluster(nil, []string{"127.0.0.1"})
	if _, err := s.clusterOptions("http://127.0.0.1:8777", "preview"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.clusterOptions("http://127.0.0.1:8777", "production"); err == nil {
		t.Fatal("debug address allowed in production")
	}
	if err := ValidateOutboundURL("http://127.0.0.1:8777"); err == nil {
		t.Fatal("other channel affected")
	}
	for _, x := range []string{"/uploads/2/example.jpg", "http://127.0.0.1/image.png"} {
		if _, err := s.clusterImage(context.Background(), 1, x); err == nil {
			t.Fatal("unexpected image access")
		}
	}
	for _, a := range []article.Article{{Status: article.StatusDraft}, {Status: article.StatusApproved, GenerationStatus: article.GenerationStatusBillingHold}, {Status: article.StatusApproved, GenerationStatus: article.GenerationStatusNeedsReview}} {
		if clusterEligible(&a) {
			t.Fatal("ineligible article allowed")
		}
	}
}
func TestClusterBlocks(t *testing.T) {
	b, err := clusterBlocks(`<h2>标题</h2><p>第一段<img src="/uploads/1/a.png">第二段</p><script>hidden</script><blockquote><p>引用</p></blockquote><ul><li>甲</li><li>乙</li></ul><hr>`)
	if err != nil || len(b) != 7 || b[0].Level != 2 || b[2].Type != "image" || b[3].Text != "第二段" || b[4].Type != "quote" || len(b[5].Items) != 2 || b[6].Type != "divider" {
		t.Fatalf("%+v %v", b, err)
	}
}
