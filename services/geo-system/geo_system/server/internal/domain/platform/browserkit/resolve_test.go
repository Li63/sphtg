package browserkit

import (
	"path/filepath"
	"testing"
)

func TestResolveLocalPath(t *testing.T) {
	uploadsDir := filepath.FromSlash("/srv/geo/storage/uploads")
	absRoot, _ := filepath.Abs(uploadsDir)

	want := func(parts ...string) string {
		p, _ := filepath.Abs(filepath.Join(append([]string{uploadsDir}, parts...)...))
		return p
	}

	cases := []struct {
		name     string
		url      string
		publicB  string
		wantPath string
		wantOK   bool
	}{
		{"relative_uploads", "/uploads/t1/202606/a.jpg", "/uploads", want("t1", "202606", "a.jpg"), true},
		{"absolute_self_domain", "https://site.example.com/uploads/t1/b.png", "/uploads", want("t1", "b.png"), true},
		{"publicbase_trailing_slash", "/uploads/x/c.gif", "/uploads/", want("x", "c.gif"), true},
		{"external_cdn", "https://cdn.other.com/img/x.jpg", "/uploads", "", false},
		{"data_uri", "data:image/png;base64,iVBORw0KGgo=", "/uploads", "", false},
		{"blob_uri", "blob:https://x/abc", "/uploads", "", false},
		{"empty", "", "/uploads", "", false},
		{"base_only_no_file", "/uploads", "/uploads", "", false},
		{"wrong_prefix", "/static/t1/a.jpg", "/uploads", "", false},
		{"path_traversal", "/uploads/../../etc/passwd", "/uploads", "", false},
		{"absolute_other_domain_wrong_path", "https://x.com/static/a.jpg", "/uploads", "", false},
	}
	for _, c := range cases {
		gotPath, gotOK := ResolveLocalPath(c.url, uploadsDir, c.publicB)
		if gotOK != c.wantOK {
			t.Errorf("[%s] ok=%v want %v (path=%q)", c.name, gotOK, c.wantOK, gotPath)
			continue
		}
		if c.wantOK && gotPath != c.wantPath {
			t.Errorf("[%s] path=%q want %q", c.name, gotPath, c.wantPath)
		}
	}

	// 反解结果必须落在 uploadsDir 之内(再保险一道)。
	if p, ok := ResolveLocalPath("/uploads/t/a.jpg", uploadsDir, "/uploads"); ok {
		if rel, err := filepath.Rel(absRoot, p); err != nil || rel == ".." || filepath.IsAbs(rel) {
			t.Errorf("resolved path escaped uploadsDir: %q (rel=%q)", p, rel)
		}
	}
}
