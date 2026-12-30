package app

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"testing/fstest"

	"github.com/gin-gonic/gin"
)

func TestMountSPAServesLargeAssetCompletely(t *testing.T) {
	gin.SetMode(gin.TestMode)

	want := bytes.Repeat([]byte("0123456789abcdef"), 32*1024)
	assets := fstest.MapFS{
		"index.html":           &fstest.MapFile{Data: []byte("<main>portal</main>")},
		"assets/index-test.js": &fstest.MapFile{Data: want},
	}
	r := gin.New()
	mountSPA(r, "/portal", assets)

	req := httptest.NewRequest(http.MethodGet, "/portal/assets/index-test.js", nil)
	res := httptest.NewRecorder()
	r.ServeHTTP(res, req)

	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", res.Code, http.StatusOK)
	}
	if got := res.Header().Get("Content-Length"); got != strconv.Itoa(len(want)) {
		t.Fatalf("Content-Length = %q, want %d", got, len(want))
	}
	if !bytes.Equal(res.Body.Bytes(), want) {
		t.Fatalf("body length = %d, want %d", res.Body.Len(), len(want))
	}
}

func TestMountSPAFallbackAndMissingAsset(t *testing.T) {
	gin.SetMode(gin.TestMode)

	const index = "<main>portal</main>"
	assets := fstest.MapFS{
		"index.html": &fstest.MapFile{Data: []byte(index)},
	}
	r := gin.New()
	mountSPA(r, "/portal", assets)

	t.Run("history route", func(t *testing.T) {
		res := httptest.NewRecorder()
		r.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/portal/articles/1", nil))

		if res.Code != http.StatusOK || res.Body.String() != index {
			t.Fatalf("status/body = %d/%q", res.Code, res.Body.String())
		}
		if got := res.Header().Get("Cache-Control"); got != "no-store, no-cache, must-revalidate" {
			t.Fatalf("Cache-Control = %q", got)
		}
	})

	t.Run("missing asset", func(t *testing.T) {
		res := httptest.NewRecorder()
		r.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/portal/assets/missing.js", nil))

		if res.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want %d", res.Code, http.StatusNotFound)
		}
	})
}
